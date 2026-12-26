package main_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// adr: 747 — `alert slo` takes an SLO's name wherever it takes its id, as
// `alert check` does.
func TestSLOCommandsAcceptANameOrID(t *testing.T) {
	const id = "0b8d3c8e-8e0e-4c57-9a51-4d1f0a3b2c1d"
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		slo := `{"id":"` + id + `","name":"checkout","sli":"availability","objective_pct":99.9,"window_days":30}`
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/v1/apps/shop/slos":
			_, _ = w.Write([]byte("[" + slo + "]"))
		default:
			_, _ = w.Write([]byte(slo))
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Chdir(t.TempDir())
	for _, tt := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"alert", "slo", "status", "shop", "checkout"}, 0, "GET /v1/apps/shop/slos/" + id},
		{[]string{"alert", "slo", "status", "shop", id}, 0, "GET /v1/apps/shop/slos/" + id},
		{[]string{"alert", "slo", "delete", "shop", "checkout"}, 0, "DELETE /v1/apps/shop/slos/" + id},
		{[]string{"alert", "slo", "status", "shop", "missing"}, 1, "GET /v1/apps/shop/slos"},
	} {
		requests = nil
		code, stdout, stderr := runCLI(t, tt.args...)
		if code != tt.code || !slices.Contains(requests, tt.want) {
			t.Errorf("%v = %d, requests %v, want %d and %s\n%s%s", tt.args, code, requests, tt.code, tt.want, stdout, stderr)
		}
	}
}
