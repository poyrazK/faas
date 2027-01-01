package main_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// adr: 20270101120000
func TestReleaseAPIChanges(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	body := `{"deployment_id":"` + id + `","status":"breaking","document":"openapi.yaml","total":3,"unclassified":1,"callers_status":"known","callers_since":"2026-12-18T00:00:00Z",
"changes":[{"kind":"operation_removed","method":"GET","path":"/a","summary":"GET /a removed","callers":{"requests":9,"anonymous_requests":2,"customers":[{"name":"Acme","requests":7,"last_called_at":"2026-12-31T10:00:00Z"}]}},
{"kind":"operation_removed","method":"GET","path":"/b","summary":"GET /b removed","callers":{"requests":0,"anonymous_requests":0,"customers":[]}}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/deployments/"+id+"/api-changes" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "t")
	code, stdout, stderr := runCLI(t, "release", "api-changes", id)
	for _, want := range []string{"3 in openapi.yaml break clients", "GET /a removed\n    9 call(s) since Dec 18, 2 without a customer key\n    Acme: 7, last Dec 31 10:00 UTC",
		"GET /b removed\n    no calls seen since Dec 18", "and 1 more", "1 other difference(s) could not be judged"} {
		if code != 0 || !strings.Contains(stdout, want) {
			t.Fatalf("exit %d, stdout lacks %q:\n%s%s", code, want, stdout, stderr)
		}
	}
	if code, _, _ = runCLI(t, "release", "api-changes", id, "--check"); code != 1 {
		t.Fatalf("--check with a breaking change = %d", code)
	}
	body = `{"deployment_id":"` + id + `","status":"clear","document":"openapi.yaml","changes":[]}`
	if code, stdout, _ = runCLI(t, "release", "api-changes", id, "--check"); code != 0 || !strings.Contains(stdout, "nothing in openapi.yaml breaks clients") {
		t.Fatalf("--check without one = %d %s", code, stdout)
	}
}
