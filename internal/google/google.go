// Package google exposes small, read-only slices of Gmail and Calendar for
// each connected Google account. MCP clients never see a Google token; see
// account.go for how accounts are connected and their tokens stored.
package google

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dacort/assistant-gateway/internal/policy"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// Overridden in tests.
var (
	gmailBase    = "https://gmail.googleapis.com/gmail/v1/users/me"
	calendarBase = "https://www.googleapis.com/calendar/v3/calendars/primary"
	endpoint     = google.Endpoint
)

// UseFakeUpstream points sign-in, Gmail and Calendar at a stand-in server
// (see e2e/fakeupstream). Only for end-to-end tests; call before New.
func UseFakeUpstream(base string) {
	gmailBase = base + "/gmail/v1/users/me"
	calendarBase = base + "/calendar/v3/calendars/primary"
	endpoint = oauth2.Endpoint{AuthURL: base + "/google/auth", TokenURL: base + "/google/token", AuthStyle: oauth2.AuthStyleInParams}
}

// ---- Gmail ----

type ThreadSummary struct {
	Account  string `json:"account"`
	ThreadID string `json:"thread_id"`
	From     string `json:"from"`
	Subject  string `json:"subject"`
	Date     string `json:"date"`
	Snippet  string `json:"snippet"`
	Messages int    `json:"messages"`
	Link     string `json:"link"`
}

// ThreadLink opens a thread in Gmail, signed in as the account it came from.
func ThreadLink(account, threadID string) string {
	return "https://mail.google.com/mail/?authuser=" + url.QueryEscape(account) + "#all/" + url.PathEscape(threadID)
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
func (a *Account) SearchMail(ctx context.Context, query string, limit int, pageToken string) ([]ThreadSummary, string, error) {
	if err := a.Need(Gmail); err != nil {
		return nil, "", err
	}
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
	if err := a.getJSON(ctx, gmailBase+"/threads?"+v.Encode(), &list); err != nil {
		return nil, "", err
	}
	out := make([]ThreadSummary, 0, len(list.Threads))
	for _, t := range list.Threads {
		var th struct {
			Messages []gmailMessage `json:"messages"`
		}
		u := gmailBase + "/threads/" + url.PathEscape(t.ID) +
			"?format=metadata&metadataHeaders=From&metadataHeaders=Subject&metadataHeaders=Date"
		if err := a.getJSON(ctx, u, &th); err != nil {
			return nil, "", err
		}
		if len(th.Messages) == 0 {
			continue
		}
		first, last := th.Messages[0], th.Messages[len(th.Messages)-1]
		out = append(out, ThreadSummary{
			Account:  a.Email,
			ThreadID: t.ID,
			From:     last.Payload.header("From"),
			Subject:  first.Payload.header("Subject"),
			Date:     last.Payload.header("Date"),
			Snippet:  last.Snippet,
			Messages: len(th.Messages),
			Link:     ThreadLink(a.Email, t.ID),
		})
	}
	return out, list.NextPageToken, nil
}

type Thread struct {
	Account  string    `json:"account"`
	ThreadID string    `json:"thread_id"`
	Subject  string    `json:"subject"`
	Link     string    `json:"link"`
	Messages []Message `json:"messages"`
}

type Message struct {
	ID      string `json:"id"`
	From    string `json:"from"`
	To      string `json:"to"`
	Cc      string `json:"cc,omitempty"`
	Date    string `json:"date"`
	Subject string `json:"subject"`
	// Body is the whole text with the page marked in it, so policy can mask
	// what a page boundary would cut in two.
	Body        policy.Window `json:"body"`
	BodyChars   int           `json:"body_chars"`
	NextOffset  int           `json:"next_offset,omitempty"`
	Attachments []string      `json:"attachments,omitempty"`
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

func (a *Account) ReadThread(ctx context.Context, id string, view ThreadView) (*Thread, error) {
	if err := a.Need(Gmail); err != nil {
		return nil, err
	}
	var th struct {
		Messages []gmailMessage `json:"messages"`
	}
	if err := a.getJSON(ctx, gmailBase+"/threads/"+url.PathEscape(id)+"?format=full", &th); err != nil {
		return nil, err
	}
	out := &Thread{Account: a.Email, ThreadID: id, Link: ThreadLink(a.Email, id)}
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
		msg.Body = policy.Window{Text: body, Before: utf8.RuneCountInString(body[:start]), After: utf8.RuneCountInString(body[end:])}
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
	Account     string   `json:"account"`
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

func (e gEvent) convert(account string, withDetail bool) Event {
	out := Event{Account: account, ID: e.ID, Summary: e.Summary, Start: e.Start.String(), End: e.End.String(),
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

func (a *Account) ListEvents(ctx context.Context, start, end time.Time, limit int, pageToken string) ([]Event, string, error) {
	if err := a.Need(Calendar); err != nil {
		return nil, "", err
	}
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
	if err := a.getJSON(ctx, calendarBase+"/events?"+v.Encode(), &res); err != nil {
		return nil, "", err
	}
	out := make([]Event, 0, len(res.Items))
	for _, e := range res.Items {
		out = append(out, e.convert(a.Email, false))
	}
	return out, res.NextPageToken, nil
}

func (a *Account) GetEvent(ctx context.Context, id string) (*Event, error) {
	if err := a.Need(Calendar); err != nil {
		return nil, err
	}
	var e gEvent
	if err := a.getJSON(ctx, calendarBase+"/events/"+url.PathEscape(id), &e); err != nil {
		return nil, err
	}
	out := e.convert(a.Email, true)
	return &out, nil
}
