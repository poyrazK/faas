package buildcache

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/buildcache"
	"github.com/onebox-faas/faas/pkg/storage"
)

// memIndex keeps entries in memory; eviction is the real store's to test.
type memIndex struct {
	mu                 sync.Mutex
	uploading, live    map[string]store.Entry // by ID
	deleted            []store.Deleted
	accounts           []store.Account
	activity           map[string]store.Activity
	trimmed            map[string]int64 // cap by account
	forgotten, removed []string
	recordErr          error
}

func newMemIndex() *memIndex {
	return &memIndex{uploading: map[string]store.Entry{}, live: map[string]store.Entry{}, activity: map[string]store.Activity{}, trimmed: map[string]int64{}}
}

func (m *memIndex) Begin(_ context.Context, e store.Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.uploading[e.ID] = e
	return nil
}

func (m *memIndex) Discard(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.uploading[id]; ok {
		delete(m.uploading, id)
		m.deleted = append(m.deleted, store.Deleted{ID: id, AccountID: e.AccountID})
	}
	return nil
}

func (m *memIndex) Publish(_ context.Context, e store.Entry, _ int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.uploading, e.ID)
	e.LastUsedAt = time.Now()
	m.live[e.ID] = e
	return nil
}

func (m *memIndex) Find(_ context.Context, accountID, tool, key string) (store.Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.live {
		if e.AccountID == accountID && e.Tool == tool && e.Key == key {
			return e, nil
		}
	}
	return store.Entry{}, store.ErrNotFound
}
func (m *memIndex) Touch(context.Context, string) error { return nil }
func (m *memIndex) Drop(_ context.Context, _, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.live, id)
	return nil
}
func (m *memIndex) Clear(context.Context, string) (int64, error) { return int64(len(m.live)), nil }
func (m *memIndex) Trim(_ context.Context, accountID string, capBytes int64, _ time.Duration) (int64, error) {
	m.trimmed[accountID] = capBytes
	return 0, nil
}
func (m *memIndex) Accounts(context.Context, string) ([]store.Account, error) { return m.accounts, nil }
func (m *memIndex) Forget(_ context.Context, id string) error {
	m.forgotten = append(m.forgotten, id)
	return nil
}
func (m *memIndex) Abandon(context.Context, time.Duration) error { return nil }
func (m *memIndex) Deleted(context.Context, time.Duration) ([]store.Deleted, error) {
	return append([]store.Deleted(nil), m.deleted...), nil
}
func (m *memIndex) Remove(_ context.Context, id string) error {
	m.removed = append(m.removed, id)
	m.deleted = m.deleted[1:]
	return nil
}
func (m *memIndex) Record(_ context.Context, accountID string, a store.Activity) error {
	if m.recordErr == nil {
		m.activity[accountID] = a
	}
	return m.recordErr
}
func (m *memIndex) Prune(context.Context, int) error { return nil }
func (m *memIndex) Usage(_ context.Context, accountID string, _ int) (store.Usage, error) {
	return store.Usage{Bytes: 5, Entries: 1, Activity: m.activity[accountID]}, nil
}

type fixture struct {
	h     *Handler
	index *memIndex
	blobs storage.StorageBackend
	url   string
}

// serve runs the handler for the account named in the Account header.
func serve(t *testing.T) *fixture {
	t.Helper()
	blobs, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{index: newMemIndex(), blobs: blobs}
	f.h = New(f.index, func(context.Context) (storage.StorageBackend, error) { return blobs, nil }, slog.New(slog.DiscardHandler))
	mux := http.NewServeMux()
	route := func(pattern string, serve func(http.ResponseWriter, *http.Request, state.Account)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			plan := api.PlanPro
			if p := r.Header.Get("Plan"); p != "" {
				plan = api.Plan(p)
			}
			serve(w, r, state.Account{ID: r.Header.Get("Account"), Plan: plan})
		})
	}
	route("GET /v8/artifacts/status", f.h.Status)
	route("GET /v8/artifacts/{hash}", f.h.Get)
	route("PUT /v8/artifacts/{hash}", f.h.Put)
	route("GET /{tool}/{path...}", f.h.GetFile)
	route("PUT /{tool}/{path...}", f.h.PutFile)
	route("PROPFIND /{tool}/{path...}", f.h.Stat)
	route("MKCOL /{tool}/{path...}", f.h.MakeCollection)
	route("GET /usage", f.h.Usage)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}

// answer is a response whose body was read.
type answer struct {
	StatusCode    int
	Header        http.Header
	ContentLength int64
}

func (f *fixture) do(t *testing.T, method, path, account string, body io.Reader, headers map[string]string) (answer, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, f.url+path, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Account", account)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return answer{resp.StatusCode, resp.Header, resp.ContentLength}, string(raw)
}

func TestArtifactRoundTrip(t *testing.T) {
	f := serve(t)
	headers := map[string]string{"x-artifact-duration": "4200", "x-artifact-tag": "signature="}
	if resp, body := f.do(t, "PUT", "/v8/artifacts/abc123", "a", strings.NewReader("hello"), headers); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("put: %d %s", resp.StatusCode, body)
	}
	resp, body := f.do(t, "GET", "/v8/artifacts/abc123", "a", nil, nil)
	if resp.StatusCode != 200 || body != "hello" || resp.Header.Get("x-artifact-duration") != "4200" || resp.Header.Get("x-artifact-tag") != "signature=" {
		t.Fatalf("get: %d %q %v", resp.StatusCode, body, resp.Header)
	}
	if resp, body := f.do(t, "HEAD", "/v8/artifacts/abc123", "a", nil, nil); resp.StatusCode != 200 || body != "" || resp.ContentLength != 5 {
		t.Fatalf("head: %d %q length %d", resp.StatusCode, body, resp.ContentLength)
	}
	// Another account's cache does not have it, and a miss is no API error.
	resp, _ = f.do(t, "GET", "/v8/artifacts/abc123", "b", nil, nil)
	if resp.StatusCode != 404 || resp.Header.Get(api.ErrorCodeHeader) != "" {
		t.Fatalf("other account: %d %v", resp.StatusCode, resp.Header)
	}
	f.h.FlushStats(t.Context())
	if got, want := f.index.activity["a"], (store.Activity{Hits: 1, Uploads: 1, DownloadedBytes: 5, UploadedBytes: 5, SavedMS: 4200}); got != want {
		t.Fatalf("activity %+v, want %+v", got, want)
	}
	if got := f.index.activity["b"]; got != (store.Activity{Misses: 1}) {
		t.Fatalf("activity of b %+v", got)
	}
	_, body = f.do(t, "GET", "/usage", "a", nil, nil)
	var usage api.BuildCache
	if err := json.Unmarshal([]byte(body), &usage); err != nil || usage.Hits != 1 || usage.LimitBytes != 25<<30 || usage.IdleDays != 14 {
		t.Fatalf("usage %+v, %v", usage, err)
	}
}

func TestUploadRefusals(t *testing.T) {
	f := serve(t)
	for name, tc := range map[string]struct {
		hash    string
		body    io.Reader
		headers map[string]string
		status  int
	}{
		"bad hash":     {"a.b", strings.NewReader("x"), nil, 400},
		"long hash":    {strings.Repeat("a", 129), strings.NewReader("x"), nil, 400},
		"no length":    {"a", io.MultiReader(strings.NewReader("x")), nil, 411},
		"empty":        {"a", http.NoBody, nil, 400},
		"free plan":    {"a", strings.NewReader("x"), map[string]string{"Plan": "free"}, 402},
		"long tag":     {"a", strings.NewReader("x"), map[string]string{"x-artifact-tag": strings.Repeat("t", 601)}, 400},
		"odd duration": {"a", strings.NewReader("x"), map[string]string{"x-artifact-duration": "-3"}, 202},
	} {
		t.Run(name, func(t *testing.T) {
			if resp, body := f.do(t, "PUT", "/v8/artifacts/"+tc.hash, "a", tc.body, tc.headers); resp.StatusCode != tc.status {
				t.Fatalf("got %d %s, want %d", resp.StatusCode, body, tc.status)
			}
		})
	}
	// Refused by its declared size, before a byte is read.
	r := httptest.NewRequest("PUT", "/", http.NoBody)
	r.ContentLength = api.BuildCacheEntryMaxBytes + 1
	if _, problem := upload(r, state.Account{Plan: api.PlanScale}, store.ToolTurborepo, "a"); problem == nil || problem.Status != http.StatusRequestEntityTooLarge || *problem.Limit != api.BuildCacheEntryMaxBytes {
		t.Fatalf("too large: %+v", problem)
	}
}

func TestStatusByPlan(t *testing.T) {
	f := serve(t)
	for plan, want := range map[string]string{"free": "disabled", "hobby": "enabled"} {
		if _, body := f.do(t, "GET", "/v8/artifacts/status", "a", nil, map[string]string{"Plan": plan}); !strings.Contains(body, want) {
			t.Errorf("%s: %s", plan, body)
		}
	}
}

func TestCutUploadLeavesNoEntry(t *testing.T) {
	f := serve(t)
	e := store.Entry{ID: "11111111-1111-1111-1111-111111111111", AccountID: "a", Key: "k", SizeBytes: 10}
	if err := f.h.store(t.Context(), e, strings.NewReader("short"), 100); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("got %v", err)
	}
	if len(f.index.live) != 0 || len(f.index.uploading) != 0 || len(f.index.deleted) != 1 {
		t.Fatalf("live %v, uploading %v, deleted %v", f.index.live, f.index.uploading, f.index.deleted)
	}
}

func TestMissingFileIsAMissAndDropsTheEntry(t *testing.T) {
	f := serve(t)
	f.do(t, "PUT", "/v8/artifacts/k", "a", strings.NewReader("hello"), nil)
	for id := range f.index.live {
		if err := f.blobs.Delete(t.Context(), blobKey("a", id)); err != nil {
			t.Fatal(err)
		}
	}
	if resp, _ := f.do(t, "GET", "/v8/artifacts/k", "a", nil, nil); resp.StatusCode != 404 {
		t.Fatalf("got %d", resp.StatusCode)
	}
	if len(f.index.live) != 0 {
		t.Fatal("the entry is still there")
	}
}

func TestSweepDeletesFilesAndTrimsToThePlan(t *testing.T) {
	f := serve(t)
	ctx := t.Context()
	for _, id := range []string{"one", "two"} { // two's file is already gone
		f.index.deleted = append(f.index.deleted, store.Deleted{ID: id, AccountID: "a"})
	}
	if err := f.blobs.Put(ctx, blobKey("a", "one"), bytes.NewReader([]byte("x"))); err != nil {
		t.Fatal(err)
	}
	f.h.DeleteFiles(ctx)
	if _, err := f.blobs.Get(ctx, blobKey("a", "one")); !storage.IsNotFound(err) {
		t.Fatalf("file still there: %v", err)
	}
	if len(f.index.removed) != 2 {
		t.Fatalf("removed %v", f.index.removed)
	}
	f.index.accounts = []store.Account{{ID: "a", Plan: "hobby"}, {ID: "b", Plan: "free"}, {ID: "gone"}}
	f.h.Trim(ctx)
	if f.index.trimmed["a"] != 5<<30 || f.index.trimmed["b"] != 0 || f.index.trimmed["gone"] != 0 || len(f.index.trimmed) != 3 {
		t.Fatalf("trimmed to %v", f.index.trimmed)
	}
	if len(f.index.forgotten) != 1 || f.index.forgotten[0] != "gone" {
		t.Fatalf("forgot %v", f.index.forgotten)
	}
}

func TestCountsSurviveAFailedWrite(t *testing.T) {
	f := serve(t)
	f.h.stats.add("a", store.Activity{Hits: 1})
	f.index.recordErr = errors.New("database is away")
	f.h.FlushStats(t.Context())
	f.index.recordErr = nil
	f.h.stats.add("a", store.Activity{Hits: 1})
	f.h.FlushStats(t.Context())
	if got := f.index.activity["a"].Hits; got != 2 {
		t.Fatalf("%d hits, want 2", got)
	}
}

func TestSlotsBoundAnAccountAndTheProcess(t *testing.T) {
	s := newSlots(3, 2)
	ctx := t.Context()
	take := func(id string) (func(), bool) { return s.acquire(ctx, id, 10*time.Millisecond) }
	a1, ok1 := take("a")
	_, ok2 := take("a")
	if _, ok := take("a"); !ok1 || !ok2 || ok {
		t.Fatal("an account holds more than its slots")
	}
	if _, ok := take("b"); !ok {
		t.Fatal("another account got no slot")
	}
	if _, ok := take("b"); ok {
		t.Fatal("the process holds more than its slots")
	}
	a1()
	release, ok := take("b")
	if !ok {
		t.Fatal("a released slot is not reused")
	}
	release()
	if len(s.accounts) != 2 || len(s.all) != 2 {
		t.Fatalf("%d accounts, %d slots in use", len(s.accounts), len(s.all))
	}
}

func TestToolsKeepTheirOwnEntries(t *testing.T) {
	f := serve(t)
	const nx = "/nx/v1/cache/abc"
	for path, body := range map[string]string{"/gradle/abc": "gradle", "/bazel/ac/abc": "action", "/bazel/cas/abc": "file", "/sccache/a/b/c/abc": "object", nx: "nx", "/ccache/ab/c": "ccache", "/go/abc": ""} {
		if resp, out := f.do(t, "PUT", path, "a", strings.NewReader(body), map[string]string{"x-artifact-tag": "note"}); resp.StatusCode != 200 {
			t.Fatalf("put %s: %d %s", path, resp.StatusCode, out)
		}
		resp, got := f.do(t, "GET", path, "a", nil, nil)
		if resp.StatusCode != 200 || got != body || resp.Header.Get("x-artifact-tag") != "note" || resp.ContentLength != int64(len(body)) {
			t.Fatalf("get %s: %d %q", path, resp.StatusCode, got)
		}
		if resp, _ := f.do(t, "GET", path, "b", nil, nil); resp.StatusCode != 404 {
			t.Fatalf("another account read %s: %d", path, resp.StatusCode)
		}
	}
	for path, want := range map[string]int{"/make/abc": 404, "/gradle/a%20b": 400, "/gradle/": 400, "/sccache/" + strings.Repeat("a", 129): 400} {
		if resp, out := f.do(t, "GET", path, "a", nil, nil); resp.StatusCode != want {
			t.Errorf("get %s: %d %s, want %d", path, resp.StatusCode, out, want)
		}
	}
}

// sccache looks for a folder, makes it, and stores and looks up files in it.
func TestSccacheWebDAV(t *testing.T) {
	f := serve(t)
	for _, tc := range []struct {
		method, path string
		status       int
		has          string
	}{
		{"PROPFIND", "/sccache/a/b/", 207, "<D:collection/>"},
		{"MKCOL", "/sccache/a/b/", 201, ""},
		{"PROPFIND", "/sccache/a/b/abc", 404, ""},
		{"PUT", "/sccache/a/b/abc", 200, ""},
		{"PROPFIND", "/sccache/a/b/abc", 207, "<D:getcontentlength>5<"},
		{"GET", "/sccache/.sccache_check", 404, ""},
		{"PUT", "/sccache/.sccache_check", 200, ""},
		{"PROPFIND", "/gradle/a/", 405, ""},
	} {
		var body io.Reader
		if tc.method == "PUT" {
			body = strings.NewReader("hello")
		}
		if resp, out := f.do(t, tc.method, tc.path, "a", body, nil); resp.StatusCode != tc.status || !strings.Contains(out, tc.has) {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, resp.StatusCode, out)
		}
	}
	f.h.FlushStats(t.Context())
	if got := f.index.activity["a"]; got.Misses != 0 || got.Uploads != 1 || len(f.index.live) != 1 {
		t.Errorf("sccache's own check was counted or stored: %+v, %d entries", got, len(f.index.live))
	}
}
