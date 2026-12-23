package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestReportDocsProblem(t *testing.T) {
	var got []api.DocsFeedbackRequest
	limited := false
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/docs/feedback" {
			http.NotFound(w, r)
			return
		}
		if limited {
			api.WriteProblem(w, api.ErrDocsFeedbackLimit(api.DocsFeedbackPerDay, api.DocsFeedbackPerDay))
			return
		}
		var req api.DocsFeedbackRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		got = append(got, req)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(api.DocsFeedbackReceipt{ID: "report-1", Page: req.Page, Section: req.Section})
	}))
	defer backend.Close()
	cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, AllowWrites: true}, "2026-07-28")

	out := callTool(t, ctx, cs, reportDocsProblemTool, docsReportArgs{
		Page: "https://gregale.dev/docs/crons#limits", Feedback: "The example fails with key " + testToken + ".",
	}, false)
	if !decodeField[bool](t, out, "reported") || decodeField[string](t, out, "id") != "report-1" {
		t.Fatalf("result = %v", out)
	}
	if len(got) != 1 || got[0].Page != "crons" || got[0].Section != "limits" {
		t.Fatalf("request = %+v; want the slug and the URL's anchor", got)
	}
	if strings.Contains(got[0].Feedback, testToken) || !strings.Contains(got[0].Feedback, "[REDACTED]") {
		t.Fatalf("feedback = %q; want the credential redacted", got[0].Feedback)
	}

	for _, bad := range []docsReportArgs{
		{Page: "https://example.com/docs/crons", Feedback: "x"},
		{Page: "crons", Feedback: "  "},
		{Page: "crons", Feedback: strings.Repeat("x", api.DocsFeedbackMessageMaxChars+1)},
	} {
		if code := decodeField[string](t, callTool(t, ctx, cs, reportDocsProblemTool, bad, true), "code"); code != "invalid_argument" {
			t.Errorf("%.40v: code = %q", bad, code)
		}
	}
	if len(got) != 1 {
		t.Fatalf("invalid reports reached the API: %+v", got)
	}
	limited = true
	if code := decodeField[string](t, callTool(t, ctx, cs, reportDocsProblemTool, docsReportArgs{Page: "crons", Feedback: "x"}, true), "code"); code != api.CodeDocsFeedbackLimit {
		t.Fatalf("limit code = %q", code)
	}
}

// The tool sends data, so a read-only connection does not list it, and it
// destroys nothing, so clients need not warn before it.
func TestReportDocsProblemAnnotations(t *testing.T) {
	backend := httptest.NewServer(http.NotFoundHandler())
	defer backend.Close()
	for _, writes := range []bool{false, true} {
		cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, AllowWrites: writes}, "2026-07-28")
		catalog, err := cs.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(catalog.Tools, func(tool *mcp.Tool) bool { return tool.Name == reportDocsProblemTool })
		if (i >= 0) != writes {
			t.Fatalf("writes=%v: listed=%v", writes, i >= 0)
		}
		if i >= 0 {
			if a := catalog.Tools[i].Annotations; a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint {
				t.Fatalf("annotations = %+v; want an additive write", a)
			}
		}
	}
}
