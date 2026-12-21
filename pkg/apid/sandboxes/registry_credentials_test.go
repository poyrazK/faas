package sandboxes_test

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const registryTestProject = "66666666-6666-4666-8666-666666666666"

// registryFixture is a credential fixture with Docker, registry credentials
// on, a project "shop" and a secretd stand-in holding ghcr.io and Docker Hub.
func registryFixture(t *testing.T) (*registryTestFixture, *[]string) {
	t.Helper()
	f := credentialFixture(t)
	f.h.Docker, f.h.DockerRegistryCredentials = true, true
	f.h.ResolveProject = func(_ context.Context, _ state.Account, slug string, key *state.APIKey) (string, *api.Problem) {
		if slug != "shop" || key != nil && key.ProjectLimited && !slices.Contains(key.ProjectIDs, registryTestProject) {
			return "", api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Project not found", slug)
		}
		return registryTestProject, nil
	}
	var seals []string
	f.h.SealRegistryCredential = func(_ context.Context, _ state.Account, projectID, registry, set, by string) ([]byte, string, *api.Problem) {
		if projectID != registryTestProject || set == "" || by == "" {
			t.Errorf("sealer got project %q set %q by %q", projectID, set, by)
		}
		switch registry {
		case "ghcr.io", "docker.io":
			seals = append(seals, registry)
			return []byte("sealed:" + registry), "user-" + registry, nil
		}
		return nil, "", api.ErrSandboxRegistryCredentialNotFound(registry)
	}
	return &registryTestFixture{f}, &seals
}

type registryTestFixture struct{ *fixture }

// create posts body with key (nil for a dashboard session).
func (f *registryTestFixture) create(t *testing.T, key *state.APIKey, body string) (int, []byte) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/v1/sandboxes", strings.NewReader(body))
	r = r.WithContext(middleware.WithPrincipal(r.Context(), pro(), key, nil))
	w := httptest.NewRecorder()
	f.h.Create(w, r, pro())
	return w.Code, w.Body.Bytes()
}

// adr: 20261207161113 §12 — a Docker session's registry credentials become
// brokered credentials without a variable: secretd seals each stored
// password into the session's credential set, the sealed blob names the
// registry and username for guest-init's Docker config, Docker Hub brokers
// its token and API hosts, and the CA covers them.
func TestCreateWithRegistryCredentials(t *testing.T) {
	f, seals := registryFixture(t)
	code, raw := f.create(t, nil, `{"preset":"codex","docker":true,"network":{"mode":"registries"},
	  "registry_credentials":{"project":"shop","registries":["ghcr.io","docker.io"]}}`)
	if code != http.StatusCreated {
		t.Fatalf("create = %d %s", code, raw)
	}
	var sb api.Sandbox
	if err := json.Unmarshal(raw, &sb); err != nil {
		t.Fatal(err)
	}
	if len(sb.Credentials) != 2 || sb.Credentials[0].Registry != "ghcr.io" || sb.Credentials[0].Source != "project:shop" ||
		sb.Credentials[0].Env != "" || !api.ValidSandboxCredentialPlaceholder(sb.Credentials[1].Placeholder) {
		t.Fatalf("views = %+v", sb.Credentials)
	}
	if !slices.Equal(*seals, []string{"ghcr.io", "docker.io"}) {
		t.Fatalf("seals = %v", *seals)
	}
	_, sealed := openTestBlob(t, f.store.admitted.CredentialsSealed)
	hub := sealed.Credentials[1]
	if hub.Env != "" || hub.DockerRegistry != "docker.io" || hub.DockerUsername != "user-docker.io" || string(hub.ValueSealed) != "sealed:docker.io" ||
		hub.Value != "" || !slices.Equal(hub.Hosts, []string{"auth.docker.io", "index.docker.io", "registry-1.docker.io"}) ||
		hub.Placeholder != sb.Credentials[1].Placeholder {
		t.Fatalf("sealed hub = %+v", hub)
	}
	block, _ := pem.Decode([]byte(sealed.CACertPEM))
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil || !slices.Equal(ca.PermittedDNSDomains, []string{"auth.docker.io", "ghcr.io", "index.docker.io", "registry-1.docker.io"}) {
		t.Fatalf("CA = %v %v", ca.PermittedDNSDomains, err)
	}
}

func TestCreateRegistryCredentialsRefusals(t *testing.T) {
	const ok = `"registry_credentials":{"project":"shop","registries":["ghcr.io"]}`
	reader := &state.APIKey{ID: "k1", Scopes: []string{"sandboxes:write", api.ScopeRegistryCredentialsRead}}
	for name, tc := range map[string]struct {
		body string
		key  *state.APIKey
		off  bool
		want int
	}{
		"switch off":            {off: true, body: `{"preset":"codex","docker":true,"network":{"mode":"web"},` + ok + `}`, want: http.StatusUnprocessableEntity},
		"no docker":             {body: `{"preset":"codex","network":{"mode":"web"},` + ok + `}`, want: http.StatusBadRequest},
		"no network":            {body: `{"preset":"codex","docker":true,"network":{"mode":"none"},` + ok + `}`, want: http.StatusBadRequest},
		"unknown project":       {body: `{"preset":"codex","docker":true,"network":{"mode":"web"},"registry_credentials":{"project":"nope","registries":["ghcr.io"]}}`, want: http.StatusNotFound},
		"no stored credential":  {body: `{"preset":"codex","docker":true,"network":{"mode":"web"},"registry_credentials":{"project":"shop","registries":["quay.io"]}}`, want: http.StatusBadRequest},
		"a registry with path":  {body: `{"preset":"codex","docker":true,"network":{"mode":"web"},"registry_credentials":{"project":"shop","registries":["ghcr.io/x"]}}`, want: http.StatusBadRequest},
		"hub twice":             {body: `{"preset":"codex","docker":true,"network":{"mode":"web"},"registry_credentials":{"project":"shop","registries":["docker.io","registry-1.docker.io"]}}`, want: http.StatusBadRequest},
		"off registries mode":   {body: `{"preset":"codex","docker":true,"network":{"mode":"registries"},"registry_credentials":{"project":"shop","registries":["registry.example.com"]}}`, want: http.StatusBadRequest},
		"no registries":         {body: `{"preset":"codex","docker":true,"network":{"mode":"web"},"registry_credentials":{"project":"shop","registries":[]}}`, want: http.StatusBadRequest},
		"sandboxes-only key":    {key: &state.APIKey{ID: "k2", Scopes: []string{"sandboxes:write"}}, body: `{"preset":"codex","docker":true,"network":{"mode":"web"},` + ok + `}`, want: http.StatusForbidden},
		"app key":               {key: &state.APIKey{ID: "k3", AppID: "app-1", Scopes: []string{api.ScopeAdmin}}, body: `{"preset":"codex","docker":true,"network":{"mode":"web"},` + ok + `}`, want: http.StatusForbidden},
		"key for other project": {key: &state.APIKey{ID: "k4", ProjectLimited: true, ProjectIDs: []string{"other"}, Scopes: []string{api.ScopeAdmin}}, body: `{"preset":"codex","docker":true,"network":{"mode":"web"},` + ok + `}`, want: http.StatusNotFound},
	} {
		f, seals := registryFixture(t)
		f.h.DockerRegistryCredentials = !tc.off
		code, raw := f.create(t, tc.key, tc.body)
		if code != tc.want {
			t.Errorf("%s: create = %d, want %d (%s)", name, code, tc.want, raw)
		}
		if len(f.store.sessions) != 0 || len(*seals) != 0 {
			t.Errorf("%s: admitted %d sessions, sealed %v", name, len(f.store.sessions), *seals)
		}
	}
	f, _ := registryFixture(t)
	if code, raw := f.create(t, reader, `{"preset":"codex","docker":true,"network":{"mode":"web"},`+ok+`}`); code != http.StatusCreated {
		t.Fatalf("registry-credentials reader = %d %s", code, raw)
	}
}

// adr: 20261207161113 §12 — a Docker job brokers its project's registry
// credentials like a session; without docker the job is refused.
func TestSandboxJobRegistryCredentials(t *testing.T) {
	const snapshotID = "5d0f6b8e-3f43-4c43-9f5e-0b8f0c1d2e3f"
	f, seals := registryFixture(t)
	f.h.JobClient = api.NewClient("http://127.0.0.1:1", "")
	unpacked := int64(1024)
	f.store.snapshots = []agentstore.SandboxSnapshot{{
		ID: snapshotID, AccountID: account, SandboxID: uuid.Nil.String(), State: agentstore.SandboxSnapshotReady,
		StorageKey: agentstore.SandboxSnapshotKey(account, snapshotID), Bytes: 512, SHA256: strings.Repeat("b", 64),
		UnpackedBytes: &unpacked, ExpiresAt: f.now.Add(time.Hour),
	}}
	f.h.Jobs = &sandboxJobFixtureStore{sessions: f.store}
	post := func(key, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/v1/sandbox-jobs", strings.NewReader(body))
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		f.h.CreateJob(w, r, pro())
		return w
	}
	const creds = `"registry_credentials":{"project":"shop","registries":["ghcr.io"]}`
	w := post("reg-job", `{"snapshot_id":"`+snapshotID+`","command":["docker","pull","ghcr.io/octo/private"],"docker":true,`+creds+`}`)
	if w.Code != http.StatusAccepted {
		t.Fatalf("create = %d %s", w.Code, w.Body)
	}
	if !slices.Equal(*seals, []string{"ghcr.io"}) || len(f.store.admitted.CredentialsSealed) == 0 {
		t.Fatalf("seals = %v, admitted set %q", *seals, f.store.admitted.CredentialsSet)
	}
	_, sealed := openTestBlob(t, f.store.admitted.CredentialsSealed)
	if len(sealed.Credentials) != 1 || sealed.Credentials[0].DockerRegistry != "ghcr.io" || sealed.Credentials[0].Env != "" {
		t.Fatalf("sealed = %+v", sealed.Credentials)
	}
	if w := post("reg-job-no-docker", `{"snapshot_id":"`+snapshotID+`","command":["true"],`+creds+`}`); w.Code != http.StatusBadRequest {
		t.Fatalf("without docker = %d %s", w.Code, w.Body)
	}
}

// adr: 20261207161113 §12 — a session's registry logins are set when it is
// created: a network update that replaces or clears its credentials would
// drop them from the sealed blob while the guest's Docker config keeps the
// placeholder, so it is refused.
func TestUpdateNetworkKeepsRegistryCredentials(t *testing.T) {
	f, _ := registryFixture(t)
	f.h.EgressPolicy, f.h.NetworkUpdate = true, true
	code, raw := f.create(t, nil, `{"preset":"codex","docker":true,"network":{"mode":"web"},
	  "registry_credentials":{"project":"shop","registries":["ghcr.io"]}}`)
	var sb api.Sandbox
	if code != http.StatusCreated || json.Unmarshal(raw, &sb) != nil {
		t.Fatalf("create = %d %s", code, raw)
	}
	f.setState(t, sb.ID, agentstore.SandboxQueued, false)
	for name, body := range map[string]string{
		"clear":   `{"credentials":[]}`,
		"replace": `{"credentials":[{"env":"T","hosts":["api.openai.com"],"value":"value-0002"}]}`,
	} {
		var p api.Problem
		if code := patchNetwork(t, f.fixture, sb.ID, body, &p); code != http.StatusBadRequest || !strings.Contains(p.Detail, "registry credentials") {
			t.Errorf("%s = %d %+v", name, code, p)
		}
	}
	if f.store.netState(sb.ID).Revision != 0 {
		t.Fatal("a refused change was recorded")
	}
}

// adr: 20261207161113 §12 — a debug session for a job that used registry
// credentials seals them again for itself, checked against whoever opens it.
func TestSandboxJobDebugCarriesRegistryCredentials(t *testing.T) {
	const snapshotID = "5d0f6b8e-3f43-4c43-9f5e-0b8f0c1d2e3f"
	debug := func(key *state.APIKey) (*registryTestFixture, *[]string, *httptest.ResponseRecorder) {
		f, seals := registryFixture(t)
		unpacked := int64(1024)
		digest := strings.Repeat("b", 64)
		f.store.snapshots = []agentstore.SandboxSnapshot{{
			ID: snapshotID, AccountID: account, SandboxID: uuid.Nil.String(), State: agentstore.SandboxSnapshotReady,
			StorageKey: agentstore.SandboxSnapshotKey(account, snapshotID), Bytes: 512, SHA256: digest,
			UnpackedBytes: &unpacked, ExpiresAt: f.now.Add(time.Hour),
		}}
		input := agentstore.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{
			SnapshotID: snapshotID, Command: []string{"docker", "pull", "ghcr.io/octo/private"}, Docker: true,
			RegistryCredentials: &api.SandboxRegistryCredentials{Project: "shop", Registries: []string{"ghcr.io"}},
		}, SourceSnapshot: &api.SandboxSnapshot{ID: snapshotID, SHA256: digest}}
		f.h.Jobs = &sandboxJobFixtureStore{sessions: f.store, job: agentstore.SandboxJob{
			ID: jobID, AccountID: account, SandboxID: uuid.Nil.String(), State: api.SandboxJobFailed, Request: input,
		}}
		r := httptest.NewRequest(http.MethodPost, "/v1/sandbox-jobs/"+jobID+"/debug", nil)
		r.SetPathValue("id", jobID)
		r.Header.Set("Idempotency-Key", "debug-registry")
		if key != nil {
			r = r.WithContext(middleware.WithPrincipal(r.Context(), pro(), key, nil))
		}
		w := httptest.NewRecorder()
		f.h.DebugJob(w, r, pro())
		return f, seals, w
	}
	f, seals, w := debug(nil)
	if w.Code != http.StatusCreated || !slices.Equal(*seals, []string{"ghcr.io"}) || len(f.store.admitted.CredentialsSealed) == 0 {
		t.Fatalf("debug = %d %s, seals %v", w.Code, w.Body, *seals)
	}
	_, sealed := openTestBlob(t, f.store.admitted.CredentialsSealed)
	if len(sealed.Credentials) != 1 || sealed.Credentials[0].DockerRegistry != "ghcr.io" {
		t.Fatalf("sealed = %+v", sealed.Credentials)
	}
	f, seals, w = debug(&state.APIKey{ID: "k2", Scopes: []string{"sandboxes:write"}})
	if w.Code != http.StatusForbidden || len(*seals) != 0 || len(f.store.sessions) != 0 {
		t.Fatalf("sandboxes-only key = %d %s, seals %v", w.Code, w.Body, *seals)
	}
}
