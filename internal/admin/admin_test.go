package admin

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"

	"strings"
	"testing"

	"github.com/dacort/assistant-gateway/internal/audit"
	"github.com/dacort/assistant-gateway/internal/login"

	"github.com/dacort/assistant-gateway/internal/approval"
)

func TestApprovalPageRenders(t *testing.T) {
	for _, st := range []approval.Status{approval.Pending, approval.Approved} {
		store := approval.NewStore()
		req, _, _ := store.Open(approval.Request{UserID: "alice", ClientID: "c1", ClientName: "Claude", Tool: "read_thread",
			Item: "me@x:t1", Rule: "sign_in_code", Summary: map[string]string{"subject": "Your <b>code</b>"}})
		if st != approval.Pending {
			_, _ = store.Decide(req.ID, true)
		}
		a := &Admin{Approvals: store}
		r := httptest.NewRequest(http.MethodGet, "/account/approvals/"+req.ID, nil)
		r.SetPathValue("id", req.ID)
		r = r.WithContext(login.WithUser(r.Context(), &login.User{ID: "alice", Role: login.RoleMember}))
		w := httptest.NewRecorder()
		a.approvalPage(w, r)
		body := w.Body.String()
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", st, w.Code, body)
		}
		if strings.Contains(body, "<b>code</b>") {
			t.Fatal("summary must be escaped")
		}
		if hasForm := strings.Contains(body, `value="approve"`); hasForm != (st == approval.Pending) {
			t.Fatalf("%s: approve form shown = %v", st, hasForm)
		}
	}
}

func TestApprovalsBelongToTheirUser(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "audit.db")
	log, err := audit.Open(logPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })
	store := approval.NewStore()
	a := &Admin{Audit: log, Approvals: store}
	alicesReq, _, _ := store.Open(approval.Request{UserID: "alice", ClientID: "c1", Item: "me@x:t1", Rule: "sign_in_code"})
	preSetup, _, _ := store.Open(approval.Request{UserID: "", ClientID: "c2", Item: "me@x:t2", Rule: "sign_in_code"})

	alice := &login.User{ID: "alice", Role: login.RoleMember}
	bob := &login.User{ID: "bob", Role: login.RoleMember}
	owner := &login.User{ID: "owner", Role: login.RoleOwner}
	do := func(u *login.User, method, id string) int {
		r := httptest.NewRequest(method, "/account/approvals/"+id, strings.NewReader("decision=approve"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.SetPathValue("id", id)
		r = r.WithContext(login.WithUser(r.Context(), u))
		w := httptest.NewRecorder()
		if method == http.MethodGet {
			a.approvalPage(w, r)
		} else {
			a.approvalDecide(w, r)
		}
		return w.Code
	}

	for _, u := range []*login.User{bob, owner} {
		if code := do(u, http.MethodGet, alicesReq.ID); code != http.StatusNotFound {
			t.Fatalf("%s viewing alice's request: %d", u.ID, code)
		}
		if code := do(u, http.MethodPost, alicesReq.ID); code != http.StatusNotFound {
			t.Fatalf("%s deciding alice's request: %d", u.ID, code)
		}
	}
	if got, _ := store.Get(alicesReq.ID); got.Status != approval.Pending {
		t.Fatal("a refused decision must not change the request")
	}
	if code := do(alice, http.MethodPost, alicesReq.ID); code != http.StatusSeeOther {
		t.Fatalf("alice deciding her own: %d", code)
	}
	if code := do(alice, http.MethodGet, preSetup.ID); code != http.StatusNotFound {
		t.Fatal("a member must not see pre-setup requests")
	}
	if code := do(owner, http.MethodPost, preSetup.ID); code != http.StatusSeeOther {
		t.Fatalf("owner deciding a pre-setup request: %d", code)
	}
	if p, err := a.pending(bob); err != nil || len(p) != 0 {
		t.Fatalf("bob's list shows %v", p)
	}
}
