// adr: 20261231182920 — a session reads a bucket as a folder only behind the
// switch and for a caller who may read apps and storage; others cannot enter
// it, and it is never checkpointed or published.
package sandboxes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/sandboxbucket"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const bucketBody = `{"preset":"codex","buckets":[{"app":"billing","bucket":"data","prefix":"sets/","mount_path":"/data"}]}`

func storageKey() *state.APIKey {
	return identityKey(api.ScopeSandboxesWrite, api.ScopeDeployWrite, api.ScopeAppsRead, api.ScopeStorageRead)
}

func TestSandboxBucketAdmission(t *testing.T) {
	many := make([]string, api.SandboxBucketMountsPerSession+1)
	for i := range many {
		many[i] = `{"app":"billing","bucket":"data","mount_path":"/d` + string(rune('a'+i)) + `"}`
	}
	for _, tc := range []struct {
		name, body string
		key        *state.APIKey
		off        bool
		status     int
		code       string
	}{
		{"signed in", bucketBody, nil, false, http.StatusCreated, ""},
		{"key", bucketBody, storageKey(), false, http.StatusCreated, ""},
		{"admin key", bucketBody, identityKey(api.ScopeAdmin), false, http.StatusCreated, ""},
		{"switched off", bucketBody, nil, true, http.StatusUnprocessableEntity, api.CodeSandboxBucketsDisabled},
		{"key without storage", bucketBody, identityKey(api.ScopeSandboxesWrite, api.ScopeDeployWrite, api.ScopeAppsRead), false, http.StatusForbidden, ""},
		{"key without apps", bucketBody, identityKey(api.ScopeSandboxesWrite, api.ScopeStorageRead), false, http.StatusForbidden, ""},
		{"tenant key", bucketBody, &state.APIKey{PlatformTenantID: "tenant", Scopes: []string{api.ScopeAdmin}}, false, http.StatusForbidden, ""},
		{"system path", strings.Replace(bucketBody, `"/data"`, `"/etc"`, 1), nil, false, http.StatusBadRequest, ""},
		{"too many", `{"preset":"codex","buckets":[` + strings.Join(many, ",") + `]}`, nil, false, http.StatusForbidden, api.CodeAgentLimit},
		{"none asked", `{"preset":"codex","buckets":[]}`, nil, true, http.StatusCreated, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.h.BucketMounts = !tc.off
			status, problem, _ := f.createAs(tc.key, tc.body)
			if status != tc.status || tc.code != "" && problem.Code != tc.code {
				t.Fatalf("got %d %+v", status, problem)
			}
			if status != http.StatusCreated {
				if len(f.store.sessions) != 0 {
					t.Fatal("a refused session was stored")
				}
				return
			}
			var want []api.SandboxBucket
			issuer := ""
			if tc.body == bucketBody {
				want = []api.SandboxBucket{{App: "billing", Environment: "default", Bucket: "data", Prefix: "sets/", MountPath: "/data"}}
				if tc.key != nil {
					issuer = tc.key.ID
				}
			}
			if a := f.store.admitted; !reflect.DeepEqual(a.Buckets, want) || a.BucketsIssuerKeyID != issuer {
				t.Fatalf("admitted %+v by %q", a.Buckets, a.BucketsIssuerKeyID)
			}
		})
	}
	f := newFixture(t)
	f.h.BucketMounts = true
	f.store.err = &agentstore.SandboxBucketError{App: "billing", Environment: "default", Bucket: "data"}
	if status, problem, _ := f.createAs(nil, bucketBody); status != http.StatusNotFound || problem.Code != api.CodeSandboxBucketNotFound || !strings.Contains(problem.Detail, "production") {
		t.Errorf("no such bucket: %d %+v", status, problem)
	}
}

func TestBucketSessionIsClosedToOtherKeys(t *testing.T) {
	f := newFixture(t)
	f.h.Persistent, f.h.PreviewDomain = true, previewDomain
	sb, _ := f.create(t, pro(), `{"preset":"codex"}`)
	f.store.sessions[0].State, f.store.sessions[0].RequiresAppRead = agentstore.SandboxReady, true
	f.store.sessions[0].Buckets = []api.SandboxBucket{{App: "billing", Environment: "default", Bucket: "data", MountPath: "/data"}}
	call := func(h func(http.ResponseWriter, *http.Request, state.Account), key *state.APIKey, method, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/v1/sandboxes/"+sb.ID, strings.NewReader(body))
		r.SetPathValue("id", sb.ID)
		w := httptest.NewRecorder()
		h(w, r.WithContext(middleware.WithPrincipal(r.Context(), pro(), key, nil)), pro())
		return w
	}
	reader := identityKey(api.ScopeSandboxesWrite, api.ScopeDeployWrite, api.ScopeAppsRead)
	for name, tc := range map[string]struct {
		h            func(http.ResponseWriter, *http.Request, state.Account)
		method, body string
	}{
		"get":  {f.h.Get, http.MethodGet, ""},
		"port": {f.h.ExposePort, http.MethodPost, `{"port":3000}`},
		"fork": {f.h.Fork, http.MethodPost, `{"count":1}`},
	} {
		if w := call(tc.h, reader, tc.method, tc.body); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), `"token"`) {
			t.Errorf("%s without storage:read = %d %s", name, w.Code, w.Body)
		}
	}
	w := call(f.h.Get, storageKey(), http.MethodGet, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"environment":"production"`) {
		t.Errorf("get with storage:read = %d %s", w.Code, w.Body)
	}
	login := storageKey()
	login.Label = api.CLILoginKeyLabel
	if w := call(f.h.Fork, login, http.MethodPost, `{"count":1}`); w.Code != http.StatusAccepted {
		t.Errorf("fork with storage:read = %d %s", w.Code, w.Body)
	}
	if a := f.store.forked; a.CreatedByKeyID != "" || a.BucketsIssuerKeyID != login.ID {
		t.Errorf("forked by a sign-in's key: creator %q, buckets from %q", a.CreatedByKeyID, a.BucketsIssuerKeyID)
	}
	f.store.sessions[0].Name = "trainer"
	named := func(key *state.APIKey) string {
		r := httptest.NewRequest(http.MethodGet, "/v1/sandboxes?name=trainer", nil)
		w := httptest.NewRecorder()
		f.h.List(w, r.WithContext(middleware.WithPrincipal(r.Context(), pro(), key, nil)), pro())
		return w.Body.String()
	}
	for _, key := range []*state.APIKey{reader, identityKey(api.ScopeSandboxesWrite)} {
		if got := named(key); !strings.Contains(got, sb.ID) || strings.Contains(got, "billing") {
			t.Errorf("found by name without storage:read = %s", got)
		}
	}
	if got := named(storageKey()); !strings.Contains(got, "billing") {
		t.Errorf("found by name with storage:read = %s", got)
	}
}

func TestBucketSessionIsNotCheckpointedOrPublished(t *testing.T) {
	buckets := []api.SandboxBucket{{App: "billing", Bucket: "data", MountPath: "/data"}}
	f, _ := checkpointFixture(t, readyCheckpoint())
	sb, _ := f.create(t, pro(), `{"preset":"codex"}`)
	f.store.sessions[0].State, f.store.sessions[0].Buckets = agentstore.SandboxReady, buckets
	r := httptest.NewRequest(http.MethodPost, "/v1/sandboxes/"+sb.ID+"/checkpoints", strings.NewReader(`{"name":"warm"}`))
	r.SetPathValue("id", sb.ID)
	w := httptest.NewRecorder()
	f.h.CreateCheckpoint(w, r.WithContext(middleware.WithPrincipal(r.Context(), pro(), nil, nil)), pro())
	var p api.Problem
	if _ = json.Unmarshal(w.Body.Bytes(), &p); w.Code != http.StatusConflict || p.Code != api.CodeSandboxBucketAttached {
		t.Errorf("checkpoint = %d %s", w.Code, w.Body)
	}
	f, ts := toolFixture(t, &guest{})
	f.store.sessions[len(f.store.sessions)-1].Buckets = buckets
	if code := f.call(t, f.h.PublishTool, pro(), http.MethodPost, "/v1/sandbox-tools", publishBody, "", &p); code != http.StatusConflict || p.Code != api.CodeSandboxBucketAttached || ts.published != nil {
		t.Errorf("publish = %d %+v", code, p)
	}
}

// A stored create response that names a bucket is only repeated to a caller
// with the same access.
func TestBucketIdempotencyKey(t *testing.T) {
	keyFor := func(caller *state.APIKey, body string) string {
		r := httptest.NewRequest(http.MethodPost, "/v1/sandboxes", strings.NewReader(body))
		return sandboxes.IdentityIdempotencyKey(r.WithContext(middleware.WithPrincipal(r.Context(), pro(), caller, nil)), pro(), "k")
	}
	reader := identityKey(api.ScopeSandboxesWrite, api.ScopeAppsRead)
	if with, without := keyFor(storageKey(), bucketBody), keyFor(reader, bucketBody); with == without || with == "k" || without == "k" {
		t.Errorf("keys %q and %q", with, without)
	}
	if got := keyFor(reader, `{"preset":"codex","buckets":[]}`); got != "k" {
		t.Errorf("no bucket: %q", got)
	}
	// Creates from before buckets keep the key they had, so that a retry
	// across the release finds its answer.
	long := `{"preset":"codex","setup":"` + strings.Repeat("x", 40<<10) + `"`
	const before = "sandbox with identity, allowed false\nk"
	for name, tc := range map[string]struct {
		key  *state.APIKey
		body string
		kept bool
	}{
		"long body":                     {reader, long + `}`, true},
		"open session":                  {storageKey(), `{"name":"a","get_or_create":true}`, true},
		"open session, without storage": {reader, `{"name":"a","get_or_create":true}`, false},
		"long body with a bucket":       {reader, long + `,"buckets":[{}]}`, false},
	} {
		if got := keyFor(tc.key, tc.body); (got == before) != tc.kept {
			t.Errorf("%s: %q", name, got)
		}
	}
}

type ticketStore struct {
	*fakeStore
	tickets map[string]agentstore.SandboxBucketGrant
}

func (s *ticketStore) RedeemSandboxBucketTicket(_ context.Context, hash []byte) (agentstore.SandboxBucketGrant, error) {
	g, ok := s.tickets[string(hash)]
	delete(s.tickets, string(hash))
	if !ok {
		return g, agentstore.ErrNotFound
	}
	return g, nil
}

func TestBucketCredential(t *testing.T) {
	f := newFixture(t)
	grant := agentstore.SandboxBucketGrant{SandboxID: "sb", AccountID: account, Instance: "vm", BucketID: "b", Bucket: "data", KeyPrefix: "sets/"}
	f.h.Store = &ticketStore{fakeStore: f.store, tickets: map[string]agentstore.SandboxBucketGrant{string(sandboxbucket.Hash("good")): grant}}
	f.h.IssueBucketCredential = func(_ context.Context, g agentstore.SandboxBucketGrant) (sandboxbucket.Credential, error) {
		if g != grant {
			t.Errorf("issued for %+v", g)
		}
		return sandboxbucket.Credential{AccessKeyID: "GRGW", Bucket: g.Bucket}, nil
	}
	for i, tc := range []struct {
		ticket string
		want   int
	}{{"", http.StatusUnauthorized}, {"bad", http.StatusUnauthorized}, {"good", http.StatusOK}, {"good", http.StatusUnauthorized}} {
		r := httptest.NewRequest(http.MethodPost, sandboxbucket.CredentialPath, nil)
		r.Header.Set(sandboxbucket.TicketHeader, tc.ticket)
		w := httptest.NewRecorder()
		f.h.BucketCredential(w, r)
		if w.Code != tc.want {
			t.Errorf("%d: %q = %d %s", i, tc.ticket, w.Code, w.Body)
		}
		var c sandboxbucket.Credential
		if tc.want == http.StatusOK && (json.Unmarshal(w.Body.Bytes(), &c) != nil || c.Bucket != "data" || w.Header().Get("Cache-Control") != "no-store") {
			t.Errorf("credential = %+v %v", c, w.Header())
		}
	}
}
