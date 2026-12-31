package gateway

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 831 — amendment 30: a check gets only the field exclusions that cover
// the path the client sent.
func TestWAFSampleFieldExclusions(t *testing.T) {
	rule := &EdgeRuleWAFResolved{ID: "rule-1", ExcludeFields: []api.EdgeWAFFieldExclusion{
		{RuleID: 932230, Field: "ARGS:json.body", Path: "/api/posts"},
		{RuleID: 942100, Field: "ARGS:q"},
	}}
	for uri, want := range map[string]int{
		"/api/posts?x=1":       2,
		"/api/admin":           1,
		"/x/../api/posts":      1,
		"/api%2fposts":         1,
		"/api/posts/../delete": 1,
	} {
		r := httptest.NewRequest(http.MethodPost, "http://app.example.test/", nil)
		r.RequestURI = uri
		if got := newWAFSample(r, App{ID: "app-1"}, rule).ExcludeFields; len(got) != want {
			t.Errorf("%s: %d exclusions %+v, want %d", uri, len(got), got, want)
		}
	}
}
