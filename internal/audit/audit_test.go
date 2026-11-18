package audit

import (
	"path/filepath"
	"testing"
	"time"
)

func TestAppendOnly(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for _, c := range []string{"a", "b", "a"} {
		if err := l.Record(Entry{ClientID: c, ClientName: "n-" + c, Profile: "default", Tool: "whoami", Decision: "allow"}); err != nil {
			t.Fatal(err)
		}
	}
	all, _ := l.Recent(Filter{}, 10)
	if len(all) != 3 || all[0].ID < all[2].ID {
		t.Fatalf("recent: %+v", all)
	}
	onlyA, _ := l.Recent(Filter{ClientID: "a"}, 10)
	if len(onlyA) != 2 {
		t.Fatalf("filter: %d", len(onlyA))
	}
	if err := l.Record(Entry{UserID: "u1", ClientID: "z", Tool: "whoami"}); err != nil {
		t.Fatal(err)
	}
	if mine, _ := l.Recent(Filter{Users: []string{"u1"}}, 10); len(mine) != 1 || mine[0].UserID != "u1" {
		t.Fatalf("per-user filter: %+v", mine)
	}
	if owner, _ := l.Recent(Filter{Users: []string{"owner", ""}}, 10); len(owner) != 3 {
		t.Fatalf("owner should see pre-user rows: %d", len(owner))
	}
	if none, _ := l.Recent(Filter{Users: []string{}}, 10); len(none) != 0 {
		t.Fatalf("empty user list should match nothing: %d", len(none))
	}
	if cs, _ := l.Clients(Filter{Users: []string{"u1"}}); len(cs) != 1 || cs[0].ClientID != "z" {
		t.Fatalf("clients for u1: %+v", cs)
	}
	if _, err := l.db.Exec(`UPDATE calls SET tool='x'`); err == nil {
		t.Fatal("update should be rejected")
	}
	if _, err := l.db.Exec(`DELETE FROM calls`); err == nil {
		t.Fatal("delete should be rejected")
	}
	cs, _ := l.Clients(Filter{})
	if len(cs) != 3 {
		t.Fatalf("clients: %+v", cs)
	}
}

func TestFiltersAndHistogram(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	now := time.Date(2026, 11, 18, 12, 30, 0, 0, time.UTC)
	rows := []Entry{
		{Time: now.Add(-50 * time.Hour), Tool: "search_mail", Args: `{"query":"old"}`, Decision: "allow"},
		{Time: now.Add(-3 * time.Hour), Tool: "search_mail", Args: `{"query":"100%_off"}`, Decision: "allow", Redactions: `{"redactions":{"card_number":1}}`},
		{Time: now.Add(-2 * time.Hour), Tool: "read_thread", Args: `{"thread_id":"x"}`, Decision: "withheld"},
		{Time: now.Add(-90 * time.Minute), Tool: "read_repo_file", Args: `{}`, Decision: "deny"},
		{Time: now.Add(-10 * time.Minute), Tool: "list_events", Args: `{"days":7}`, Decision: "allow"},
	}
	for _, e := range rows {
		if err := l.Record(e); err != nil {
			t.Fatal(err)
		}
	}
	day := now.Add(-24 * time.Hour)
	for _, c := range []struct {
		name string
		f    Filter
		want int
	}{
		{"all", Filter{}, 5},
		{"since", Filter{Since: day}, 4},
		{"search tool", Filter{Search: "MAIL"}, 2},
		{"search args", Filter{Search: "thread_id"}, 1},
		{"search is literal", Filter{Search: "0%_o"}, 1},
		{"search wildcard chars", Filter{Search: "%"}, 1},
		{"allowed", Filter{Result: ResultAllowed}, 2},
		{"changed", Filter{Result: ResultChanged}, 1},
		{"held", Filter{Result: ResultHeld}, 1},
		{"denied", Filter{Result: ResultDenied, Since: day}, 1},
		{"unknown result is ignored", Filter{Result: "nope"}, 5},
	} {
		if n, err := l.Count(c.f); err != nil || n != c.want {
			t.Errorf("%s: got %d (%v), want %d", c.name, n, err, c.want)
		}
	}
	if page, _ := l.Page(Filter{}, 2, 1); len(page) != 2 || page[0].Tool != "read_repo_file" {
		t.Fatalf("page: %+v", page)
	}
	b, err := l.Histogram(Filter{}, now.Add(-4*time.Hour), now, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 5 || !b[0].Start.Equal(now.Add(-4*time.Hour).Truncate(time.Hour)) {
		t.Fatalf("buckets: %+v", b)
	}
	var got Bucket
	for _, x := range b {
		got.Allowed += x.Allowed
		got.Changed += x.Changed
		got.Held += x.Held
		got.Denied += x.Denied
	}
	if got.Allowed != 1 || got.Changed != 1 || got.Held != 1 || got.Denied != 1 {
		t.Fatalf("histogram totals: %+v", got)
	}
}
