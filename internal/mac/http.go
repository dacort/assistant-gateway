package mac

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Paths the helper app uses. They take the Mac's key as a bearer token,
// except pairing, which takes a one-time code.
const (
	PairPath    = "/mac/v1/pair"
	ConnectPath = "/mac/v1/connect"
	RepliesPath = "/mac/v1/replies"
	EventsPath  = "/mac/v1/events"
	UnpairPath  = "/mac/v1/unpair"
)

const (
	maxResult = 4 << 20
	maxSmall  = 64 << 10
	maxTools  = 100
	maxEvents = 100
)

// Event is something that happened on the Mac outside a tool result, such as
// the agent's browser opening a page.
type Event struct {
	ID     string            `json:"id"` // optional; the same ID is recorded once
	Time   time.Time         `json:"time"`
	Kind   string            `json:"kind"`
	Detail map[string]string `json:"detail"`
}

func (h *Hub) Routes(mux *http.ServeMux, log *slog.Logger) {
	mux.HandleFunc("POST "+PairPath, func(w http.ResponseWriter, r *http.Request) { h.pair(w, r, log) })
	mux.HandleFunc("POST "+ConnectPath, h.withMac(h.connect))
	mux.HandleFunc("POST "+RepliesPath, h.withMac(h.replies))
	mux.HandleFunc("POST "+EventsPath, h.withMac(h.events))
	mux.HandleFunc("POST "+UnpairPath, h.withMac(h.unpair))
}

func fail(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func decode(w http.ResponseWriter, r *http.Request, max int64, v any) bool {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, max)).Decode(v)
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		fail(w, http.StatusRequestEntityTooLarge, "too large")
	case err != nil:
		fail(w, http.StatusBadRequest, "expected JSON")
	}
	return err == nil
}

func (h *Hub) pair(w http.ResponseWriter, r *http.Request, log *slog.Logger) {
	var in struct {
		Code string `json:"code"`
		Name string `json:"name"`
	}
	if !decode(w, r, maxSmall, &in) {
		return
	}
	m, key, err := h.Store.Pair(in.Code, in.Name)
	if errors.Is(err, ErrBadCode) {
		fail(w, http.StatusForbidden, err.Error())
		return
	}
	if err != nil {
		log.Error("pairing a Mac failed", "err", err)
		fail(w, http.StatusInternalServerError, "server error")
		return
	}
	log.Info("mac paired", "mac", m.ID, "user", m.UserID)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]string{"id": m.ID, "name": m.Name, "key": key})
}

func (h *Hub) withMac(next func(http.ResponseWriter, *http.Request, Mac)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			fail(w, http.StatusUnauthorized, ErrBadKey.Error())
			return
		}
		m, err := h.Store.ByKey(key)
		if errors.Is(err, ErrBadKey) {
			fail(w, http.StatusUnauthorized, err.Error())
			return
		}
		if err != nil {
			fail(w, http.StatusInternalServerError, "server error")
			return
		}
		next(w, r, m)
	}
}

// connect is the stream down to the Mac: one JSON object per line, until
// either side goes away.
func (h *Hub) connect(w http.ResponseWriter, r *http.Request, m Mac) {
	var hello struct {
		Version string   `json:"version"`
		Tools   []string `json:"tools"`
	}
	if !decode(w, r, maxSmall, &hello) {
		return
	}
	if len(hello.Tools) > maxTools {
		fail(w, http.StatusBadRequest, "too many tools")
		return
	}
	slices.Sort(hello.Tools)
	c := &conn{mac: m, version: clip(hello.Version, 40), tools: hello.Tools,
		out: make(chan request, 16), gone: make(chan struct{}), calls: map[string]*pending{}}
	if !h.attach(c) {
		fail(w, http.StatusServiceUnavailable, "restarting")
		return
	}
	defer h.detach(c)
	// The Mac may have been removed between the key check and attach.
	if macs, err := h.Store.List(m.UserID); err != nil || !slices.ContainsFunc(macs, func(x Mac) bool { return x.ID == m.ID }) {
		fail(w, http.StatusUnauthorized, ErrBadKey.Error())
		return
	}
	_ = h.Store.seen(m.ID)
	defer func() { _ = h.Store.seen(m.ID) }()

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	defer func() { _ = rc.SetWriteDeadline(time.Time{}) }() // the connection may be reused
	enc := json.NewEncoder(w)
	send := func(v request) bool {
		// A stuck stream must not hold its goroutine for ever.
		_ = rc.SetWriteDeadline(time.Now().Add(15 * time.Second))
		return enc.Encode(v) == nil && rc.Flush() == nil
	}
	if !send(request{Type: "hello", Name: m.Name}) {
		return
	}
	ping := time.NewTicker(h.PingEvery)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-c.gone:
			return
		case v := <-c.out:
			if !send(v) {
				return
			}
		case <-ping.C:
			if !send(request{Type: "ping"}) {
				return
			}
		}
	}
}

// replies takes an ack, a result or an error for one call. 410 to an ack
// means the call is no longer wanted and must not run.
func (h *Hub) replies(w http.ResponseWriter, r *http.Request, m Mac) {
	var in reply
	if !decode(w, r, maxResult, &in) {
		return
	}
	c := h.conn(m.ID)
	if c == nil || !c.deliver(in) {
		fail(w, http.StatusGone, "that call is no longer waiting")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// eventKinds are the only things a Mac can report. They share the log with
// tool calls, so a Mac mustn't be able to write a line that looks like one.
var eventKinds = []string{"browser_visit", "browser_blocked", "browser_handoff_start", "browser_handoff_end"}

// unpair lets the app give up its own key when the user unpairs there.
func (h *Hub) unpair(w http.ResponseWriter, _ *http.Request, m Mac) {
	if err := h.Remove(m.UserID, m.ID); err != nil {
		fail(w, http.StatusInternalServerError, "server error")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Hub) events(w http.ResponseWriter, r *http.Request, m Mac) {
	var in struct {
		Events []Event `json:"events"`
	}
	if !decode(w, r, maxSmall, &in) {
		return
	}
	if len(in.Events) > maxEvents {
		fail(w, http.StatusBadRequest, "too many events")
		return
	}
	now := time.Now()
	for i := range in.Events {
		e := &in.Events[i]
		if !slices.Contains(eventKinds, e.Kind) || len(e.Detail) > 10 || len(e.ID) > 64 {
			fail(w, http.StatusBadRequest, "malformed event")
			return
		}
		for k, v := range e.Detail {
			e.Detail[k] = clip(v, 500)
		}
		// Events can wait on the Mac while it's offline, but not claim any time.
		if e.Time.After(now) || e.Time.Before(now.Add(-7*24*time.Hour)) {
			e.Time = now
		}
		delete(e.Detail, "received") // ours to say
		if now.Sub(e.Time) > time.Minute {
			if e.Detail == nil {
				e.Detail = map[string]string{}
			}
			e.Detail["received"] = now.UTC().Format(time.RFC3339)
		}
	}
	for _, e := range in.Events {
		if h.Record == nil {
			break
		}
		// The app sends a batch again if it didn't hear back, and the log
		// can't be edited afterwards.
		done, err := h.Store.recorded(m.ID, e.ID)
		if err == nil && !done {
			if err = h.Record(m, e); err == nil {
				err = h.Store.markRecorded(m.ID, e.ID)
			}
		}
		if err != nil {
			fail(w, http.StatusInternalServerError, "server error")
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func clip(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
}
