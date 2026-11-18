package google

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSaveUsesUserinfoName(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"email": "me@gmail.com", "name": "Me Myself"})
	}))
	t.Cleanup(srv.Close)
	old := userinfoURL
	userinfoURL = srv.URL
	t.Cleanup(func() { userinfoURL = old })

	g := newAccounts(t)
	c, err := g.save(context.Background(), "u", tok("a"))
	if err != nil || c.Account != "me@gmail.com" || c.Name != "Me Myself" {
		t.Fatalf("save = %+v, %v", c, err)
	}
	if a, _ := g.Account(context.Background(), "u", ""); a.Name != "Me Myself" {
		t.Fatalf("account name = %q", a.Name)
	}
}

func TestDisconnectRevokes(t *testing.T) {
	fakeGmail(t, map[string]string{"a": "me@gmail.com"})
	var revoked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		revoked = append(revoked, r.FormValue("token"))
	}))
	t.Cleanup(srv.Close)
	old := revokeURL
	revokeURL = srv.URL
	t.Cleanup(func() { revokeURL = old })

	g := newAccounts(t)
	c, err := g.save(context.Background(), "u", tok("a"))
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Disconnect("u", c.ID); err != nil {
		t.Fatal(err)
	}
	if len(revoked) != 1 || revoked[0] != "r-a" {
		t.Fatalf("revoked %v", revoked)
	}
	if list, _ := g.List(context.Background(), "u"); len(list) != 0 {
		t.Fatalf("still connected: %v", list)
	}
}
