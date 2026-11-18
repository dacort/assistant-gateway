package audit

import (
	"path/filepath"
	"testing"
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
