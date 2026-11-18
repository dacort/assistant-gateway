package approval

import (
	"testing"
	"time"
)

func TestLifecycle(t *testing.T) {
	s := NewStore()
	now := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }

	r, created := s.Open(Request{ClientID: "c1", Item: "me@x:t1", Rule: "sign_in_code"})
	if again, created2 := s.Open(Request{ClientID: "c1", Item: "me@x:t1"}); !created || created2 || again.ID != r.ID {
		t.Fatal("a retry should reuse the pending request")
	}
	if other, _ := s.Open(Request{ClientID: "c2", Item: "me@x:t1"}); other.ID == r.ID {
		t.Fatal("approvals are per client")
	}

	var told Status
	s.OnDecide(r.ID, func(st Status) { told = st })
	if _, err := s.Decide(r.ID, true); err != nil {
		t.Fatal(err)
	}
	if told != Approved {
		t.Fatalf("hook got %q", told)
	}
	if _, err := s.Decide(r.ID, false); err == nil {
		t.Fatal("a decided request can't be decided again")
	}
	if cur, ok := s.Current("c1", "me@x:t1"); !ok || cur.Status != Approved {
		t.Fatalf("current: %+v %v", cur, ok)
	}

	now = now.Add(GrantTTL + time.Second)
	if _, ok := s.Current("c1", "me@x:t1"); ok {
		t.Fatal("grant should expire")
	}
	if len(s.Pending()) != 0 {
		t.Fatalf("the other client's request expired too: %v", s.Pending())
	}
}

func TestPendingByUser(t *testing.T) {
	s := NewStore()
	s.Open(Request{UserID: "alice", ClientID: "c1", Item: "a"})
	s.Open(Request{UserID: "", ClientID: "c2", Item: "b"})
	if got := s.Pending("alice"); len(got) != 1 || got[0].UserID != "alice" {
		t.Fatalf("alice sees %v", got)
	}
	if got := s.Pending("bob"); len(got) != 0 {
		t.Fatalf("bob sees %v", got)
	}
	if got := s.Pending(); len(got) != 2 {
		t.Fatalf("all: %v", got)
	}
}
