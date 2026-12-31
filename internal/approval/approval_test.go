package approval

import (
	"bytes"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func clock(s *Store, start time.Time) *time.Time {
	now := start
	s.now = func() time.Time { return now }
	return &now
}

func pending(t *testing.T, s *Store, users ...string) []Request {
	t.Helper()
	p, err := s.Pending(users...)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLifecycle(t *testing.T) {
	s := NewStore()
	now := clock(s, time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC))

	r, created, err := s.Open(Request{ClientID: "c1", Item: "me@x:t1", Rule: "sign_in_code",
		Lift: map[string]bool{"sign_in_code": true}, Summary: map[string]string{"subject": "Your code"}})
	if err != nil || !created {
		t.Fatalf("open: %v %v", created, err)
	}
	if again, created2, _ := s.Open(Request{ClientID: "c1", Item: "me@x:t1"}); created2 || again.ID != r.ID {
		t.Fatal("a retry should reuse the pending request")
	}
	if other, _, _ := s.Open(Request{ClientID: "c2", Item: "me@x:t1"}); other.ID == r.ID {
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
	cur, ok, err := s.Current("c1", "me@x:t1")
	if err != nil || !ok || cur.Status != Approved || !cur.Lift["sign_in_code"] || cur.Summary["subject"] != "Your code" {
		t.Fatalf("current: %+v %v %v", cur, ok, err)
	}

	// Paging a long message is several reads under one grant.
	for range 3 {
		if err := s.Use(cur.ID); err != nil {
			t.Fatal(err)
		}
	}
	if cur, _, _ := s.Current("c1", "me@x:t1"); cur.Uses != 3 || cur.Status != Approved {
		t.Fatalf("grant should outlast reads: %+v", cur)
	}

	*now = now.Add(GrantTTL + time.Second)
	if _, ok, _ := s.Current("c1", "me@x:t1"); ok {
		t.Fatal("grant should expire")
	}
	if p := pending(t, s); len(p) != 0 {
		t.Fatalf("the other client's request expired too: %v", p)
	}
	// Once expired, the same client and item can ask again.
	if _, created, err := s.Open(Request{ClientID: "c1", Item: "me@x:t1"}); err != nil || !created {
		t.Fatalf("reopen after expiry: %v %v", created, err)
	}
}

func TestDenialStands(t *testing.T) {
	s := NewStore()
	now := clock(s, time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC))
	r, _, _ := s.Open(Request{ClientID: "c1", Item: "a"})
	if _, err := s.Decide(r.ID, false); err != nil {
		t.Fatal(err)
	}
	if again, created, _ := s.Open(Request{ClientID: "c1", Item: "a"}); !created && again.ID == r.ID {
		t.Fatal("open after a denial should not return the denied request as pending")
	}
	*now = now.Add(time.Minute)
	if cur, ok, _ := s.Current("c1", "a"); !ok || cur.Status == Approved {
		t.Fatalf("denied item must not be released: %+v", cur)
	}
}

func TestPendingByUser(t *testing.T) {
	s := NewStore()
	s.Open(Request{UserID: "alice", ClientID: "c1", Item: "a"})
	s.Open(Request{UserID: "", ClientID: "c2", Item: "b"})
	if got := pending(t, s, "alice"); len(got) != 1 || got[0].UserID != "alice" {
		t.Fatalf("alice sees %v", got)
	}
	if got := pending(t, s, "bob"); len(got) != 0 {
		t.Fatalf("bob sees %v", got)
	}
	if got := pending(t, s); len(got) != 2 {
		t.Fatalf("all: %v", got)
	}
}

// The point of the database: a restart (deploy, or Fly stopping the idle
// machine) keeps pending requests and grants.
func TestSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "approvals.db")
	// Open sweeps by the real clock, so the test starts now.
	start := time.Now()

	s1, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	clock(s1, start)
	granted, _, _ := s1.Open(Request{UserID: "alice", ClientID: "c1", Item: "me@x:t1", Rule: "r",
		Lift: map[string]bool{"r": true}})
	waiting, _, _ := s1.Open(Request{UserID: "alice", ClientID: "c1", Item: "me@x:t2", Rule: "r",
		Message: "open a page", Site: "example.com", Remember: true})
	stale, _, _ := s1.Open(Request{UserID: "alice", ClientID: "c1", Item: "me@x:t3", Rule: "r"})
	if _, err := s1.Decide(granted.ID, true); err != nil {
		t.Fatal(err)
	}
	s1.Close()

	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	now := clock(s2, start.Add(time.Minute))
	if cur, ok, err := s2.Current("c1", "me@x:t1"); err != nil || !ok || cur.Status != Approved || !cur.Lift["r"] {
		t.Fatalf("grant lost on restart: %+v %v %v", cur, ok, err)
	}
	again, created, _ := s2.Open(Request{ClientID: "c1", Item: "me@x:t2"})
	if created || again.ID != waiting.ID {
		t.Fatal("a retry after a restart should find the waiting request")
	}
	if again.Message != "open a page" || again.Site != "example.com" || !again.Remember {
		t.Fatalf("browser request fields lost on restart: %+v", again)
	}
	if _, err := s2.Decide(waiting.ID, true); err != nil {
		t.Fatalf("the owner can still decide after a restart: %v", err)
	}

	// Expired rows are deleted, not just hidden.
	*now = start.Add(PendingTTL + time.Second)
	if err := s2.sweep(); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s2.db.QueryRow(`SELECT COUNT(*) FROM approvals WHERE id = ?`, stale.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("expired request kept on disk: %d %v", n, err)
	}
}

// Expired rows are deleted by the background sweep, not only when a new
// request opens, and secure_delete leaves no readable copy in the file.
func TestExpiredRowsAreScrubbed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "approvals.db")
	var mu sync.Mutex
	now := time.Now()
	clockNow := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }

	s, err := open(path, clockNow, 10*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	const subject = "Your sign-in code 482913"
	if _, _, err := s.Open(Request{UserID: "alice", ClientID: "c1", Item: "me@x:t1",
		Summary: map[string]string{"subject": subject}}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	now = now.Add(PendingTTL + time.Second)
	mu.Unlock()

	deadline := time.Now().Add(5 * time.Second)
	for {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM approvals`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expired row still stored after the sweep interval (%d rows)", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{path, path + "-wal"} {
		b, err := os.ReadFile(f)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte(subject)) {
			t.Fatalf("%s still holds the expired request's subject", filepath.Base(f))
		}
	}
}

func TestDeleteUser(t *testing.T) {
	s := NewStore()
	s.Open(Request{UserID: "alice", ClientID: "c1", Item: "a"})
	s.Open(Request{UserID: "bob", ClientID: "c2", Item: "b"})
	if err := s.DeleteUser("alice"); err != nil {
		t.Fatal(err)
	}
	if got := pending(t, s); len(got) != 1 || got[0].UserID != "bob" {
		t.Fatalf("after removing alice: %v", got)
	}
}
