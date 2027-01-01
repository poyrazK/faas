// adr: 20261223190000 — reports about docs pages.
package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

func TestDocsFeedbackSubmitAndOperatorList(t *testing.T) {
	e := apidserver.NewIssueCreditEnv(t, api.ScopesAdminOnly, "ops@example.com", "ops@example.com")
	do := func(method, path, body string, into any) int {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		e.AddAdminSession(t, req)
		rec := httptest.NewRecorder()
		(*e.H()).ServeHTTP(rec, req)
		if into != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
				t.Fatalf("%s %s: %v (%s)", method, path, err, rec.Body)
			}
		}
		return rec.Code
	}

	var receipt api.DocsFeedbackReceipt
	if code := do(http.MethodPost, "/v1/docs/feedback", `{"page":"cron","section":"limits","feedback":" The Free limit is wrong. "}`, &receipt); code != http.StatusCreated || receipt.ID == "" || receipt.Page != "cron" {
		t.Fatalf("submit = %d %+v", code, receipt)
	}
	for _, bad := range []string{
		`{"page":"../etc","feedback":"x"}`, `{"page":"cron","feedback":"  "}`, `{"page":"cron"}`,
		`{"page":"cron","feedback":"` + strings.Repeat("x", api.DocsFeedbackMessageMaxChars+1) + `"}`,
	} {
		var problem api.Problem
		if code := do(http.MethodPost, "/v1/docs/feedback", bad, &problem); code < 400 || code >= 500 || problem.Code != api.CodeValidation {
			t.Errorf("submit %.60s = %d %s, want a validation problem", bad, code, problem.Code)
		}
	}

	var list api.DocsFeedbackList
	if code := do(http.MethodGet, "/v1/admin/docs-feedback?page=cron&since=1h", "", &list); code != http.StatusOK || len(list.Items) != 1 ||
		list.Items[0].Feedback != "The Free limit is wrong." || list.Items[0].Section != "limits" || list.Truncated {
		t.Fatalf("list = %d %+v", code, list)
	}
	for _, bad := range []string{"since=forever", "since=9000h", "limit=0", "limit=501", "page=A%20B"} {
		if code := do(http.MethodGet, "/v1/admin/docs-feedback?"+bad, "", nil); code < 400 || code >= 500 {
			t.Errorf("list?%s = %d, want 4xx", bad, code)
		}
	}

	for range api.DocsFeedbackPerDay - 1 {
		if code := do(http.MethodPost, "/v1/docs/feedback", `{"page":"cron","feedback":"again"}`, nil); code != http.StatusCreated {
			t.Fatalf("submit below the limit = %d", code)
		}
	}
	var problem api.Problem
	if code := do(http.MethodPost, "/v1/docs/feedback", `{"page":"cron","feedback":"one too many"}`, &problem); code != http.StatusTooManyRequests ||
		problem.Code != api.CodeDocsFeedbackLimit || problem.Limit == nil || *problem.Limit != api.DocsFeedbackPerDay {
		t.Fatalf("submit past the limit = %d %+v", code, problem)
	}
	if code := do(http.MethodGet, "/v1/admin/docs-feedback?limit=5", "", &list); code != http.StatusOK || len(list.Items) != 5 || !list.Truncated {
		t.Fatalf("limited list = %d, %d items, truncated %v", code, len(list.Items), list.Truncated)
	}
}
