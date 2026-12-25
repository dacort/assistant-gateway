package mac

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// Hub routes tool calls to the Macs connected right now.
type Hub struct {
	Store *Store
	// OwnerID stands in for callers from before users existed.
	OwnerID    func() string
	AccountURL string // where to pair a Mac, for messages to assistants
	// Record writes something the Mac reported (a page the browser opened)
	// to the user's activity log.
	Record func(Mac, Event) error

	AckTimeout  time.Duration // how long a Mac has to accept a call
	CallTimeout time.Duration // how long a call may take in all
	PingEvery   time.Duration
	StickFor    time.Duration // how long to wait for an assistant's Mac before using another

	mu     sync.Mutex
	conns  map[string]*conn // by Mac ID
	last   map[string]use   // the Mac each assistant is using, by pickKey
	closed bool
}

// use is the Mac an assistant last called.
type use struct {
	mac string
	at  time.Time
}

func NewHub(s *Store) *Hub {
	return &Hub{Store: s, AckTimeout: 10 * time.Second, CallTimeout: 60 * time.Second, PingEvery: 20 * time.Second,
		StickFor: 2 * time.Minute, conns: map[string]*conn{}, last: map[string]use{}}
}

// Caller names the assistant a call is for, so the Mac can show it.
type Caller struct {
	ClientID string `json:"client_id"`
	Name     string `json:"name"`
}

// request is one line on the stream down to the Mac.
type request struct {
	Type   string  `json:"type"` // hello | ping | call | cancel
	ID     string  `json:"id,omitempty"`
	Tool   string  `json:"tool,omitempty"`
	Args   any     `json:"args,omitempty"`
	Caller *Caller `json:"caller,omitempty"`
	Name   string  `json:"name,omitempty"` // hello: the Mac's name
}

// reply is what the Mac posts back: first an ack, then a result or error.
type reply struct {
	ID     string          `json:"id"`
	Ack    bool            `json:"ack,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *ToolError      `json:"error,omitempty"`
}

// ToolError is a failure the Mac reported, worded for the assistant.
type ToolError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *ToolError) Error() string { return e.Message }

type pending struct {
	acked chan struct{}
	done  chan reply
}

// conn is one connected Mac.
type conn struct {
	mac     Mac
	version string
	tools   []string
	out     chan request
	gone    chan struct{} // closed when the stream ends
	once    sync.Once

	mu    sync.Mutex
	calls map[string]*pending
}

func (c *conn) close() { c.once.Do(func() { close(c.gone) }) }

// attach makes c the Mac's connection, ending an older one: after sleep the
// Mac can be back before the gateway notices the old stream is dead.
func (h *Hub) attach(c *conn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return false
	}
	if old := h.conns[c.mac.ID]; old != nil {
		old.close()
	}
	h.conns[c.mac.ID] = c
	return true
}

func (h *Hub) detach(c *conn) {
	c.close()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conns[c.mac.ID] == c {
		delete(h.conns, c.mac.ID)
	}
}

func (h *Hub) conn(id string) *conn {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.conns[id]
}

// Close ends every stream so the server can shut down; Macs reconnect to
// the next one.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for _, c := range h.conns {
		c.close()
	}
}

// Remove unpairs one of the user's Macs and cuts it off at once.
func (h *Hub) Remove(userID, id string) error {
	if err := h.Store.remove(userID, id); err != nil {
		return err
	}
	if c := h.conn(id); c != nil {
		c.close()
	}
	return nil
}

// RemoveUser unpairs all of a removed user's Macs.
func (h *Hub) RemoveUser(userID string) error {
	err := h.Store.removeUser(userID)
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.conns {
		if c.mac.UserID == userID {
			c.close()
		}
	}
	return err
}

// Status is a paired Mac and what it offers now.
type Status struct {
	Mac
	Online  bool
	Version string
	Tools   []string // what's turned on in the app; only while online
}

func (h *Hub) user(userID string) string {
	if userID == "" && h.OwnerID != nil {
		return h.OwnerID()
	}
	return userID
}

// List returns the user's Macs.
func (h *Hub) List(userID string) ([]Status, error) {
	macs, err := h.Store.List(h.user(userID))
	if err != nil {
		return nil, err
	}
	out := make([]Status, 0, len(macs))
	for _, m := range macs {
		st := Status{Mac: m}
		if c := h.conn(m.ID); c != nil {
			st.Online, st.Version, st.Tools = true, c.version, c.tools
		}
		out = append(out, st)
	}
	return out, nil
}

// pickKey names one assistant's use of one kind of tool. The browser counts
// separately, since it may be turned on on only one of several Macs.
func pickKey(userID, clientID, tool string) string {
	kind := "data"
	if strings.HasPrefix(tool, "browser_") {
		kind = "browser"
	}
	return userID + "\x00" + clientID + "\x00" + kind
}

// pick chooses the user's connected Mac that offers tool, or explains why
// there is none. An assistant stays with the Mac it used last, because note
// IDs and browser pages mean nothing on another one; a new assistant gets the
// Mac that was paired first.
func (h *Hub) pick(userID, clientID, tool string) (*conn, error) {
	macs, err := h.List(userID)
	if err != nil {
		return nil, err
	}
	if len(macs) == 0 {
		return nil, fmt.Errorf("no Mac is paired with this gateway; the user can add one at %s", h.AccountURL)
	}
	offline := func(name string) error {
		return fmt.Errorf("the user's Mac (%s) isn't connected; it may be asleep, offline or have the gateway's app closed", name)
	}
	key := pickKey(h.user(userID), clientID, tool)
	h.mu.Lock()
	defer h.mu.Unlock()
	last := h.last[key]
	var best *conn
	online := false
	for _, m := range macs {
		c := h.conns[m.ID]
		if c == nil {
			if m.ID == last.mac && time.Since(last.at) < h.StickFor {
				return nil, offline(m.Name)
			}
			continue
		}
		online = true
		if slices.Contains(c.tools, tool) && (best == nil || m.ID == last.mac) {
			best = c
		}
	}
	switch {
	case best != nil:
		h.last[key] = use{best.mac.ID, time.Now()}
		return best, nil
	case online:
		return nil, fmt.Errorf("the user's Mac is connected but %s is turned off, or its app is too old; the user can check the gateway's app on their Mac", tool)
	default:
		return nil, offline(macs[0].Name)
	}
}

var errLost = errors.New("the connection to the user's Mac was lost during the call, so it may or may not have finished; check before trying again")

// Call runs a tool on the user's Mac and returns its JSON object. A Mac runs
// a call only after its ack is accepted here, so a call that fails for want
// of an ack never ran; any later failure says the outcome is unknown.
// Nothing is retried.
func (h *Hub) Call(ctx context.Context, userID string, caller Caller, tool string, args any) (map[string]any, error) {
	c, err := h.pick(userID, caller.ClientID, tool)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, h.CallTimeout)
	defer cancel()
	id := hex.EncodeToString(randomBytes(12))
	p := &pending{acked: make(chan struct{}), done: make(chan reply, 1)}
	c.mu.Lock()
	c.calls[id] = p
	c.mu.Unlock()

	acked := false
	// forget stops accepting replies; false means an ack slipped in first.
	forget := func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		select {
		case <-p.acked:
			if !acked {
				return false
			}
		default:
		}
		delete(c.calls, id)
		return true
	}
	defer func() { acked = true; forget() }()

	ackTimer := time.NewTimer(h.AckTimeout)
	defer ackTimer.Stop()
	notRun := fmt.Errorf("the user's Mac (%s) didn't answer; it may be asleep. Nothing was done", c.mac.Name)
	select {
	case c.out <- request{Type: "call", ID: id, Tool: tool, Args: args, Caller: &caller}:
	case <-c.gone:
		return nil, notRun
	case <-ackTimer.C:
		return nil, notRun
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	finish := func(r reply) (map[string]any, error) {
		if r.Error != nil {
			return nil, r.Error
		}
		var out map[string]any
		if err := json.Unmarshal(r.Result, &out); err != nil || out == nil {
			return nil, errors.New("the user's Mac sent a result the gateway couldn't read")
		}
		return out, nil
	}
	ackC, timeC := p.acked, ackTimer.C
	for {
		select {
		case <-ackC:
			acked, ackC, timeC = true, nil, nil
		case r := <-p.done:
			return finish(r)
		case <-timeC:
			if forget() {
				return nil, notRun
			}
			timeC = nil
		case <-c.gone:
			if !acked && forget() {
				return nil, notRun
			}
			// The result may have been posted just before the stream ended.
			select {
			case r := <-p.done:
				return finish(r)
			default:
				return nil, errLost
			}
		case <-ctx.Done():
			select {
			case r := <-p.done: // it finished just in time
				return finish(r)
			default:
			}
			select {
			case c.out <- request{Type: "cancel", ID: id}:
			default:
			}
			if !acked && forget() {
				return nil, notRun
			}
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, fmt.Errorf("the user's Mac took too long, so %s may or may not have finished; check before trying again", tool)
			}
			return nil, ctx.Err()
		}
	}
}

// deliver hands a reply to the call waiting for it. False means nobody is:
// the call timed out, was cancelled, or belongs to another Mac.
func (c *conn) deliver(r reply) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.calls[r.ID]
	if p == nil {
		return false
	}
	acked := false
	select {
	case <-p.acked:
		acked = true
	default:
	}
	if r.Ack {
		if !acked {
			close(p.acked)
		}
		return !acked
	}
	if !acked { // a result without permission to run
		return false
	}
	select {
	case p.done <- r:
		delete(c.calls, r.ID)
		return true
	default:
		return false
	}
}
