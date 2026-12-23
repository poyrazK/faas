package api_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobRevisionClient(t *testing.T) {
	const path = "/v1/sandbox-job-definitions/ci/compare"
	for _, tc := range []struct {
		revision, baseline int
		query              string
	}{
		{0, 0, ""}, {2, 0, "?revision=2"}, {0, 1, "?baseline=1"}, {5, 4, "?baseline=4&revision=5"},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.RequestURI() != path+tc.query || r.Header.Get("Idempotency-Key") != "" {
				t.Errorf("unexpected comparison request %s %s", r.Method, r.URL)
			}
			_, _ = w.Write([]byte(`{"delta":{"retry_rate":0,"success_rate":-0.1},"current":{"median_command_ms":1.5}}`))
		}))
		got, err := api.NewClient(server.URL, "test").CompareSandboxJobRevisions(t.Context(), "ci", tc.revision, tc.baseline)
		server.Close()
		if err != nil || got.Delta.RetryRate == nil || *got.Delta.RetryRate != 0 || got.Delta.SuccessRate == nil || *got.Delta.SuccessRate != -0.1 ||
			got.Delta.MedianCommandMS != nil || got.Current.MedianCommandMS == nil || *got.Current.MedianCommandMS != 1.5 {
			t.Fatalf("decode %+v %v", got, err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("invalid comparison made an HTTP request") }))
	defer server.Close()
	for _, tc := range []struct {
		name               string
		revision, baseline int
	}{
		{"../ci", 2, 1}, {"ci", -1, 2}, {"ci", 2, -1}, {"ci", 2, 2}, {"ci", 0, 257}, {"ci", 257, 1},
	} {
		if _, err := api.NewClient(server.URL, "test").CompareSandboxJobRevisions(t.Context(), tc.name, tc.revision, tc.baseline); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
}
