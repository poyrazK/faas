package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobDefinitionRollbackClient(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]int
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/v1/sandbox-job-definitions/ci/rollback" ||
			json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 2 || body["revision"] != 3 || body["expected_current_revision"] != 5 ||
			r.Header.Get("Idempotency-Key") != "" {
			t.Errorf("unexpected request %s %s %+v", r.Method, r.URL, body)
		}
		_, _ = w.Write([]byte(`{"name":"ci","revision":6,"restored_from_revision":3,"spec":{"command":["build"]}}`))
	}))
	defer server.Close()
	client := api.NewClient(server.URL, "test")
	for _, tc := range []struct {
		name         string
		target, head int
	}{
		{"../ci", 3, 5}, {"ci", -1, 5}, {"ci", 0, 5}, {"ci", 3, 0}, {"ci", 5, 5}, {"ci", 6, 5}, {"ci", 3, 257},
	} {
		if _, err := client.RollbackSandboxJobDefinition(t.Context(), tc.name, api.SandboxJobDefinitionRollback{Revision: tc.target, ExpectedCurrentRevision: tc.head}); err == nil {
			t.Fatalf("invalid request %+v accepted", tc)
		}
	}
	out, err := client.RollbackSandboxJobDefinition(t.Context(), "ci", api.SandboxJobDefinitionRollback{Revision: 3, ExpectedCurrentRevision: 5})
	if err != nil || out.Revision != 6 || out.RestoredFromRevision != 3 || len(out.Spec.Command) != 1 || out.Spec.Command[0] != "build" {
		t.Fatalf("rollback %+v %v", out, err)
	}
}
