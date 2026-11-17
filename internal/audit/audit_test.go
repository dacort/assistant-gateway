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
	all, _ := l.Recent("", 10)
	if len(all) != 3 || all[0].ID < all[2].ID {
		t.Fatalf("recent: %+v", all)
	}
	onlyA, _ := l.Recent("a", 10)
	if len(onlyA) != 2 {
		t.Fatalf("filter: %d", len(onlyA))
	}
	if _, err := l.db.Exec(`UPDATE calls SET tool='x'`); err == nil {
		t.Fatal("update should be rejected")
	}
	if _, err := l.db.Exec(`DELETE FROM calls`); err == nil {
		t.Fatal("delete should be rejected")
	}
	cs, _ := l.Clients()
	if len(cs) != 2 {
		t.Fatalf("clients: %+v", cs)
	}
}
