package mac

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type env struct {
	*testing.T
	hub    *Hub
	url    string
	events []Event
}

func setup(t *testing.T) *env {
	t.Helper()
	s, err := OpenStore(filepath.Join(t.TempDir(), "macs.db"))
	if err != nil {
		t.Fatal(err)
	}
	e := &env{T: t, hub: NewHub(s)}
	e.hub.AckTimeout, e.hub.CallTimeout = 300*time.Millisecond, time.Second
	e.hub.Record = func(_ Mac, ev Event) error { e.events = append(e.events, ev); return nil }
	mux := http.NewServeMux()
	e.hub.Routes(mux, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv := httptest.NewServer(mux)
	e.url = srv.URL
	t.Cleanup(func() { e.hub.Close(); srv.Close(); s.Close() })
	return e
}

func (e *env) post(path, key string, body any) (int, map[string]string) {
	e.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", e.url+path, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (e *env) pair(user string) (id, key string) {
	e.Helper()
	code, err := e.hub.Store.NewCode(user)
	if err != nil {
		e.Fatal(err)
	}
	status, out := e.post(PairPath, "", map[string]string{"code": strings.ToLower(code), "name": user + "'s Mac"})
	if status != 200 {
		e.Fatal(status, out)
	}
	return out["id"], out["key"]
}

type line struct {
	Type, ID, Tool, Name string
	Args                 map[string]any
	Caller               Caller
}

// stream is a stand-in helper's open connection. It reads calls and leaves
// answering to the test.
type stream struct {
	lines chan line
	stop  func()
}

func (e *env) connect(key string, tools ...string) *stream {
	e.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	b, _ := json.Marshal(map[string]any{"version": "test", "tools": tools})
	req, _ := http.NewRequestWithContext(ctx, "POST", e.url+ConnectPath, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.Fatal(err)
	}
	if resp.StatusCode != 200 {
		e.Fatal("connect:", resp.Status)
	}
	s := &stream{lines: make(chan line, 10), stop: cancel}
	e.Cleanup(cancel)
	go func() {
		defer close(s.lines)
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			var l line
			_ = json.Unmarshal(sc.Bytes(), &l)
			if l.Type != "ping" {
				s.lines <- l
			}
		}
	}()
	if l := s.next(e); l.Type != "hello" {
		e.Fatalf("first line %+v", l)
	}
	return s
}

func (s *stream) next(e *env) line {
	e.Helper()
	select {
	case l, ok := <-s.lines:
		if !ok {
			return line{Type: "closed"}
		}
		return l
	case <-time.After(3 * time.Second):
		e.Fatal("nothing arrived")
		return line{}
	}
}

type outcome struct {
	res map[string]any
	err error
}

func (e *env) call(user, tool string) chan outcome {
	ch := make(chan outcome, 1)
	go func() {
		res, err := e.hub.Call(context.Background(), user, Caller{ClientID: "c1", Name: "Claude"}, tool, map[string]any{"q": "x"})
		ch <- outcome{res, err}
	}()
	return ch
}

func (e *env) wantErr(ch chan outcome, text string) {
	e.Helper()
	if o := <-ch; o.err == nil || !strings.Contains(o.err.Error(), text) {
		e.Fatalf("got %v, %v; want an error with %q", o.res, o.err, text)
	}
}

func TestCallRoundTrip(t *testing.T) {
	e := setup(t)
	_, key := e.pair("u1")
	s := e.connect(key, "search_notes")
	ch := e.call("u1", "search_notes")
	l := s.next(e)
	if l.Type != "call" || l.Tool != "search_notes" || l.Args["q"] != "x" || l.Caller.Name != "Claude" {
		t.Fatalf("%+v", l)
	}
	// A result can't arrive before the gateway let the call run.
	if st, _ := e.post(RepliesPath, key, map[string]any{"id": l.ID, "result": map[string]any{}}); st != http.StatusGone {
		t.Fatal("result without ack:", st)
	}
	if st, _ := e.post(RepliesPath, key, map[string]any{"id": l.ID, "ack": true}); st != http.StatusNoContent {
		t.Fatal("ack:", st)
	}
	if st, _ := e.post(RepliesPath, key, map[string]any{"id": l.ID, "ack": true}); st != http.StatusGone {
		t.Fatal("second ack:", st)
	}
	if st, _ := e.post(RepliesPath, key, map[string]any{"id": l.ID, "result": map[string]any{"ok": 1}}); st != http.StatusNoContent {
		t.Fatal("result:", st)
	}
	if o := <-ch; o.err != nil || o.res["ok"] != 1.0 {
		t.Fatal(o)
	}

	ch = e.call("u1", "search_notes")
	l = s.next(e)
	e.post(RepliesPath, key, map[string]any{"id": l.ID, "ack": true})
	e.post(RepliesPath, key, map[string]any{"id": l.ID, "error": map[string]string{"code": "locked", "message": "that note is locked"}})
	o := <-ch
	var te *ToolError
	if !errors.As(o.err, &te) || te.Code != "locked" {
		t.Fatal(o)
	}
}

func TestWhyNoMac(t *testing.T) {
	e := setup(t)
	e.hub.AccountURL = "https://gw/account/mac"
	e.wantErr(e.call("u1", "search_notes"), "https://gw/account/mac")
	_, key := e.pair("u1")
	e.wantErr(e.call("u1", "search_notes"), "isn't connected")
	e.connect(key, "browser_open")
	e.wantErr(e.call("u1", "search_notes"), "turned off")
	// Someone else's Mac is never used.
	_, other := e.pair("u2")
	e.connect(other, "search_notes")
	e.wantErr(e.call("u1", "search_notes"), "turned off")
	// Callers from before users existed are the owner.
	e.hub.OwnerID = func() string { return "u1" }
	e.wantErr(e.call("", "search_notes"), "turned off")
}

func TestUnansweredCallNeverRunsLater(t *testing.T) {
	e := setup(t)
	_, key := e.pair("u1")
	s := e.connect(key, "browser_click")
	ch := e.call("u1", "browser_click")
	l := s.next(e)
	e.wantErr(ch, "Nothing was done")
	if st, _ := e.post(RepliesPath, key, map[string]any{"id": l.ID, "ack": true}); st != http.StatusGone {
		t.Fatal("a late ack must be refused:", st)
	}
}

func TestUnknownOutcome(t *testing.T) {
	e := setup(t)
	_, key := e.pair("u1")
	s := e.connect(key, "browser_click")

	ch := e.call("u1", "browser_click")
	l := s.next(e)
	e.post(RepliesPath, key, map[string]any{"id": l.ID, "ack": true})
	e.wantErr(ch, "may or may not have finished")
	if c := s.next(e); c.Type != "cancel" || c.ID != l.ID {
		t.Fatalf("the Mac should be told to stop: %+v", c)
	}

	ch = e.call("u1", "browser_click")
	l = s.next(e)
	e.post(RepliesPath, key, map[string]any{"id": l.ID, "ack": true})
	s.stop()
	e.wantErr(ch, "may or may not have finished")
}

func TestAnotherMacCannotAnswer(t *testing.T) {
	e := setup(t)
	_, key := e.pair("u1")
	_, other := e.pair("u2")
	s := e.connect(key, "search_notes")
	e.connect(other, "search_notes")
	e.call("u1", "search_notes")
	l := s.next(e)
	if st, _ := e.post(RepliesPath, other, map[string]any{"id": l.ID, "ack": true}); st != http.StatusGone {
		t.Fatal(st)
	}
}

func TestReconnectReplacesOldStream(t *testing.T) {
	e := setup(t)
	_, key := e.pair("u1")
	old := e.connect(key, "search_notes")
	cur := e.connect(key, "search_notes")
	if l := old.next(e); l.Type != "closed" {
		t.Fatalf("%+v", l)
	}
	e.call("u1", "search_notes")
	if l := cur.next(e); l.Type != "call" {
		t.Fatalf("%+v", l)
	}
}

func TestRemoveCutsOffAtOnce(t *testing.T) {
	e := setup(t)
	id, key := e.pair("u1")
	s := e.connect(key, "search_notes")
	if err := e.hub.Remove("u2", id); err == nil {
		t.Fatal("removed someone else's Mac")
	}
	if err := e.hub.Remove("u1", id); err != nil {
		t.Fatal(err)
	}
	if l := s.next(e); l.Type != "closed" {
		t.Fatalf("%+v", l)
	}
	for _, p := range []string{ConnectPath, RepliesPath, EventsPath} {
		if st, _ := e.post(p, key, map[string]any{}); st != http.StatusUnauthorized {
			t.Fatal(p, st)
		}
	}
}

func TestCodes(t *testing.T) {
	e := setup(t)
	now := time.Now()
	e.hub.Store.now = func() time.Time { return now }
	first, _ := e.hub.Store.NewCode("u1")
	second, _ := e.hub.Store.NewCode("u1")
	if _, _, err := e.hub.Store.Pair(first, "x"); !errors.Is(err, ErrBadCode) {
		t.Fatal("a new code should replace the old one:", err)
	}
	if _, _, err := e.hub.Store.Pair(second, "x"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.hub.Store.Pair(second, "x"); !errors.Is(err, ErrBadCode) {
		t.Fatal("codes work once:", err)
	}
	late, _ := e.hub.Store.NewCode("u1")
	now = now.Add(CodeTTL)
	if _, _, err := e.hub.Store.Pair(late, "x"); !errors.Is(err, ErrBadCode) {
		t.Fatal("codes expire:", err)
	}
}

func TestEvents(t *testing.T) {
	e := setup(t)
	_, key := e.pair("u1")
	send := func(kind string, at time.Time) int {
		st, _ := e.post(EventsPath, key, map[string]any{"events": []Event{{Time: at, Kind: kind, Detail: map[string]string{"url": strings.Repeat("x", 600)}}}})
		return st
	}
	if st := send("browser_visit", time.Now().Add(time.Hour)); st != http.StatusNoContent {
		t.Fatal(st)
	}
	if len(e.events) != 1 || e.events[0].Time.After(time.Now()) || len(e.events[0].Detail["url"]) > 510 {
		t.Fatalf("%+v", e.events)
	}
	if st := send("Read Note", time.Now()); st != http.StatusBadRequest {
		t.Fatal(st)
	}
}

func TestAssistantStaysWithItsMac(t *testing.T) {
	e := setup(t)
	idA, keyA := e.pair("u1")
	e.hub.Store.now = func() time.Time { return time.Now().Add(time.Minute) } // paired later
	idB, keyB := e.pair("u1")
	picks := func(client, tool, want string) {
		t.Helper()
		got := "none"
		if c, err := e.hub.pick("u1", client, tool); err == nil {
			got = c.mac.ID
		}
		if got != want {
			t.Fatalf("%s %s: got %s, want %s (A %s, B %s)", client, tool, got, want, idA, idB)
		}
	}
	b := e.connect(keyB, "read_note", "browser_open")
	picks("c1", "read_note", idB)
	a := e.connect(keyA, "read_note")
	picks("c1", "read_note", idB)    // the newer connection doesn't take over
	picks("c2", "read_note", idA)    // a new assistant gets the first one paired
	picks("c2", "browser_open", idB) // the only one offering it
	picks("c2", "read_note", idA)    // which doesn't move its notes

	b.stop()
	for deadline := time.Now().Add(3 * time.Second); e.hub.conn(idB) != nil && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	picks("c1", "read_note", "none") // probably just the network
	e.hub.StickFor = 0
	picks("c1", "read_note", idA)
	_ = a
}

func TestEventsAreLoggedOnceAndCannotLookLikeCalls(t *testing.T) {
	e := setup(t)
	_, key := e.pair("u1")
	send := func(ev map[string]any) int {
		st, _ := e.post(EventsPath, key, map[string]any{"events": []any{ev}})
		return st
	}
	visit := map[string]any{"id": "e1", "time": time.Now().Add(-time.Hour), "kind": "browser_visit"}
	for range 2 {
		if st := send(visit); st != http.StatusNoContent {
			t.Fatal(st)
		}
	}
	if len(e.events) != 1 || e.events[0].Detail["received"] == "" {
		t.Fatalf("%+v", e.events)
	}
	if st := send(map[string]any{"kind": "search_mail"}); st != http.StatusBadRequest || len(e.events) != 1 {
		t.Fatal(st, e.events)
	}
}

func TestUnpairFromTheMac(t *testing.T) {
	e := setup(t)
	_, key := e.pair("u1")
	s := e.connect(key, "read_note")
	if st, _ := e.post(UnpairPath, key, map[string]any{}); st != http.StatusNoContent {
		t.Fatal(st)
	}
	if l := s.next(e); l.Type != "closed" {
		t.Fatalf("%+v", l)
	}
	if st, _ := e.post(ConnectPath, key, map[string]any{}); st != http.StatusUnauthorized {
		t.Fatal(st)
	}
}
