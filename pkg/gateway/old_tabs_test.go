package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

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
