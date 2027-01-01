package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type oldTabBackend struct {
	*fakeBackend
	allowed []string
}

func (b *oldTabBackend) ResolveRevisionPin(_ context.Context, _, _, deploymentID string) (bool, error) {
	for _, id := range b.allowed {
		if id == deploymentID {
			return true, nil
		}
	}
	return false, nil
}

type oldTabFixture struct {
	h                   *Handler
	backend             *oldTabBackend
	newID, oldID, stale string
	newCalls, oldCalls  atomic.Int64
	newMissing          func(http.ResponseWriter)
	listed              []string
	oldBusy             atomic.Bool
}

// newOldTabFixture serves one app from a new release that takes all traffic
// and an old one kept for open tabs. Each has only its own files.
func newOldTabFixture(t *testing.T) *oldTabFixture {
	t.Helper()
	h, backend, _ := newTestHandler(t)
	f := &oldTabFixture{h: h, newID: uuid.NewString(), oldID: uuid.NewString(), stale: uuid.NewString()}
	f.newMissing = func(w http.ResponseWriter) { http.Error(w, "new: no such file", http.StatusNotFound) }
	release := func(name string, calls *atomic.Int64) string {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			switch {
			case name == "old" && f.oldBusy.Load():
				http.Error(w, "busy", http.StatusServiceUnavailable)
			case r.URL.Path == "/"+name+".js" || !strings.HasSuffix(r.URL.Path, ".js"):
				w.Header().Set("X-From", name)
				_, _ = io.WriteString(w, "from "+name)
			case name == "new":
				f.newMissing(w)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(server.Close)
		return server.Listener.Addr().String()
	}
	backend.app.RevisionPinTTLSeconds, backend.app.OldTabProtection = 3600, true
	backend.AddTarget(Target{NodeID: release("new", &f.newCalls), InstanceID: "new", DeploymentID: f.newID})
	oldAddr := release("old", &f.oldCalls)
	f.backend = &oldTabBackend{fakeBackend: backend, allowed: []string{f.newID, f.oldID}}
	backend.AddTarget(Target{NodeID: oldAddr, InstanceID: "old", DeploymentID: f.oldID})
	h.backend = &weightedOldTabBackend{oldTabBackend: f.backend, serving: f.newID}
	f.listed = []string{f.newID, f.oldID}
	h.WithOldTabReleases(func(context.Context, string, string) ([]string, error) { return f.listed, nil })
	return f
}

// weightedOldTabBackend sends unpinned requests to the serving release.
type weightedOldTabBackend struct {
	*oldTabBackend
	serving string
}

func (b *weightedOldTabBackend) Pick(appID string) PickResult {
	return b.PickForDeployment(appID, b.serving)
}

func (f *oldTabFixture) get(path, dest string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "http://jane-api.apps.dom"+path, nil)
	if dest != "" {
		r.Header.Set("Sec-Fetch-Dest", dest)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, r)
	return rec
}

// adr: 20261225160000
func TestOldTabGetsItsFilesFromItsRelease(t *testing.T) {
	f := newOldTabFixture(t)
	rec := f.get("/old.js", "script")
	if rec.Code != http.StatusOK || rec.Body.String() != "from old" || rec.Header().Get(api.RevisionHeader) != f.oldID || rec.Header().Get("X-From") != "old" {
		t.Fatalf("old file = %d %q revision %q", rec.Code, rec.Body, rec.Header().Get(api.RevisionHeader))
	}
	if rec := f.get("/new.js", "script"); rec.Body.String() != "from new" || f.oldCalls.Load() != 1 {
		t.Fatalf("new file = %q, %d calls to the old release", rec.Body, f.oldCalls.Load())
	}
	// A single-page app answers a missing file with its HTML page.
	f.newMissing = func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html>")
	}
	if rec := f.get("/old.js", "script"); rec.Body.String() != "from old" {
		t.Fatalf("old file behind an HTML fallback = %q", rec.Body)
	}
}

func TestMissingFileKeepsTheServingReleasesAnswer(t *testing.T) {
	f := newOldTabFixture(t)
	for range 2 {
		rec := f.get("/nowhere.js", "script")
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "new: no such file") || rec.Header().Get(api.RevisionHeader) != f.newID {
			t.Fatalf("missing file = %d %q revision %q", rec.Code, rec.Body, rec.Header().Get(api.RevisionHeader))
		}
	}
	if got := f.oldCalls.Load(); got != 1 {
		t.Fatalf("the old release was asked %d times for the same missing file, want 1", got)
	}
	large := strings.Repeat("x", api.OldTabMaxHeldBytes+1)
	f.newMissing = func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, large)
	}
	if rec := f.get("/large.js", "script"); rec.Code != http.StatusNotFound || rec.Body.String() != large {
		t.Fatalf("large missing answer = %d, %d bytes", rec.Code, rec.Body.Len())
	}
}

func TestOldTabProtectionLeavesOtherRequestsAlone(t *testing.T) {
	for name, tc := range map[string]struct {
		change  func(*oldTabFixture)
		dest    string
		headers []string
	}{
		"an API call":              {dest: "empty"},
		"a page visit":             {dest: "document"},
		"no browser":               {},
		"protection off":           {dest: "script", change: func(f *oldTabFixture) { f.backend.app.OldTabProtection = false }},
		"no other release is kept": {dest: "script", change: func(f *oldTabFixture) { f.listed = []string{f.newID} }},
	} {
		t.Run(name, func(t *testing.T) {
			f := newOldTabFixture(t)
			if tc.change != nil {
				tc.change(f)
			}
			if rec := f.get("/old.js", tc.dest, tc.headers...); rec.Code != http.StatusNotFound || f.oldCalls.Load() != 0 {
				t.Fatalf("answer = %d, %d calls to the old release", rec.Code, f.oldCalls.Load())
			}
		})
	}
}

func TestNextRequestsReachTheReleaseTheirTabLoaded(t *testing.T) {
	f := newOldTabFixture(t)
	for name, tc := range map[string]struct {
		path    string
		headers []string
		want    string
	}{
		"page data":                     {path: "/dashboard?_rsc=1", headers: []string{"X-Deployment-Id", f.oldID}, want: "from old"},
		"a file":                        {path: "/chunk.css?dpl=" + f.oldID, want: "from old"},
		"the current release":           {path: "/dashboard", headers: []string{"X-Deployment-Id", f.newID}, want: "from new"},
		"an expired release":            {path: "/dashboard", headers: []string{"X-Deployment-Id", f.stale}, want: "from new"},
		"another build's ID":            {path: "/dashboard", headers: []string{"X-Deployment-Id", "dpl_something"}, want: "from new"},
		"an app API call without an ID": {path: "/api/orders", want: "from new"},
	} {
		if rec := f.get(tc.path, "", tc.headers...); rec.Code != http.StatusOK || rec.Body.String() != tc.want {
			t.Errorf("%s = %d %q, want %q", name, rec.Code, rec.Body, tc.want)
		}
	}
}

// A release that could not answer may still have the file: only an answer
// that it does not keeps the path from being looked up for a minute.
//
// adr: 20261225160000
func TestOldTabLooksAgainAfterAReleaseCouldNotAnswer(t *testing.T) {
	f := newOldTabFixture(t)
	f.oldBusy.Store(true)
	if rec := f.get("/old.js", "script"); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "new: no such file") {
		t.Fatalf("with the old release busy = %d %q", rec.Code, rec.Body)
	}
	key := "app-1"
	for _, k := range f.h.oldTabs.misses.Keys() {
		key = k
	}
	until, ok := f.h.oldTabs.misses.Get(key)
	if !ok || time.Until(until) > oldTabRetryTTL {
		t.Fatalf("a busy release hides the file for %v (remembered=%t)", time.Until(until), ok)
	}
	f.h.oldTabs.misses.Put(key, time.Now().Add(-time.Second))
	f.oldBusy.Store(false)
	if rec := f.get("/old.js", "script"); rec.Body.String() != "from old" {
		t.Fatalf("once it answers = %d %q", rec.Code, rec.Body)
	}

	// A visitor who leaves teaches nothing.
	gone, cancel := context.WithCancel(context.Background())
	f.newMissing = func(w http.ResponseWriter) {
		http.Error(w, "new: no such file", http.StatusNotFound)
		cancel()
	}
	r := httptest.NewRequest(http.MethodGet, "http://jane-api.apps.dom/left.js", nil).WithContext(gone)
	r.Header.Set("Sec-Fetch-Dest", "script")
	func() {
		defer func() { _ = recover() }() // The proxy may abort the handler.
		f.h.ServeHTTP(httptest.NewRecorder(), r)
	}()
	for _, k := range f.h.oldTabs.misses.Keys() {
		if strings.HasSuffix(k, "/left.js") {
			t.Fatal("a visitor who left hid the file for everyone")
		}
	}
}

// adr: 20261225160000
func TestOldTabsCostUnprotectedHostsNothing(t *testing.T) {
	f := newOldTabFixture(t)
	const host = "jane-api.apps.dom"
	if !f.h.oldTabs.follows(host) {
		t.Fatal("an unknown host is not followed")
	}
	f.backend.app.OldTabProtection = false
	f.get("/new.js", "script")
	if f.h.oldTabs.follows(host) {
		t.Fatal("a host without protection is still followed")
	}
	f.backend.app.OldTabProtection = true
	f.get("/page", "document") // Any request shows that protection is on.
	if rec := f.get("/old.js", "script"); rec.Body.String() != "from old" {
		t.Fatalf("after turning protection on = %d %q", rec.Code, rec.Body)
	}
	f.h.oldTabs.remember(host, false)
	if !f.h.oldTabs.follows(host) {
		t.Fatal("another app of the host switched protection off")
	}
}

// adr: 20261225160000
func TestOldTabsNeedRoomForTwoReleases(t *testing.T) {
	for name, change := range map[string]func(*oldTabFixture){
		"one instance":  func(f *oldTabFixture) { f.backend.app.MaxConcurrency = 1 },
		"the Free plan": func(f *oldTabFixture) { f.backend.app.Plan = api.PlanFree },
	} {
		f := newOldTabFixture(t)
		change(f)
		if rec := f.get("/old.js", "script"); rec.Code != http.StatusNotFound || f.oldCalls.Load() != 0 {
			t.Errorf("%s: answer = %d, %d calls to the old release", name, rec.Code, f.oldCalls.Load())
		}
	}
}

// refusingOldTabBackend has no instance of the old release and no room to
// start one.
type refusingOldTabBackend struct {
	*weightedOldTabBackend
	oldID string
}

func (b *refusingOldTabBackend) PickForDeployment(appID, deploymentID string) PickResult {
	if deploymentID == b.oldID {
		return PickResult{}
	}
	return b.weightedOldTabBackend.PickForDeployment(appID, deploymentID)
}

// A tab's release that cannot take a request must not fail it: the serving
// release answers, as it would without protection.
//
// adr: 20261225160000
func TestNextRequestFallsBackToTheServingRelease(t *testing.T) {
	t.Run("the release expired since the list was read", func(t *testing.T) {
		f := newOldTabFixture(t)
		f.backend.allowed = []string{f.newID}
		if rec := f.get("/dashboard?_rsc=1", "", "X-Deployment-Id", f.oldID); rec.Code != http.StatusOK || rec.Body.String() != "from new" {
			t.Fatalf("page data = %d %q", rec.Code, rec.Body)
		}
	})
	t.Run("no instance of the release can start", func(t *testing.T) {
		f := newOldTabFixture(t)
		f.h.backend = &refusingOldTabBackend{weightedOldTabBackend: f.h.backend.(*weightedOldTabBackend), oldID: f.oldID}
		f.backend.wakeErr = ErrConcurrencyQueueFull
		if rec := f.get("/dashboard", "", api.RevisionHeader, f.oldID); rec.Code != http.StatusTooManyRequests {
			t.Fatalf("an explicit pin = %d %q, want the refusal", rec.Code, rec.Body)
		}
		rec := f.get("/dashboard?_rsc=1", "", "X-Deployment-Id", f.oldID)
		if rec.Code != http.StatusOK || rec.Body.String() != "from new" || rec.Header().Get("Retry-After") != "" || rec.Header().Get(api.RevisionHeader) != f.newID {
			t.Fatalf("page data = %d %q, headers %v", rec.Code, rec.Body, rec.Header())
		}
	})
}

// adr: 20261225160000
func TestOldTabRefusalWriterKeepsWhatCannotBeRepeated(t *testing.T) {
	for name, tc := range map[string]struct {
		tab      func(*oldTabRequest)
		gone     bool
		wantHeld bool
	}{
		"refused":             {tab: func(r *oldTabRequest) { r.pinned, r.refused = true, true }, wantHeld: true},
		"an answer":           {tab: func(r *oldTabRequest) { r.pinned = true }},
		"not pinned":          {tab: func(r *oldTabRequest) { r.refused = true }},
		"the body was read":   {tab: func(r *oldTabRequest) { r.pinned, r.refused = true, true; r.bodyRead.Store(true) }},
		"the visitor is gone": {tab: func(r *oldTabRequest) { r.pinned, r.refused = true, true }, gone: true},
	} {
		visitor, cancel := context.WithCancel(context.Background())
		if tc.gone {
			cancel()
		}
		tab := &oldTabRequest{}
		tc.tab(tab)
		rec := httptest.NewRecorder()
		w := &oldTabRefusalWriter{ResponseWriter: rec, tab: tab, visitor: visitor}
		http.Error(w, "busy", http.StatusTooManyRequests)
		if w.held != tc.wantHeld || (rec.Body.Len() == 0) != tc.wantHeld {
			t.Errorf("%s: held = %t, body %q", name, w.held, rec.Body)
		}
		cancel()
	}
}
