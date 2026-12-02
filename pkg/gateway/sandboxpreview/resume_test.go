// adr: 20261122132055 amendment "implicit resume" — a private port's
// request with its preview token resumes a paused session, waits for its VM
// and is proxied there, and the new placement is cached; a public port's
// request never resumes a session; an ended session is 404, a plan without
// persistent sessions 403, and a session still resuming at the deadline 503
// with Retry-After.
package sandboxpreview_test

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxpreview"
)

// fakeResumer answers "resuming" pending times, then the placement (or err).
type fakeResumer struct {
	mu      sync.Mutex
	pending int
	err     error
	tokens  []string
	onAsk   func()
}

func (r *fakeResumer) ResumeForPreview(_ context.Context, token string) (sandboxpreview.Placement, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tokens = append(r.tokens, token)
	if r.onAsk != nil {
		r.onAsk()
	}
	if r.err != nil {
		return sandboxpreview.Placement{}, r.err
	}
	if r.pending > 0 {
		r.pending--
		return sandboxpreview.Placement{State: "resuming"}, nil
	}
	return sandboxpreview.Placement{State: "ready", NodeID: "node-a", InstanceID: "vm-1"}, nil
}

func (r *fakeResumer) asks() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.tokens)
}

// paused fixes the route of a paused session: live, with no placement.
func paused(f fixture) {
	f.routes.mu.Lock()
	f.routes.route.NodeID, f.routes.route.InstanceID, f.routes.route.Paused = "", "", true
	f.routes.mu.Unlock()
}

func TestPrivatePreviewResumesAPausedSession(t *testing.T) {
	f := newFixture(t)
	paused(f)
	res := &fakeResumer{pending: 1}
	f.h.Resumer = res
	tok := f.token(t, sandboxID, 3000)
	rec := f.do(t, host(3000, sandboxID), "/app", "Authorization", "Bearer "+tok)
	if rec.Code != http.StatusOK || rec.Body.String() != "hello /app" {
		t.Fatalf("resumed preview = %d %q", rec.Code, rec.Body.String())
	}
	<-f.seen
	if res.asks() != 2 || res.tokens[0] != tok {
		t.Fatalf("apid asked %d times with %v", res.asks(), res.tokens)
	}
	// The new placement is cached: the next request goes straight to the VM.
	if rec := f.do(t, host(3000, sandboxID), "/next", "Authorization", "Bearer "+tok); rec.Code != http.StatusOK {
		t.Fatalf("next = %d", rec.Code)
	}
	<-f.seen
	if res.asks() != 2 {
		t.Fatalf("the next request asked apid again (%d asks)", res.asks())
	}
	// A public port's request reaches the running VM too, not "paused".
	if rec := f.do(t, host(8080, sandboxID), "/pub"); rec.Code != http.StatusOK {
		t.Fatalf("public after the resume = %d: %s", rec.Code, rec.Body.String())
	}
	<-f.seen
}

// moved fixes a cached route to a VM the node no longer runs, as when the
// session paused within RouteCacheTTL.
func moved(f fixture) {
	f.routes.mu.Lock()
	f.routes.route.InstanceID = "vm-gone"
	f.routes.mu.Unlock()
}

// A private request that reaches a VM the session left resumes the session
// and is sent again; a public one is asked to retry without a resume.
func TestPreviewThatMissesItsVMResumes(t *testing.T) {
	f := newFixture(t)
	moved(f)
	res := &fakeResumer{}
	f.h.Resumer = res
	tok := f.token(t, sandboxID, 3000)
	rec := f.do(t, host(3000, sandboxID), "/app", "Authorization", "Bearer "+tok)
	if rec.Code != http.StatusOK || rec.Body.String() != "hello /app" {
		t.Fatalf("missed private preview = %d %q", rec.Code, rec.Body.String())
	}
	<-f.seen
	if res.asks() != 1 {
		t.Fatalf("apid asked %d times", res.asks())
	}

	g := newFixture(t)
	moved(g)
	pub := &fakeResumer{}
	g.h.Resumer = pub
	rec = g.do(t, host(8080, sandboxID), "/")
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "0" || pub.asks() != 0 {
		t.Fatalf("missed public preview = %d Retry-After %q, %d asks", rec.Code, rec.Header().Get("Retry-After"), pub.asks())
	}

	// A public request that misses a session now pausing is answered as
	// paused, with no Retry-After: 0 to retry into.
	p := newFixture(t)
	moved(p)
	p.routes.mu.Lock()
	p.routes.route.Paused = true
	p.routes.mu.Unlock()
	rec = p.do(t, host(8080, sandboxID), "/")
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "" || !strings.Contains(rec.Body.String(), "paused") {
		t.Fatalf("missed public preview of a pausing session = %d Retry-After %q: %s", rec.Code, rec.Header().Get("Retry-After"), rec.Body.String())
	}
}

func TestPublicPreviewNeverResumes(t *testing.T) {
	f := newFixture(t)
	paused(f)
	res := &fakeResumer{}
	f.h.Resumer = res
	rec := f.do(t, host(8080, sandboxID), "/")
	// Paused, not starting: no Retry-After, since retrying cannot resume it.
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "" || res.asks() != 0 ||
		!strings.Contains(rec.Body.String(), "/resume") {
		t.Fatalf("public = %d Retry-After %q, %d asks: %s", rec.Code, rec.Header().Get("Retry-After"), res.asks(), rec.Body.String())
	}
	// A session still starting is worth retrying.
	f.routes.mu.Lock()
	f.routes.route.Paused = false
	f.routes.mu.Unlock()
	g := newFixture(t)
	g.routes.mu.Lock()
	g.routes.route.NodeID, g.routes.route.InstanceID = "", ""
	g.routes.mu.Unlock()
	g.h.Resumer = res
	if rec := g.do(t, host(8080, sandboxID), "/"); rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("public starting = %d Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
}

func TestPreviewResumeRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		res    *fakeResumer
		status int
		retry  string
	}{
		"ended":          {res: &fakeResumer{err: sandboxpreview.ErrResumeGone}, status: http.StatusNotFound},
		"downgraded":     {res: &fakeResumer{err: sandboxpreview.ErrResumePlan}, status: http.StatusForbidden},
		"apid cannot":    {res: &fakeResumer{err: sandboxpreview.ErrResumeUnavailable}, status: http.StatusServiceUnavailable, retry: "1"},
		"still resuming": {res: &fakeResumer{pending: 1 << 20}, status: http.StatusServiceUnavailable, retry: "2"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			paused(f)
			// Each ask moves the clock 10 s, so a wait runs out after a few.
			tc.res.onAsk = func() { *f.now = f.now.Add(10 * time.Second) }
			f.h.Resumer = tc.res
			rec := f.do(t, host(3000, sandboxID), "/", "Authorization", "Bearer "+f.token(t, sandboxID, 3000))
			if rec.Code != tc.status || rec.Header().Get("Retry-After") != tc.retry {
				t.Fatalf("status = %d Retry-After %q, body %s", rec.Code, rec.Header().Get("Retry-After"), rec.Body)
			}
			if tc.status == http.StatusForbidden && !strings.Contains(rec.Body.String(), `"code":"`+api.CodeAgentLimit+`"`) {
				t.Fatalf("body %s", rec.Body)
			}
		})
	}
}

// The rate limit holds for a paused session too: requests past it get 429
// without waiting for a resume or asking apid.
func TestPausedPreviewIsRateLimitedBeforeResume(t *testing.T) {
	f := newFixture(t)
	paused(f)
	res := &fakeResumer{err: sandboxpreview.ErrResumeGone}
	f.h.Resumer = res
	tok := f.token(t, sandboxID, 3000)
	f.routes.mu.Lock()
	perSec := api.SandboxPreviewRequestsPerSec[f.routes.route.Plan.PlanIndex()]
	f.routes.mu.Unlock()
	limited := 0
	for range 2*perSec + 5 {
		if rec := f.do(t, host(3000, sandboxID), "/", "Authorization", "Bearer "+tok); rec.Code == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited == 0 || res.asks() > 2*perSec {
		t.Fatalf("%d limited, %d asks to apid for %d requests", limited, res.asks(), 2*perSec+5)
	}
}
