package agents_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

type fakeDevStore struct {
	fakeStore
	ready    bool
	reserve  []error // answers of ReserveDevSource, in turn
	stored   string
	sweeps   []string
	admitted int
	// untrusted is where the replayed run's input came from.
	untrusted bool
}

func (f *fakeDevStore) RunInputUntrusted(context.Context, string, string) (bool, error) {
	return f.untrusted, nil
}

func (f *fakeDevStore) AdmitDevRun(_ context.Context, a agentstore.Admission, target agentstore.DeployTarget, d agentstore.DeployedAgent) (agentstore.Run, error) {
	f.admission, f.target, f.declared = a, target, []agentstore.DeployedAgent{d}
	f.admitted++
	return agentstore.Run{ID: "run-1", AgentName: d.Name, Trigger: a.Trigger, State: agentstore.StateQueued}, f.err
}

func (f *fakeDevStore) ReserveDevSource(context.Context, string, agentstore.RunSource, int64) (bool, error) {
	if len(f.reserve) == 0 {
		return f.ready, nil
	}
	err := f.reserve[0]
	f.reserve = f.reserve[1:]
	return f.ready, err
}

func (f *fakeDevStore) CompleteDevSource(_ context.Context, _, digest string) error {
	f.stored = digest
	return nil
}

func (f *fakeDevStore) SweepDevSources(_ context.Context, accountID string, _ time.Time, _ int, _ agentstore.DevSourceRemover) (int, error) {
	f.sweeps = append(f.sweeps, accountID)
	return 0, nil
}

func postDevRun(t *testing.T, f *fakeDevStore, agent string, body api.CreateAgentDevRunRequest) *httptest.ResponseRecorder {
	t.Helper()
	h := newHandler(&f.fakeStore)
	h.Store = f
	h.AppBySlug = func(_ context.Context, slug string) (state.App, error) {
		return map[string]state.App{"shop": {ID: "app-1", AccountID: "acct"}, "theirs": {ID: "app-2", AccountID: "other"}, "released": {ID: "app-3", AccountID: "acct"}}[slug], nil
	}
	h.InProductionRelease = func(_ context.Context, app state.App) (bool, error) { return app.ID == "app-3", nil }
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/v1/agents/"+agent+"/dev-runs", bytes.NewReader(raw))
	r.SetPathValue("agent", agent)
	w := httptest.NewRecorder()
	h.CreateDevRun(w, r, state.Account{ID: "acct", Plan: api.PlanPro})
	return w
}

// adr: 20261223120000 §7 — a dev run is the declared agent without its
// triggers, and without its deliveries unless they are asked for.
func TestCreateDevRun(t *testing.T) {
	manifest := agentsYAML + "    triggers: [{ schedule: \"0 6 * * 1\" }]\n"
	digest := strings.Repeat("a", 64)
	f := &fakeDevStore{}
	w := postDevRun(t, f, "triage", api.CreateAgentDevRunRequest{Manifest: manifest, Prompt: "Draft", SourceSHA256: digest, Inputs: json.RawMessage(`{"n":1}`)})
	if w.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	got := f.declared[0]
	if got.Spec.PromptTemplate != "Draft" || got.Spec.TimeoutSec != 300 || got.Spec.Integrations["openai"] != "main" || got.Spec.Triggers != nil || got.Spec.Deliveries != nil {
		t.Fatalf("declared %+v", got)
	}
	if a := f.admission; a.Trigger != api.AgentRunTriggerDev || a.Source == nil || a.Source.SHA256 != digest || string(a.Inputs) != `{"n":1}` || a.Limits.RunsPerDay == 0 {
		t.Fatalf("admission %+v", a)
	}
	w = postDevRun(t, f, "triage", api.CreateAgentDevRunRequest{Manifest: manifest, Prompt: "Draft", App: "shop", Deliver: true})
	if w.Code != http.StatusAccepted || len(f.declared[0].Spec.Deliveries) != 2 || f.target.AppID != "app-1" || f.target.Scope != api.DefaultEnvScope {
		t.Fatalf("status %d, deliveries %+v, target %+v", w.Code, f.declared[0].Spec.Deliveries, f.target)
	}
	// adr: 20261223170000 — a released app's buckets are in production.
	w = postDevRun(t, f, "triage", api.CreateAgentDevRunRequest{Manifest: manifest, Prompt: "Draft", App: "released", Deliver: true})
	if w.Code != http.StatusAccepted || f.target.AppID != "app-3" || f.target.Scope != "production" {
		t.Fatalf("released app: status %d, target %+v", w.Code, f.target)
	}
}

func TestCreateDevRunRefusals(t *testing.T) {
	good := api.CreateAgentDevRunRequest{Manifest: agentsYAML, Prompt: "Draft"}
	for name, tc := range map[string]struct {
		agent  string
		change func(*api.CreateAgentDevRunRequest)
		err    error
		status int
		code   string
	}{
		"not declared":   {agent: "other", status: http.StatusNotFound, code: api.CodeAgentNotFound},
		"not a manifest": {change: func(r *api.CreateAgentDevRunRequest) { r.Manifest = "agents: 3" }, status: http.StatusUnprocessableEntity},
		"empty prompt":   {change: func(r *api.CreateAgentDevRunRequest) { r.Prompt = "" }, status: http.StatusUnprocessableEntity},
		"files and checkout": {change: func(r *api.CreateAgentDevRunRequest) {
			r.SourceSHA256, r.Checkout = strings.Repeat("a", 64), &api.AgentCheckout{Repository: "a/b", Commit: strings.Repeat("1", 40)}
		}, status: http.StatusUnprocessableEntity},
		"bad digest":      {change: func(r *api.CreateAgentDevRunRequest) { r.SourceSHA256 = strings.Repeat("A", 64) }, status: http.StatusUnprocessableEntity},
		"another account": {change: func(r *api.CreateAgentDevRunRequest) { r.App = "theirs" }, status: http.StatusNotFound},
		"files missing":   {err: agentstore.ErrDevSourceMissing, status: http.StatusUnprocessableEntity, code: api.CodeAgentDevSourceMissing},
	} {
		t.Run(name, func(t *testing.T) {
			body, agent := good, "triage"
			if tc.change != nil {
				tc.change(&body)
			}
			if tc.agent != "" {
				agent = tc.agent
			}
			f := &fakeDevStore{fakeStore: fakeStore{err: tc.err}}
			w := postDevRun(t, f, agent, body)
			// Validation problems answer 400 or 422, as in the rest of the API.
			validation := tc.status == http.StatusUnprocessableEntity && tc.code == "" && w.Code == http.StatusBadRequest
			if w.Code != tc.status && !validation || !strings.Contains(w.Body.String(), tc.code) || tc.err == nil && f.admitted != 0 {
				t.Fatalf("status %d, admitted %d: %s", w.Code, f.admitted, w.Body)
			}
		})
	}
}

// adr: 20261223120000 §7 — working files are stored as the input drive a
// checkout uses, only when they match their name, and once.
func TestUploadDevSource(t *testing.T) {
	body := []byte("archive bytes")
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	upload := func(f *fakeDevStore, files storage.StorageBackend, digest string) *httptest.ResponseRecorder {
		h := newHandler(&f.fakeStore)
		h.Store, h.Files = f, files
		r := httptest.NewRequest(http.MethodPut, "/v1/agents/triage/dev-sources/"+digest, bytes.NewReader(body))
		r.SetPathValue("sha256", digest)
		w := httptest.NewRecorder()
		h.UploadDevSource(w, r, state.Account{ID: "acct", Plan: api.PlanPro})
		return w
	}
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeDevStore{}
	if w := upload(f, files, digest); w.Code != http.StatusCreated || f.stored != digest {
		t.Fatalf("upload %d %s", w.Code, w.Body)
	}
	r, err := files.Get(t.Context(), agentrunproto.InputImageKey("acct", digest))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	var image bytes.Buffer
	if _, err := image.ReadFrom(r); err != nil {
		t.Fatal(err)
	}
	if _, err := agentrunproto.OpenInputArchive(bytes.NewReader(image.Bytes()), agentrunproto.Checkout{SHA256: digest, Bytes: int64(len(body)), MaxExtractedBytes: 1, MaxEntries: 1}); err != nil {
		t.Fatalf("the stored drive: %v", err)
	}

	f = &fakeDevStore{}
	if w := upload(f, files, strings.Repeat("a", 64)); w.Code < 400 || w.Code >= 500 || f.stored != "" {
		t.Fatalf("a wrong digest answered %d and stored %q", w.Code, f.stored)
	}
	f = &fakeDevStore{ready: true}
	if w := upload(f, files, digest); w.Code != http.StatusOK || f.stored != "" {
		t.Fatalf("files stored already: %d, stored %q", w.Code, f.stored)
	}
	full := &agentstore.LimitError{Limit: "AgentDevSourceBytesPerAccount", Max: 1, Observed: 2}
	f = &fakeDevStore{reserve: []error{full, nil}}
	if w := upload(f, files, digest); w.Code != http.StatusCreated || len(f.sweeps) != 1 || f.sweeps[0] != "acct" {
		t.Fatalf("at the limit: %d, sweeps %v", w.Code, f.sweeps)
	}
	f = &fakeDevStore{reserve: []error{full, full}}
	if w := upload(f, files, digest); w.Code < 400 || !strings.Contains(w.Body.String(), "AgentDevSourceBytesPerAccount") {
		t.Fatalf("still at the limit: %d %s", w.Code, w.Body)
	}
}

// adr: 20261224211500 amendment 3 — uploaded files with the same bytes as a
// commit's archive share its image, which runs on the commit still need.
func TestRemovingAnUploadKeepsACommitsArchive(t *testing.T) {
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h, ctx := &agents.Handler{Files: files}, context.Background()
	for _, commit := range []bool{false, true} {
		body := fmt.Sprintf("archive of a commit: %v", commit)
		sum := sha256.Sum256([]byte(body))
		source := agentstore.RunSource{SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(body))}
		if err := h.StoreInputArchive(ctx, "acct", source, strings.NewReader(body)); err != nil {
			t.Fatal(err)
		}
		if commit {
			if err := files.Put(ctx, agentrunproto.CommitMarkKey("acct", source.SHA256), strings.NewReader("1")); err != nil {
				t.Fatal(err)
			}
		}
		if err := h.RemoveInputArchive(ctx, "acct", source.SHA256); err != nil {
			t.Fatal(err)
		}
		object, err := files.Get(ctx, agentrunproto.InputImageKey("acct", source.SHA256))
		if err == nil {
			_ = object.Close()
		}
		if commit != (err == nil) || err != nil && !storage.IsNotFound(err) {
			t.Errorf("commit %v: after the removal %v", commit, err)
		}
	}
}
