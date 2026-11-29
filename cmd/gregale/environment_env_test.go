// adr: 20261128195037
package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// fakeEnvironmentEnv serves one project environment's shared secrets and
// configuration document, with the server's expected_version check.
type fakeEnvironmentEnv struct {
	mu       sync.Mutex
	sealed   map[string]bool
	doc      map[string]json.RawMessage
	version  int64
	writes   []string
	conflict int // answer this many config writes with 409 after bumping the version
}

func (f *fakeEnvironmentEnv) serve(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		const base = "/v1/projects/shop/environments/staging"
		switch {
		case r.Method == http.MethodGet && r.URL.Path == base+"/secrets":
			out := api.ProjectEnvironmentSharedSecretsResponse{ProjectSlug: "shop", Environment: "staging", Limit: 100}
			for key := range f.sealed {
				out.Secrets = append(out.Secrets, api.ProjectEnvironmentSharedSecret{Key: key, Version: 1})
			}
			main.WriteJSONTest(w, out)
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, base+"/secrets/"):
			key := strings.TrimPrefix(r.URL.Path, base+"/secrets/")
			f.sealed[key] = true
			f.writes = append(f.writes, "seal "+key)
			main.WriteJSONTest(w, api.ProjectEnvironmentSharedSecretResponse{ProjectSlug: "shop", Environment: "staging", Secret: api.ProjectEnvironmentSharedSecret{Key: key, Version: 1}})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, base+"/secrets/"):
			key := strings.TrimPrefix(r.URL.Path, base+"/secrets/")
			delete(f.sealed, key)
			f.writes = append(f.writes, "unseal "+key)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == base+"/config":
			raw, _ := json.Marshal(f.doc)
			main.WriteJSONTest(w, api.ProjectEnvironmentConfigResponse{ProjectSlug: "shop", Environment: "staging", Version: f.version, Values: raw})
		case r.Method == http.MethodPut && r.URL.Path == base+"/config":
			body, _ := io.ReadAll(r.Body)
			var req api.UpdateProjectEnvironmentConfigRequest
			if err := json.Unmarshal(body, &req); err != nil || req.ExpectedVersion == nil {
				t.Errorf("config write without expected_version: %s", body)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if f.conflict > 0 {
				f.conflict--
				f.version++ // someone else wrote meanwhile
			}
			if *req.ExpectedVersion != f.version {
				api.WriteProblem(w, api.ErrProjectEnvironmentConfigChanged())
				return
			}
			doc := map[string]json.RawMessage{}
			_ = json.Unmarshal(req.Values, &doc)
			f.doc, f.version = doc, f.version+1
			f.writes = append(f.writes, "config v"+string(rune('0'+f.version)))
			main.WriteJSONTest(w, api.ProjectEnvironmentConfigResponse{ProjectSlug: "shop", Environment: "staging", Version: f.version})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
}

// `environment env` sets variables sealed unless --plain, keeps one kind
// per key, retries a plain write when the document changed underneath, and
// lists both kinds (ADR-20261128195037 §1.6).
func TestEnvironmentEnv(t *testing.T) {
	main.ResetJSONOut(t)
	f := &fakeEnvironmentEnv{sealed: map[string]bool{"OLD_TOKEN": true}, doc: map[string]json.RawMessage{"LOG_LEVEL": json.RawMessage(`"info"`), "region": json.RawMessage(`"us"`)}, version: 4}
	f.serve(t)
	run := func(args ...string) int { return main.Run(append([]string{"environment", "env"}, args...)) }

	// Sealing a key held plain removes the plain copy; document-only keys stay.
	if code := run("set", "shop", "staging", "LOG_LEVEL=debug"); code != 0 {
		t.Fatalf("set sealed exit %d", code)
	}
	if !f.sealed["LOG_LEVEL"] || f.doc["LOG_LEVEL"] != nil || string(f.doc["region"]) != `"us"` {
		t.Fatalf("after sealing: sealed=%v doc=%v", f.sealed, f.doc)
	}
	// A plain write retries after a concurrent change and removes the sealed copy.
	f.conflict = 1
	if code := run("set", "shop", "staging", "OLD_TOKEN=visible", "--plain"); code != 0 {
		t.Fatalf("set plain exit %d", code)
	}
	if f.sealed["OLD_TOKEN"] || string(f.doc["OLD_TOKEN"]) != `"visible"` {
		t.Fatalf("after plain: sealed=%v doc=%v", f.sealed, f.doc)
	}
	// Plain keys are upper case, and credentials are refused as plain.
	before := len(f.writes)
	if code := run("set", "shop", "staging", "region=eu", "--plain"); code == 0 {
		t.Fatal("lower-case plain key accepted")
	}
	if code := run("set", "shop", "staging", "AWS_KEY=AKIAIOSFODNN7EXAMPLE", "--plain"); code == 0 {
		t.Fatal("credential stored plain")
	}
	if len(f.writes) != before {
		t.Fatalf("refused sets wrote %v", f.writes[before:])
	}
	// unset --plain removes from the document; unset alone removes sealed.
	if code := run("unset", "shop", "staging", "OLD_TOKEN", "--plain"); code != 0 || f.doc["OLD_TOKEN"] != nil {
		t.Fatalf("unset plain exit %d doc=%v", code, f.doc)
	}
	if code := run("unset", "shop", "staging", "LOG_LEVEL"); code != 0 || f.sealed["LOG_LEVEL"] {
		t.Fatalf("unset sealed exit %d sealed=%v", code, f.sealed)
	}
}

func TestEnvironmentEnvListJSON(t *testing.T) {
	main.ResetJSONOut(t)
	f := &fakeEnvironmentEnv{sealed: map[string]bool{"API_TOKEN": true}, doc: map[string]json.RawMessage{"LOG_LEVEL": json.RawMessage(`"info"`), "region": json.RawMessage(`"us"`)}, version: 2}
	f.serve(t)
	stdout, restore := main.CaptureStdout(t)
	code := main.Run([]string{"--json", "environment", "env", "list", "shop", "staging"})
	restore()
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	out := stdout.String()
	var listing struct {
		Sealed []struct {
			Key string `json:"key"`
		} `json:"sealed"`
		PlainVariables []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"plain_variables"`
	}
	if err := json.Unmarshal([]byte(out), &listing); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	if len(listing.Sealed) != 1 || listing.Sealed[0].Key != "API_TOKEN" ||
		len(listing.PlainVariables) != 1 || listing.PlainVariables[0].Key != "LOG_LEVEL" || listing.PlainVariables[0].Value != "info" {
		t.Fatalf("listing = %+v", listing)
	}
}
