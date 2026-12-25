// Package approval tracks owner approvals for items the gateway withheld.
// A client that reads a withheld item gets a request; the owner approves or
// denies it on an admin page; while the approval lasts, that client can read
// that one item with the approvable rules lifted.
//
// Requests live in memory: they expire within minutes, the gateway runs on
// one machine, and a restart just means asking again.
package approval

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"slices"
	"sort"
	"sync"
	"time"
)

type Status string

const (
	Pending  Status = "pending"
	Approved Status = "approved"
	Denied   Status = "denied"
)

const (
	// PendingTTL is how long the owner has to decide.
	PendingTTL = 10 * time.Minute
	// GrantTTL is how long an approval releases the item, long enough to
	// page through a long message.
	GrantTTL = 10 * time.Minute
)

type Request struct {
	ID string
	// UserID owns the assistant and the data; only they decide.
	UserID     string
	ClientID   string
	ClientName string
	Tool       string
	// Item identifies what was withheld (account and ID), so a retry is
	// matched however the client phrases its arguments.
	Item    string
	Rule    string
	Lift    map[string]bool
	Summary map[string]string
	// Message tells the client what is being asked, when it isn't about a
	// withheld item. Site is the website it is about, and Remember says the
	// user may allow that site from now on.
	Message  string
	Site     string
	Remember bool
	Status   Status
	Created  time.Time
	Expires  time.Time

	onDecide []func(Status)
}

type Store struct {
	mu   sync.Mutex
	byID map[string]*Request
	now  func() time.Time
}

func NewStore() *Store {
	return &Store{byID: map[string]*Request{}, now: time.Now}
}

var ErrNotFound = errors.New("approval request not found or expired")

// Current returns the live request for this client and item, if any.
func (s *Store) Current(clientID, item string) (Request, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	var best *Request
	for _, r := range s.byID {
		if r.ClientID == clientID && r.Item == item && (best == nil || r.Created.After(best.Created)) {
			best = r
		}
	}
	if best == nil {
		return Request{}, false
	}
	return best.copy(), true
}

// Open creates a pending request, or returns the live one for the same
// client and item so retries don't pile up requests. created reports which;
// callers prompt the owner only for a new request, because a client may
// retry before the owner has decided.
func (s *Store) Open(r Request) (out Request, created bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	for _, x := range s.byID {
		if x.ClientID == r.ClientID && x.Item == r.Item && x.Status == Pending {
			return x.copy(), false
		}
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	r.ID = base64.RawURLEncoding.EncodeToString(b)
	r.Status = Pending
	r.Created = s.now()
	r.Expires = r.Created.Add(PendingTTL)
	r.onDecide = nil
	s.byID[r.ID] = &r
	return r.copy(), true
}

// OnDecide registers f to run once the owner decides, e.g. to tell an MCP
// client its URL elicitation is complete.
func (s *Store) OnDecide(id string, f func(Status)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.byID[id]; ok && r.Status == Pending {
		r.onDecide = append(r.onDecide, f)
	}
}

func (s *Store) Get(id string) (Request, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	r, ok := s.byID[id]
	if !ok {
		return Request{}, ErrNotFound
	}
	return r.copy(), nil
}

// Decide records the owner's answer. Only pending requests can be decided.
func (s *Store) Decide(id string, approve bool) (Request, error) {
	s.mu.Lock()
	s.sweep()
	r, ok := s.byID[id]
	if !ok {
		s.mu.Unlock()
		return Request{}, ErrNotFound
	}
	if r.Status != Pending {
		s.mu.Unlock()
		return r.copy(), errors.New("already " + string(r.Status))
	}
	r.Status = Denied
	if approve {
		r.Status = Approved
	}
	// A denial also stands for GrantTTL so a looping client can't
	// immediately reopen the question.
	r.Expires = s.now().Add(GrantTTL)
	hooks := r.onDecide
	r.onDecide = nil
	out := r.copy()
	s.mu.Unlock()
	for _, f := range hooks {
		f(out.Status)
	}
	return out, nil
}

// Pending lists requests awaiting a decision, oldest first, for the given
// users, or for everyone when none are given.
func (s *Store) Pending(userIDs ...string) []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	var out []Request
	for _, r := range s.byID {
		if r.Status == Pending && (len(userIDs) == 0 || slices.Contains(userIDs, r.UserID)) {
			out = append(out, r.copy())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out
}

func (s *Store) sweep() {
	now := s.now()
	for id, r := range s.byID {
		if now.After(r.Expires) {
			delete(s.byID, id)
		}
	}
}

func (r *Request) copy() Request {
	c := *r
	c.onDecide = nil
	return c
}
