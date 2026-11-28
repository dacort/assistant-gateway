// Command fakeupstream stands in for Google, GitHub and a mail server during
// end-to-end tests, so the suite runs offline with no real accounts.
//
//	go run ./e2e/fakeupstream -http 127.0.0.1:0 -smtp 127.0.0.1:0
//
// It prints one JSON line with the addresses it bound, then serves:
//
//   - /google/auth, /google/token: Google OAuth. The consent page asks which
//     address to "sign in" as (prefilled from login_hint) and, like Google's
//     granular consent, shows a ticked checkbox per requested scope that the
//     user can untick. Grants add up per address (include_granted_scopes),
//     and the token's "scope" lists what that address granted. Tokens are
//     "g-<address>". Access tokens for expiring* addresses are already
//     stale, and POST /_google/revoke?email=<address> makes Google refuse
//     that address's refresh token (invalid_grant) until it is connected again.
//   - /gmail/v1/users/me/..., /calendar/v3/calendars/primary/...: a few
//     threads and events per account, including ones the default policy drops
//     or redacts. IDs and subjects carry the account so tests can tell which
//     account answered.
//   - /github/...: GET /user, repo PRs, issues and repo search. A token
//     "ghp_e2e_<login>" belongs to <login>; anything else is refused. PR
//     titles name the login whose token was used.
//   - SMTP without TLS (the gateway allows that only for localhost), and
//     GET /_mail?to=<address> listing what was sent there.
package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

type mail struct {
	To      string `json:"to"`
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

var (
	mu    sync.Mutex
	inbox []mail
)

func main() {
	httpAddr := flag.String("http", "127.0.0.1:0", "HTTP listen address")
	smtpAddr := flag.String("smtp", "127.0.0.1:0", "SMTP listen address")
	flag.Parse()

	hl, err := net.Listen("tcp", *httpAddr)
	if err != nil {
		log.Fatal(err)
	}
	sl, err := net.Listen("tcp", *smtpAddr)
	if err != nil {
		log.Fatal(err)
	}
	go serveSMTP(sl)
	out, _ := json.Marshal(map[string]string{"http": "http://" + hl.Addr().String(), "smtp": sl.Addr().String()})
	fmt.Println(string(out))

	mux := http.NewServeMux()
	mux.HandleFunc("GET /_mail", func(w http.ResponseWriter, r *http.Request) {
		to := strings.ToLower(r.URL.Query().Get("to"))
		mu.Lock()
		got := []mail{}
		for _, m := range inbox {
			if to == "" || strings.ToLower(m.To) == to {
				got = append(got, m)
			}
		}
		mu.Unlock()
		writeJSON(w, got)
	})
	mux.HandleFunc("POST /_google/revoke", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		revoked[r.URL.Query().Get("email")] = true
		mu.Unlock()
	})
	mux.HandleFunc("GET /google/auth", googleAuth)
	mux.HandleFunc("GET /google/auth/done", googleAuthDone)
	mux.HandleFunc("POST /google/token", googleToken)
	mux.HandleFunc("GET /gmail/v1/users/me/profile", withGoogle(func(w http.ResponseWriter, r *http.Request, acct string) {
		writeJSON(w, map[string]string{"emailAddress": acct})
	}))
	mux.HandleFunc("GET /gmail/v1/users/me/threads", withGoogle(listThreads))
	mux.HandleFunc("GET /gmail/v1/users/me/threads/{id}", withGoogle(getThread))
	mux.HandleFunc("GET /calendar/v3/calendars/primary/events", withGoogle(listEvents))
	mux.HandleFunc("GET /calendar/v3/calendars/primary/events/{id}", withGoogle(getEvent))
	mux.HandleFunc("GET /github/user", withGitHub(func(w http.ResponseWriter, r *http.Request, login string) {
		writeJSON(w, map[string]string{"login": login})
	}))
	mux.HandleFunc("GET /github/repos/{owner}/{repo}/pulls", withGitHub(listPRs))
	mux.HandleFunc("GET /github/repos/{owner}/{repo}/issues", withGitHub(listIssues))
	mux.HandleFunc("GET /github/search/repositories", withGitHub(searchRepos))
	log.Fatal(http.Serve(hl, mux))
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// ---- Google ----

var chooser = template.Must(template.New("c").Parse(`<!doctype html><title>Fake Google</title>
<h1>Choose an account</h1>
<form method="get" action="/google/auth/done">
<input type="hidden" name="redirect_uri" value="{{.Redirect}}"><input type="hidden" name="state" value="{{.State}}">
<label>Google account <input name="email" type="email" value="{{.Hint}}" required></label>
{{range .Scopes}}<label><input type="checkbox" name="scope" value="{{.}}" checked> Allow {{.}}</label>
{{end}}<button>Continue</button></form>`))

const scopePrefix = "https://www.googleapis.com/auth/"

func googleAuth(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("access_type") != "offline" || q.Get("redirect_uri") == "" {
		http.Error(w, "gateway must ask for offline access", 400)
		return
	}
	var scopes []string
	for _, sc := range strings.Fields(q.Get("scope")) {
		if sc != "openid" && sc != "email" && sc != "profile" {
			scopes = append(scopes, strings.TrimPrefix(sc, scopePrefix))
		}
	}
	chooser.Execute(w, map[string]any{"Redirect": q.Get("redirect_uri"), "State": q.Get("state"), "Hint": q.Get("login_hint"), "Scopes": scopes})
}

// granted holds the scopes each address has granted, added to on every
// consent the way include_granted_scopes does.
var granted = map[string][]string{}

func grantedScopes(acct string) string {
	out := []string{"openid", "email", "profile"}
	for _, s := range granted[acct] {
		out = append(out, scopePrefix+s)
	}
	return strings.Join(out, " ")
}

// revoked holds accounts whose refresh tokens Google now refuses, like a
// Testing-mode grant after 7 days.
var revoked = map[string]bool{}

func googleToken(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	var acct string
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		b, err := base64.RawURLEncoding.DecodeString(r.PostForm.Get("code"))
		if err != nil {
			http.Error(w, `{"error":"invalid_grant"}`, 400)
			return
		}
		var ticked string
		acct, ticked, _ = strings.Cut(string(b), "\n")
		mu.Lock()
		delete(revoked, acct) // a new grant works again
		for _, sc := range strings.Fields(ticked) {
			if !slices.Contains(granted[acct], sc) {
				granted[acct] = append(granted[acct], sc)
			}
		}
		mu.Unlock()
	case "refresh_token":
		acct = strings.TrimPrefix(r.PostForm.Get("refresh_token"), "gr-")
		mu.Lock()
		refused := revoked[acct]
		mu.Unlock()
		if refused {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			w.Write([]byte(`{"error":"invalid_grant","error_description":"Token has been expired or revoked."}`))
			return
		}
	default:
		http.Error(w, `{"error":"unsupported_grant_type"}`, 400)
		return
	}
	// Accounts named expiring* get access tokens that are already stale, so
	// every call refreshes and /_google/revoke takes effect at once.
	expires := 3600
	if strings.HasPrefix(acct, "expiring") {
		expires = 1
	}
	mu.Lock()
	scope := grantedScopes(acct)
	mu.Unlock()
	writeJSON(w, map[string]any{"access_token": "g-" + acct, "refresh_token": "gr-" + acct,
		"token_type": "Bearer", "expires_in": expires, "scope": scope})
}

func withGoogle(h func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		acct, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer g-")
		if !ok || acct == "" {
			http.Error(w, "bad Google token", 401)
			return
		}
		h(w, r, acct)
	}
}

type fakeThread struct{ ID, From, Subject, Body string }

// longBody is several pages long, so reading it whole takes paging. It ends
// with a marker tests look for.
var longBody = strings.Repeat("All work and no play makes a long letter. ", 400) + "THE END."

// threads are per account; the local part prefixes IDs so tests can see
// which account answered.
func threads(acct string) []fakeThread {
	p := strings.SplitN(acct, "@", 2)[0]
	return []fakeThread{
		{p + "-lunch", "Friend <friend@example.com>", "Lunch on Friday (" + acct + ")", "See you at noon. This is " + acct + "'s inbox."},
		{p + "-code", "Bank <no-reply@bank.example>", "Your verification code", "Your code is 482913."},
		{p + "-receipt", "Shop <orders@shop.example>", "Receipt for order 1001", "Paid with card 4111 1111 1111 1111. Your PIN: 1234 was not used."},
		{p + "-essay", "Writer <writer@example.com>", "A very long letter", longBody},
	}
}

func listThreads(w http.ResponseWriter, r *http.Request, acct string) {
	var ids []map[string]string
	// Words must all appear; Gmail operators such as after:2026/01/01 and the
	// gateway's grouping parentheses are ignored.
	var words []string
	for _, w := range strings.Fields(strings.ToLower(r.URL.Query().Get("q"))) {
		if w = strings.Trim(w, "()"); w != "" && !strings.Contains(w, ":") {
			words = append(words, w)
		}
	}
	for _, t := range threads(acct) {
		text := strings.ToLower(t.Subject + " " + t.Body)
		match := true
		for _, w := range words {
			match = match && strings.Contains(text, w)
		}
		if match {
			ids = append(ids, map[string]string{"id": t.ID})
		}
	}
	writeJSON(w, map[string]any{"threads": ids})
}

func getThread(w http.ResponseWriter, r *http.Request, acct string) {
	for _, t := range threads(acct) {
		if t.ID != r.PathValue("id") {
			continue
		}
		hdr := []map[string]string{{"name": "From", "value": t.From}, {"name": "To", "value": acct},
			{"name": "Subject", "value": t.Subject}, {"name": "Date", "value": "Mon, 16 Nov 2026 09:00:00 -0800"}}
		writeJSON(w, map[string]any{"messages": []any{map[string]any{
			"id": t.ID + "-1", "snippet": t.Body,
			"payload": map[string]any{"mimeType": "text/plain", "headers": hdr,
				"body": map[string]string{"data": base64.URLEncoding.EncodeToString([]byte(t.Body))}},
		}}})
		return
	}
	http.Error(w, "no such thread", 404)
}

func events(acct string) []map[string]any {
	p := strings.SplitN(acct, "@", 2)[0]
	start := time.Now().Add(24 * time.Hour).Truncate(time.Hour)
	return []map[string]any{{
		"id": p + "-standup", "summary": "Standup (" + acct + ")", "status": "confirmed",
		"start": map[string]string{"dateTime": start.Format(time.RFC3339)}, "end": map[string]string{"dateTime": start.Add(15 * time.Minute).Format(time.RFC3339)},
		"organizer": map[string]string{"email": acct}, "attendees": []map[string]string{{"email": acct}, {"email": "team@example.com"}},
		"description": "Daily sync.",
	}}
}

func listEvents(w http.ResponseWriter, r *http.Request, acct string) {
	writeJSON(w, map[string]any{"items": events(acct)})
}

func getEvent(w http.ResponseWriter, r *http.Request, acct string) {
	for _, e := range events(acct) {
		if e["id"] == r.PathValue("id") {
			writeJSON(w, e)
			return
		}
	}
	http.Error(w, "no such event", 404)
}

// ---- GitHub ----

func withGitHub(h func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		login, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ghp_e2e_")
		if !ok || login == "" {
			w.WriteHeader(401)
			writeJSON(w, map[string]string{"message": "Bad credentials"})
			return
		}
		h(w, r, login)
	}
}

func listPRs(w http.ResponseWriter, r *http.Request, login string) {
	repo := r.PathValue("owner") + "/" + r.PathValue("repo")
	writeJSON(w, []map[string]any{{
		"number": 7, "title": "PR seen by " + login, "state": "open", "html_url": "https://github.com/" + repo + "/pull/7",
		"created_at": "2026-11-16T10:00:00Z", "updated_at": "2026-11-17T10:00:00Z",
		"user": map[string]string{"login": login}, "head": map[string]string{"ref": "feature"}, "base": map[string]string{"ref": "main"},
	}})
}

func listIssues(w http.ResponseWriter, r *http.Request, login string) {
	repo := r.PathValue("owner") + "/" + r.PathValue("repo")
	writeJSON(w, []map[string]any{{
		"number": 3, "title": "Issue seen by " + login, "state": "open", "html_url": "https://github.com/" + repo + "/issues/3",
		"created_at": "2026-11-16T10:00:00Z", "updated_at": "2026-11-17T10:00:00Z", "comments": 0,
		"user": map[string]string{"login": login}, "labels": []any{},
	}})
}

func searchRepos(w http.ResponseWriter, r *http.Request, login string) {
	writeJSON(w, map[string]any{"items": []map[string]any{{
		"full_name": login + "/demo", "description": "Demo repo for " + login, "html_url": "https://github.com/" + login + "/demo",
		"updated_at": "2026-11-17T10:00:00Z",
	}}})
}

// ---- SMTP ----

func serveSMTP(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go smtpSession(c)
	}
}

// smtpSession speaks just enough SMTP for net/smtp: no TLS, no auth.
func smtpSession(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(30 * time.Second))
	rd := bufio.NewReader(c)
	say := func(s string) { fmt.Fprintf(c, "%s\r\n", s) }
	say("220 fakeupstream ESMTP")
	var to string
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			say("250 fakeupstream")
		case strings.HasPrefix(cmd, "MAIL FROM"), cmd == "RSET", cmd == "NOOP":
			say("250 OK")
		case strings.HasPrefix(cmd, "RCPT TO"):
			to = strings.Trim(strings.TrimSpace(line[strings.Index(line, ":")+1:]), "<>")
			say("250 OK")
		case cmd == "DATA":
			say("354 go ahead")
			var sb strings.Builder
			for {
				l, err := rd.ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimRight(l, "\r\n") == "." {
					break
				}
				sb.WriteString(strings.TrimPrefix(l, "."))
			}
			head, body, _ := strings.Cut(strings.ReplaceAll(sb.String(), "\r\n", "\n"), "\n\n")
			subject := ""
			for _, h := range strings.Split(head, "\n") {
				if v, ok := strings.CutPrefix(h, "Subject: "); ok {
					subject = v
				}
			}
			mu.Lock()
			inbox = append(inbox, mail{To: to, Subject: subject, Body: strings.TrimSpace(body)})
			mu.Unlock()
			say("250 OK")
		case cmd == "QUIT":
			say("221 bye")
			return
		default:
			say("502 not implemented")
		}
	}
}

// googleAuthDone stands in for Google redirecting back after consent. The
// code is the chosen address, so the token endpoint knows who signed in.
func googleAuthDone(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	u, err := url.Parse(q.Get("redirect_uri"))
	if err != nil {
		http.Error(w, "bad redirect_uri", 400)
		return
	}
	v := u.Query()
	v.Set("code", base64.RawURLEncoding.EncodeToString([]byte(strings.ToLower(q.Get("email"))+"\n"+strings.Join(q["scope"], " "))))
	v.Set("state", q.Get("state"))
	u.RawQuery = v.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}
