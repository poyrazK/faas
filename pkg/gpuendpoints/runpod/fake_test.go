package runpod

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	gpu "github.com/onebox-faas/faas/pkg/gpuendpoints"
)

const (
	testAPIKey     = "manage-key"
	testRequestKey = "call-key"
)

// fakeRunpod answers like the documented REST API v2. Time moves only when a
// test moves it.
type fakeRunpod struct {
	t  *testing.T
	mu sync.Mutex

	now       time.Time
	next      int
	endpoints []*fakeEndpoint // newest first, as Runpod lists them
	deleted   []*fakeEndpoint
	keys      map[string]fakeKey
	logins    map[string]map[string]string // registry ID to its fields
	calls     []string
	pageSize  int
	lingering bool // workers outlive a stop
	stale     bool // workers run an older release
	fail      map[string]int
	billing   func(record map[string]any)
}

type fakeEndpoint struct {
	id       string
	settings map[string]any
	releases int
	started  time.Time // of its one worker; zero when none runs
	spans    [][2]time.Time
}

type fakeKey struct{ body, id string }

func (e *fakeEndpoint) stop(now time.Time) {
	if !e.started.IsZero() {
		e.spans, e.started = append(e.spans, [2]time.Time{e.started, now}), time.Time{}
	}
}

func (e *fakeEndpoint) maxWorkers() float64 {
	return e.settings["workers"].(map[string]any)["max"].(float64)
}

func newFake(t *testing.T) (*fakeRunpod, *Provider, *httptest.Server) {
	t.Helper()
	fake := &fakeRunpod{t: t, now: time.Date(2027, 1, 10, 9, 20, 0, 0, time.UTC), keys: map[string]fakeKey{}, logins: map[string]map[string]string{}, fail: map[string]int{}, pageSize: 2}
	server := httptest.NewTLSServer(fake)
	t.Cleanup(server.Close)
	made, err := New(testBackend(), testEnv)
	if err != nil {
		t.Fatal(err)
	}
	provider := made.(*Provider)
	provider.api, provider.client = server.URL+"/v2", server.Client()
	provider.target = func(id string) string { return server.URL + "/ingress/" + id }
	provider.now = fake.clock
	return fake, provider, server
}

func testBackend() gpu.BackendConfig {
	return gpu.BackendConfig{ID: "runpod-na", Driver: "runpod", Region: "north-america", Namespace: "gregale",
		Settings:  map[string]string{"data-centers": "US-KS-2,CA-MTL-3"},
		SecretEnv: map[string]string{"api-key": "RP_MANAGE", "request-key": "RP_CALL"}}
}

func testEnv(name string) string {
	return map[string]string{"RP_MANAGE": testAPIKey, "RP_CALL": testRequestKey}[name]
}

func testSpec() gpu.Spec {
	return gpu.Spec{Region: "north-america", GPUClass: gpu.GPU24GB, Image: "registry.example/model@sha256:" + strings.Repeat("a", 64), Port: 8080,
		HealthPath: "/healthz", MaxWorkers: 2, IdleTimeoutSeconds: 60, RequestTimeoutSeconds: 300, MonthlySpendCapMillicents: 1}
}

func (f *fakeRunpod) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fakeRunpod) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

// count returns how many calls started with prefix.
func (f *fakeRunpod) count(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	total := 0
	for _, call := range f.calls {
		if strings.HasPrefix(call, prefix) {
			total++
		}
	}
	return total
}

func (f *fakeRunpod) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if rest, ok := strings.CutPrefix(r.URL.Path, "/ingress/"); ok {
		id, _, _ := strings.Cut(rest, "/")
		f.ingress(w, r, id)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/v2")
	f.calls = append(f.calls, r.Method+" "+path)
	if r.Header.Get("Authorization") != "Bearer "+testAPIKey {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if status := f.fail[r.Method+" "+path]; status != 0 {
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, `{"title":"x","status":1,"detail":"env HF_TOKEN=hf_private is bad"}`)
		return
	}
	body := map[string]any{}
	if r.Method == http.MethodPost || r.Method == http.MethodPatch {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			f.t.Errorf("%s %s: body: %v", r.Method, path, err)
		}
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case path == "/billing/serverless":
		f.serveBilling(w, r)
	case parts[0] == "registries":
		f.serveLogins(w, r.Method, parts[1:], body)
	case path == "/serverless" && r.Method == http.MethodGet:
		f.list(w, r)
	case path == "/serverless" && r.Method == http.MethodPost:
		f.create(w, r.Header.Get("Idempotency-Key"), body)
	default:
		f.serveEndpoint(w, r.Method, parts[1:], body)
	}
}

func (f *fakeRunpod) ingress(w http.ResponseWriter, r *http.Request, id string) {
	f.now = f.now.Add(time.Second)
	if r.Header.Get("Authorization") != "Bearer "+testRequestKey {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	for _, endpoint := range f.endpoints {
		if endpoint.id == id && endpoint.maxWorkers() > 0 {
			if endpoint.started.IsZero() {
				endpoint.started = f.now
			}
			return
		}
	}
	w.WriteHeader(http.StatusServiceUnavailable)
}

func answer(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (f *fakeRunpod) list(w http.ResponseWriter, r *http.Request) {
	from, _ := strconv.Atoi(r.URL.Query().Get("cursor"))
	to := min(from+f.pageSize, len(f.endpoints))
	page := []any{}
	for _, endpoint := range f.endpoints[from:to] {
		page = append(page, endpoint.settings)
	}
	answer(w, http.StatusOK, map[string]any{"endpoints": page, "pagination": map[string]any{"hasNextPage": to < len(f.endpoints), "nextCursor": strconv.Itoa(to)}})
}

func (f *fakeRunpod) create(w http.ResponseWriter, key string, body map[string]any) {
	encoded, _ := json.Marshal(body)
	if used, ok := f.keys[key]; ok {
		index := slices.IndexFunc(f.endpoints, func(e *fakeEndpoint) bool { return e.id == used.id })
		if used.body != string(encoded) || index < 0 {
			w.WriteHeader(http.StatusConflict)
			return
		}
		answer(w, http.StatusCreated, f.endpoints[index].settings)
		return
	}
	f.next++
	endpoint := &fakeEndpoint{id: "ep" + strconv.Itoa(f.next), settings: body, releases: 1}
	body["id"], body["createdAt"] = endpoint.id, f.now.Format(time.RFC3339)
	f.endpoints = append([]*fakeEndpoint{endpoint}, f.endpoints...)
	f.keys[key] = fakeKey{body: string(encoded), id: endpoint.id}
	answer(w, http.StatusCreated, body)
}

func (f *fakeRunpod) serveEndpoint(w http.ResponseWriter, method string, parts []string, body map[string]any) {
	index := slices.IndexFunc(f.endpoints, func(e *fakeEndpoint) bool { return e.id == parts[0] })
	if index < 0 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	endpoint := f.endpoints[index]
	switch {
	case len(parts) == 2 && parts[1] == "workers":
		list := []any{}
		if !endpoint.started.IsZero() {
			list = append(list, map[string]any{"id": "w1", "status": "RUNNING", "gpuCount": 1, "isStale": f.stale})
		}
		answer(w, http.StatusOK, map[string]any{"workers": list, "summary": map[string]any{}})
	case method == http.MethodGet:
		answer(w, http.StatusOK, endpoint.settings)
	case method == http.MethodPatch:
		if _, ok := body["image"]; ok {
			endpoint.releases++
		}
		maps.Copy(endpoint.settings, body)
		if endpoint.maxWorkers() == 0 && !f.lingering {
			endpoint.stop(f.now)
		}
		answer(w, http.StatusOK, endpoint.settings)
	case method == http.MethodDelete:
		endpoint.stop(f.now)
		f.deleted, f.endpoints = append(f.deleted, endpoint), slices.Delete(f.endpoints, index, index+1)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (f *fakeRunpod) serveLogins(w http.ResponseWriter, method string, parts []string, body map[string]any) {
	switch {
	case method == http.MethodGet:
		list := []any{}
		for id, login := range f.logins {
			list = append(list, map[string]any{"id": id, "name": login["name"]})
		}
		answer(w, http.StatusOK, map[string]any{"registries": list})
	case method == http.MethodPost:
		f.next++
		id := "reg_" + strconv.Itoa(f.next)
		f.logins[id] = map[string]string{"name": body["name"].(string), "password": body["password"].(string)}
		answer(w, http.StatusCreated, map[string]any{"id": id, "name": body["name"]})
	case f.logins[parts[0]] == nil:
		w.WriteHeader(http.StatusNotFound)
	case method == http.MethodPatch:
		f.logins[parts[0]]["password"] = body["password"].(string)
		answer(w, http.StatusOK, map[string]any{"id": parts[0]})
	case method == http.MethodDelete:
		delete(f.logins, parts[0])
		w.WriteHeader(http.StatusNoContent)
	}
}

func (f *fakeRunpod) serveBilling(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	start, startErr := time.Parse(time.RFC3339, query.Get("startTime"))
	end, endErr := time.Parse(time.RFC3339, query.Get("endTime"))
	if startErr != nil || endErr != nil || query.Get("bucketSize") != "hour" {
		w.WriteHeader(http.StatusUnprocessableEntity)
		return
	}
	records := []any{}
	for _, endpoint := range append(slices.Clone(f.endpoints), f.deleted...) {
		spans := endpoint.spans
		if !endpoint.started.IsZero() {
			spans = append(slices.Clone(spans), [2]time.Time{endpoint.started, f.now})
		}
		total := time.Duration(0)
		for _, span := range spans {
			from, to := span[0], span[1]
			if from.Before(start) {
				from = start
			}
			if to.After(end) {
				to = end
			}
			total += max(0, to.Sub(from))
		}
		if total > 0 {
			record := map[string]any{"startTime": start, "endTime": end, "serverlessId": endpoint.id, "timeBilledMs": total.Milliseconds()}
			if f.billing != nil {
				f.billing(record)
			}
			records = append(records, record)
		}
	}
	answer(w, http.StatusOK, map[string]any{"records": records, "metadata": map[string]any{}})
}
