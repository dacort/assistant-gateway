// Package google holds the gateway's own Google credentials and the small
// slices of Gmail and Calendar it exposes. MCP clients never see a Google token.
package google

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

var Scopes = []string{
	"https://www.googleapis.com/auth/gmail.readonly",
	"https://www.googleapis.com/auth/calendar.readonly",
}

var ErrNotConnected = errors.New("google account not connected; visit /admin/google")

type Client struct {
	cfg       *oauth2.Config
	tokenPath string
	aead      cipher.AEAD

	mu sync.Mutex
	ts oauth2.TokenSource
}

// New returns nil if no Google OAuth client is configured, so the gateway
// can still run with only GitHub tools.
func New(clientID, clientSecret, redirectURL, tokenPath, encryptionKey string) (*Client, error) {
	if clientID == "" || clientSecret == "" {
		return nil, nil
	}
	if encryptionKey == "" {
		return nil, errors.New("google: GATEWAY_ENCRYPTION_KEY required to store the refresh token")
	}
	key := sha256.Sum256([]byte(encryptionKey))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Client{
		cfg: &oauth2.Config{
			ClientID: clientID, ClientSecret: clientSecret, RedirectURL: redirectURL,
			Scopes: Scopes, Endpoint: google.Endpoint,
		},
		tokenPath: tokenPath,
		aead:      aead,
	}, nil
}

// AuthURL forces consent so Google always returns a refresh token.
func (c *Client) AuthURL(state string) string {
	return c.cfg.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "consent"))
}

func (c *Client) Exchange(ctx context.Context, code string) error {
	tok, err := c.cfg.Exchange(ctx, code)
	if err != nil {
		return err
	}
	if tok.RefreshToken == "" {
		return errors.New("google returned no refresh token; remove the app at myaccount.google.com/permissions and retry")
	}
	if err := c.save(tok); err != nil {
		return err
	}
	c.mu.Lock()
	c.ts = nil
	c.mu.Unlock()
	return nil
}

func (c *Client) Connected() bool {
	_, err := c.load()
	return err == nil
}

func (c *Client) save(tok *oauth2.Token) error {
	plain, _ := json.Marshal(tok)
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	sealed := c.aead.Seal(nonce, nonce, plain, nil)
	tmp := c.tokenPath + ".tmp"
	if err := os.WriteFile(tmp, sealed, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.tokenPath)
}

func (c *Client) load() (*oauth2.Token, error) {
	sealed, err := os.ReadFile(c.tokenPath)
	if err != nil {
		return nil, ErrNotConnected
	}
	ns := c.aead.NonceSize()
	if len(sealed) < ns {
		return nil, errors.New("google: token file corrupt")
	}
	plain, err := c.aead.Open(nil, sealed[:ns], sealed[ns:], nil)
	if err != nil {
		return nil, errors.New("google: cannot decrypt token (encryption key changed?)")
	}
	var tok oauth2.Token
	if err := json.Unmarshal(plain, &tok); err != nil {
		return nil, err
	}
	return &tok, nil
}

func (c *Client) httpClient(ctx context.Context) (*http.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ts == nil {
		tok, err := c.load()
		if err != nil {
			return nil, err
		}
		c.ts = oauth2.ReuseTokenSource(tok, c.cfg.TokenSource(context.Background(), tok))
	}
	return oauth2.NewClient(ctx, c.ts), nil
}

func (c *Client) getJSON(ctx context.Context, u string, out any) error {
	hc, err := c.httpClient(ctx)
	if err != nil {
		return err
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("google API %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// ---- Gmail ----

type ThreadSummary struct {
	ThreadID string `json:"thread_id"`
	From     string `json:"from"`
	Subject  string `json:"subject"`
	Date     string `json:"date"`
	Snippet  string `json:"snippet"`
	Messages int    `json:"messages"`
}

type gmailMessage struct {
	ID       string `json:"id"`
	ThreadID string `json:"threadId"`
	Snippet  string `json:"snippet"`
	Payload  part   `json:"payload"`
}

type part struct {
	MimeType string   `json:"mimeType"`
	Filename string   `json:"filename"`
	Headers  []header `json:"headers"`
	Body     struct {
		Data string `json:"data"`
		Size int    `json:"size"`
	} `json:"body"`
	Parts []part `json:"parts"`
}

type header struct{ Name, Value string }

func (p part) header(name string) string {
	for _, h := range p.Headers {
		if strings.EqualFold(h.Name, name) {
			return h.Value
		}
	}
	return ""
}

// SearchMail returns one page of thread summaries and Gmail's token for the next page.
func (c *Client) SearchMail(ctx context.Context, query string, limit int, pageToken string) ([]ThreadSummary, string, error) {
	v := url.Values{"maxResults": {fmt.Sprint(limit)}}
	if query != "" {
		v.Set("q", query)
	}
	if pageToken != "" {
		v.Set("pageToken", pageToken)
	}
	var list struct {
		Threads       []struct{ ID string } `json:"threads"`
		NextPageToken string                `json:"nextPageToken"`
	}
	if err := c.getJSON(ctx, "https://gmail.googleapis.com/gmail/v1/users/me/threads?"+v.Encode(), &list); err != nil {
		return nil, "", err
	}
	out := make([]ThreadSummary, 0, len(list.Threads))
	for _, t := range list.Threads {
		var th struct {
			Messages []gmailMessage `json:"messages"`
		}
		u := "https://gmail.googleapis.com/gmail/v1/users/me/threads/" + url.PathEscape(t.ID) +
			"?format=metadata&metadataHeaders=From&metadataHeaders=Subject&metadataHeaders=Date"
		if err := c.getJSON(ctx, u, &th); err != nil {
			return nil, "", err
		}
		if len(th.Messages) == 0 {
			continue
		}
		first, last := th.Messages[0], th.Messages[len(th.Messages)-1]
		out = append(out, ThreadSummary{
			ThreadID: t.ID,
			From:     last.Payload.header("From"),
			Subject:  first.Payload.header("Subject"),
			Date:     last.Payload.header("Date"),
			Snippet:  last.Snippet,
			Messages: len(th.Messages),
		})
	}
	return out, list.NextPageToken, nil
}

type Thread struct {
	ThreadID string    `json:"thread_id"`
	Subject  string    `json:"subject"`
	Messages []Message `json:"messages"`
}

type Message struct {
	ID          string   `json:"id"`
	From        string   `json:"from"`
	To          string   `json:"to"`
	Cc          string   `json:"cc,omitempty"`
	Date        string   `json:"date"`
	Subject     string   `json:"subject"`
	Body        string   `json:"body"`
	BodyChars   int      `json:"body_chars"`
	NextOffset  int      `json:"next_offset,omitempty"`
	Attachments []string `json:"attachments,omitempty"`
}

// ThreadView controls how much of a thread comes back. With MessageID empty,
// every message is returned with a PreviewChars-long body; with MessageID set,
// only that message is returned, its body read from Offset for up to MaxChars.
type ThreadView struct {
	PreviewChars int
	MessageID    string
	Offset       int
	MaxChars     int
}

func (c *Client) ReadThread(ctx context.Context, id string, view ThreadView) (*Thread, error) {
	var th struct {
		Messages []gmailMessage `json:"messages"`
	}
	if err := c.getJSON(ctx, "https://gmail.googleapis.com/gmail/v1/users/me/threads/"+url.PathEscape(id)+"?format=full", &th); err != nil {
		return nil, err
	}
	out := &Thread{ThreadID: id}
	found := view.MessageID == ""
	for _, m := range th.Messages {
		if out.Subject == "" {
			out.Subject = m.Payload.header("Subject")
		}
		if view.MessageID != "" && m.ID != view.MessageID {
			continue
		}
		found = true
		msg := Message{
			ID: m.ID, From: m.Payload.header("From"), To: m.Payload.header("To"), Cc: m.Payload.header("Cc"),
			Date: m.Payload.header("Date"), Subject: m.Payload.header("Subject"),
		}
		var plain, html string
		walkParts(m.Payload, &plain, &html, &msg.Attachments)
		body := plain
		if body == "" {
			body = stripHTML(html)
		}
		msg.BodyChars = len(body)
		start, n := 0, view.PreviewChars
		if view.MessageID != "" {
			start, n = min(max(view.Offset, 0), len(body)), view.MaxChars
		}
		end := len(body)
		if n > 0 && start+n < end {
			end = start + n
			msg.NextOffset = end
		}
		start, end = runeFloor(body, start), runeFloor(body, end)
		if msg.NextOffset > 0 {
			msg.NextOffset = end
		}
		msg.Body = body[start:end]
		out.Messages = append(out.Messages, msg)
	}
	if !found {
		return nil, fmt.Errorf("message %s is not in thread %s", view.MessageID, id)
	}
	return out, nil
}

// walkParts collects text bodies and attachment names. Attachment bytes are
// never requested: Gmail only inlines small bodies, and attachment parts are
// skipped by filename before their data is looked at.
func walkParts(p part, plain, html *string, attachments *[]string) {
	if p.Filename != "" {
		*attachments = append(*attachments, p.Filename)
		return
	}
	switch {
	case strings.HasPrefix(p.MimeType, "text/plain") && *plain == "":
		*plain = decodeB64(p.Body.Data)
	case strings.HasPrefix(p.MimeType, "text/html") && *html == "":
		*html = decodeB64(p.Body.Data)
	}
	for _, sp := range p.Parts {
		walkParts(sp, plain, html, attachments)
	}
}

// runeFloor moves i back to a UTF-8 boundary so offsets never split a character.
func runeFloor(s string, i int) int {
	for i > 0 && i < len(s) && !utf8.RuneStart(s[i]) {
		i--
	}
	return i
}

func decodeB64(s string) string {
	b, err := base64.URLEncoding.DecodeString(s)
	if err != nil {
		b, _ = base64.RawURLEncoding.DecodeString(s)
	}
	return string(b)
}

func stripHTML(s string) string {
	var sb strings.Builder
	in := false
	for _, r := range s {
		switch {
		case r == '<':
			in = true
		case r == '>':
			in = false
			sb.WriteByte(' ')
		case !in:
			sb.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(sb.String()), " ")
}

// ---- Calendar ----

type Event struct {
	ID          string   `json:"id"`
	Summary     string   `json:"summary"`
	Start       string   `json:"start"`
	End         string   `json:"end"`
	Location    string   `json:"location,omitempty"`
	Description string   `json:"description,omitempty"`
	Organizer   string   `json:"organizer,omitempty"`
	Attendees   []string `json:"attendees,omitempty"`
	Status      string   `json:"status,omitempty"`
	HTMLLink    string   `json:"html_link,omitempty"`
}

type gEvent struct {
	ID          string `json:"id"`
	Summary     string `json:"summary"`
	Location    string `json:"location"`
	Description string `json:"description"`
	Status      string `json:"status"`
	HTMLLink    string `json:"htmlLink"`
	Start       gTime  `json:"start"`
	End         gTime  `json:"end"`
	Organizer   struct {
		Email string `json:"email"`
	} `json:"organizer"`
	Attendees []struct {
		Email string `json:"email"`
	} `json:"attendees"`
}

type gTime struct {
	DateTime string `json:"dateTime"`
	Date     string `json:"date"`
}

func (t gTime) String() string {
	if t.DateTime != "" {
		return t.DateTime
	}
	return t.Date
}

func (e gEvent) convert(withDetail bool) Event {
	out := Event{ID: e.ID, Summary: e.Summary, Start: e.Start.String(), End: e.End.String(),
		Location: e.Location, Status: e.Status, Organizer: e.Organizer.Email}
	if withDetail {
		out.Description = e.Description
		out.HTMLLink = e.HTMLLink
		for _, a := range e.Attendees {
			out.Attendees = append(out.Attendees, a.Email)
		}
	}
	return out
}

func (c *Client) ListEvents(ctx context.Context, start, end time.Time, limit int, pageToken string) ([]Event, string, error) {
	v := url.Values{
		"timeMin": {start.Format(time.RFC3339)}, "timeMax": {end.Format(time.RFC3339)},
		"singleEvents": {"true"}, "orderBy": {"startTime"}, "maxResults": {fmt.Sprint(limit)},
	}
	if pageToken != "" {
		v.Set("pageToken", pageToken)
	}
	var res struct {
		Items         []gEvent `json:"items"`
		NextPageToken string   `json:"nextPageToken"`
	}
	if err := c.getJSON(ctx, "https://www.googleapis.com/calendar/v3/calendars/primary/events?"+v.Encode(), &res); err != nil {
		return nil, "", err
	}
	out := make([]Event, 0, len(res.Items))
	for _, e := range res.Items {
		out = append(out, e.convert(false))
	}
	return out, res.NextPageToken, nil
}

func (c *Client) GetEvent(ctx context.Context, id string) (*Event, error) {
	var e gEvent
	if err := c.getJSON(ctx, "https://www.googleapis.com/calendar/v3/calendars/primary/events/"+url.PathEscape(id), &e); err != nil {
		return nil, err
	}
	out := e.convert(true)
	return &out, nil
}
