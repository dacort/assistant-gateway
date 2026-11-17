package admin

import (
	"strings"
	"testing"
	"time"

	"github.com/dacort/assistant-gateway/internal/approval"
)

func TestApprovalPageRenders(t *testing.T) {
	for _, st := range []approval.Status{approval.Pending, approval.Approved} {
		var b strings.Builder
		err := tmpl.ExecuteTemplate(&b, "approval", map[string]any{"Title": "t", "Grant": "10m0s", "Req": approval.Request{
			ID: "abc", ClientName: "Claude", Tool: "read_thread", Rule: "sign_in_code", Status: st,
			Summary: map[string]string{"subject": "Your <b>code</b>"}, Expires: time.Now(),
		}})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(b.String(), "<b>code</b>") {
			t.Fatal("summary must be escaped")
		}
		if hasForm := strings.Contains(b.String(), `value="approve"`); hasForm != (st == approval.Pending) {
			t.Fatalf("%s: approve form shown = %v", st, hasForm)
		}
	}
}
