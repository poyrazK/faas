package dashboard

import (
	"html"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAgentApprovalPreservesExactReason(t *testing.T) {
	reason := "Run a job. Input references [{\"input_id\":\"report\",\"input_ref\":\"weekly  <report>\"}]"
	out := httptest.NewRecorder()
	if err := Render(out, slog.Default(), "nonce", Page{
		Title: "Review request", Body: "agent_approval", Data: map[string]any{"ID": "approval", "Reason": reason},
	}); err != nil {
		t.Fatal(err)
	}
	want := `<pre class="approval-reason">` + html.EscapeString(reason) + "</pre>"
	if !strings.Contains(out.Body.String(), want) {
		t.Fatalf("expected the exact escaped reason in a preformatted element")
	}
}
