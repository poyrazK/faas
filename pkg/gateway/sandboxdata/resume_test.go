// adr: 20261122132055 §1 — implicit resume: a data-plane call whose token
// names no VM, or a VM that is gone, asks apid to resume the session, waits
// for it up to SandboxResumeWaitSec, runs on the session's new VM and hands
// back the fresh token; a session that ended stays 404, one still resuming
// at the deadline answers 503 with Retry-After, and an upload that met the
// old VM is not replayed.

package sandboxdata_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxdata"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
)

// fakeResumer answers "resuming" pending times, then fresh (or err).
type fakeResumer struct {
	mu      sync.Mutex
	pending int
	fresh   string
	err     error
	tokens  []string
}

func (r *fakeResumer) ResumeForCall(_ context.Context, token string) (sandboxdata.Resumed, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tokens = append(r.tokens, token)
	if r.err != nil {
		return sandboxdata.Resumed{}, r.err
	}
	if r.pending > 0 {
		r.pending--
		return sandboxdata.Resumed{State: "resuming"}, nil
	}
	return sandboxdata.Resumed{State: "ready", Token: r.fresh}, nil
}

// ResumeForFileLink answers like ResumeForCall, with the placement of the
// fresh token's claims (placed: node-a, vm-1).
func (r *fakeResumer) ResumeForFileLink(ctx context.Context, token string) (sandboxdata.Resumed, error) {
	res, err := r.ResumeForCall(ctx, token)
	if err == nil && res.Token != "" {
		res.Token, res.NodeID, res.InstanceID = "", "node-a", "vm-1"
	}
	return res, err
}

func (r *fakeResumer) asked() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.tokens...)
}

func withResumer(r sandboxdata.Resumer) func(*sandboxdata.Handler) {
	return func(h *sandboxdata.Handler) { h.Resumer = r }
}

func TestCallToAMovedSessionResumesIt(t *testing.T) {
	res := &fakeResumer{pending: 1}
	f := newFixture(t, withResumer(res))
	res.fresh = f.token(t, placed())
	stale := placed()
	stale.InstanceID = "vm-old" // the VM the session ran on before its pause
	old := f.token(t, stale)
	rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/exec", old, strings.NewReader(`{"cmd":"echo hi"}`))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "echo hi") {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get(api.SandboxTokenHeader); got != res.fresh {
		t.Fatalf("%s = %q, want the fresh token", api.SandboxTokenHeader, got)
	}
	if got := rec.Header().Get(api.SandboxTokenExpiresHeader); got != placed().ExpiresAt.UTC().Format(time.RFC3339) {
		t.Fatalf("%s = %q, want the fresh token's expiry", api.SandboxTokenExpiresHeader, got)
	}
	if asked := res.asked(); len(asked) != 2 || asked[0] != old {
		t.Fatalf("apid asked with %d tokens, first %q", len(asked), asked[0])
	}
}

// A session keeps its instance name and resumes on the node that holds its
// capture, so the fresh token names the placement the call just missed
// (prod 2026-12-23: such a call resumed its session and was answered 404).
func TestCallToASessionResumedInPlaceRuns(t *testing.T) {
	res := &fakeResumer{pending: 1}
	f := newFixture(t, withResumer(res))
	res.fresh = f.token(t, placed())
	f.vmmd.paused = 1
	rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/exec", f.token(t, placed()), strings.NewReader(`{"cmd":"echo hi"}`))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "echo hi") {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get(api.SandboxTokenHeader); got != res.fresh {
		t.Fatalf("%s = %q, want the fresh token", api.SandboxTokenHeader, got)
	}
}

func TestUnplacedCallWaitsForTheSession(t *testing.T) {
	res := &fakeResumer{pending: 2}
	f := newFixture(t, withResumer(res))
	res.fresh = f.token(t, placed())
	c := placed()
	c.NodeID, c.InstanceID = "", "" // read while paused or starting
	rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/exec", f.token(t, c), strings.NewReader(`{"cmd":"echo hi"}`))
	if rec.Code != http.StatusOK || rec.Header().Get(api.SandboxTokenHeader) != res.fresh {
		t.Fatalf("status = %d, header %q, body %s", rec.Code, rec.Header().Get(api.SandboxTokenHeader), rec.Body)
	}
}

func TestResumeRefusals(t *testing.T) {
	stale := placed()
	stale.InstanceID = "vm-old"
	for name, tc := range map[string]struct {
		res       *fakeResumer
		freshFrom *sandboxtoken.Claims
		status    int
		code      string
		retry     string
	}{
		"ended":       {res: &fakeResumer{err: sandboxdata.ErrResumeGone}, status: http.StatusNotFound, code: api.CodeSandboxNotFound},
		"apid cannot": {res: &fakeResumer{err: sandboxdata.ErrResumeUnavailable}, status: http.StatusNotFound, code: api.CodeSandboxNotFound},
		"downgraded":  {res: &fakeResumer{err: sandboxdata.ErrResumePlan}, status: http.StatusForbidden, code: api.CodeAgentLimit},
		// The call runs once more where the fresh token says and misses again.
		"same vm, still gone": {res: &fakeResumer{}, freshFrom: &stale, status: http.StatusNotFound, code: api.CodeSandboxNotFound},
		"still resuming":      {res: &fakeResumer{pending: 1 << 20}, status: http.StatusServiceUnavailable, code: api.CodeSandboxNotReady, retry: "2"},
	} {
		t.Run(name, func(t *testing.T) {
			var clock atomic.Int64
			f := newFixture(t, withResumer(tc.res), func(h *sandboxdata.Handler) {
				// Each read of the clock moves it 5 s, so a wait runs out
				// after a few polls.
				h.Now = func() time.Time { return testNow.Add(time.Duration(clock.Add(1)) * 5 * time.Second) }
			})
			if tc.freshFrom != nil {
				tc.res.fresh = f.token(t, *tc.freshFrom)
			}
			s := stale
			s.ExpiresAt = testNow.Add(time.Hour)
			rec := f.do(t, http.MethodGet, "/v1/sandboxes/sbx-1/files:stat?path=a", f.token(t, s), nil)
			if rec.Code != tc.status || problemCode(t, rec) != tc.code || rec.Header().Get("Retry-After") != tc.retry {
				t.Fatalf("status = %d, Retry-After %q, body %s", rec.Code, rec.Header().Get("Retry-After"), rec.Body)
			}
		})
	}
}

func TestUploadToAMovedSessionIsNotReplayed(t *testing.T) {
	res := &fakeResumer{}
	f := newFixture(t, withResumer(res))
	res.fresh = f.token(t, placed())
	stale := placed()
	stale.InstanceID = "vm-old"
	rec := f.do(t, http.MethodPut, "/v1/sandboxes/sbx-1/files?path=a.txt", f.token(t, stale), strings.NewReader("hello"))
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "0" ||
		rec.Header().Get(api.SandboxTokenHeader) != res.fresh {
		t.Fatalf("status = %d, headers %v, body %s", rec.Code, rec.Header(), rec.Body)
	}
	if _, ok := f.vmmd.files["a.txt"]; ok {
		t.Fatal("the upload was written")
	}
	// With the fresh token the upload lands.
	rec = f.do(t, http.MethodPut, "/v1/sandboxes/sbx-1/files?path=a.txt", res.fresh, strings.NewReader("hello"))
	if rec.Code/100 != 2 {
		t.Fatalf("retry with the fresh token: status = %d, body %s", rec.Code, rec.Body)
	}
}

// An upload whose old node could not be reached was never read, so it goes
// to the session's new VM instead of being refused.
func TestUploadToAnUnreachableNodeLandsAfterTheResume(t *testing.T) {
	res := &fakeResumer{}
	f := newFixture(t, withResumer(res))
	res.fresh = f.token(t, placed())
	gone := placed()
	gone.NodeID = "node-gone"
	rec := f.do(t, http.MethodPut, "/v1/sandboxes/sbx-1/files?path=b.txt", f.token(t, gone), strings.NewReader("hello"))
	if rec.Code/100 != 2 || rec.Header().Get(api.SandboxTokenHeader) != res.fresh {
		t.Fatalf("status = %d, headers %v, body %s", rec.Code, rec.Header(), rec.Body)
	}
	if got := string(f.vmmd.files["b.txt"]); got != "hello" {
		t.Fatalf("written %q", got)
	}
}

// Calls waiting on one paused session with one token share apid's answers:
// a burst costs apid about one ask per poll, not one per call.
func TestConcurrentCallsShareResumeAsks(t *testing.T) {
	res := &fakeResumer{pending: 2}
	f := newFixture(t, withResumer(res))
	res.fresh = f.token(t, placed())
	c := placed()
	c.NodeID, c.InstanceID = "", ""
	tok := f.token(t, c)
	const calls = 20
	var wg sync.WaitGroup
	codes := make(chan int, calls)
	for range calls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/exec", tok, strings.NewReader(`{"cmd":"echo hi"}`))
			codes <- rec.Code
		}()
	}
	wg.Wait()
	close(codes)
	for code := range codes {
		if code != http.StatusOK {
			t.Fatalf("a call answered %d", code)
		}
	}
	if asked := len(res.asked()); asked > 2*3 {
		t.Fatalf("apid asked %d times for %d calls, want about one ask per poll", asked, calls)
	}
}

// A call whose token names no VM yet keeps the retryable 409 when apid
// cannot answer (restarting, timing out): a 404 would make the clients give
// up on a live session.
func TestUnplacedCallWhenApidFailsIsNotReady(t *testing.T) {
	for name, err := range map[string]error{
		"apid down":   errors.New("rpc error: code = Unavailable"),
		"apid cannot": sandboxdata.ErrResumeUnavailable,
	} {
		res := &fakeResumer{err: err}
		f := newFixture(t, withResumer(res))
		c := placed()
		c.NodeID, c.InstanceID = "", ""
		rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/exec", f.token(t, c), strings.NewReader(`{"cmd":"echo hi"}`))
		if rec.Code != http.StatusConflict || problemCode(t, rec) != api.CodeSandboxNotReady || rec.Header().Get("Retry-After") == "" {
			t.Errorf("%s: status = %d, body %s", name, rec.Code, rec.Body)
		}
	}
	// An ended session is still gone.
	res := &fakeResumer{err: sandboxdata.ErrResumeGone}
	f := newFixture(t, withResumer(res))
	c := placed()
	c.NodeID, c.InstanceID = "", ""
	if rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/exec", f.token(t, c), strings.NewReader(`{"cmd":"echo hi"}`)); rec.Code != http.StatusNotFound {
		t.Fatalf("ended: status = %d", rec.Code)
	}
}

// adr: 20261116191801 amendment "headroom scales with RAM" — a command whose
// VM died under it may have run in part: it is never sent again, though the
// session could be resumed.
func TestCallCutByItsVMsEndIsNotReplayed(t *testing.T) {
	res := &fakeResumer{}
	f := newFixture(t, withResumer(res))
	res.fresh = f.token(t, placed())
	f.vmmd.dies = true
	rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/exec", f.token(t, placed()), strings.NewReader(`{"cmd":"./charge-card"}`))
	if rec.Code != http.StatusConflict || problemCode(t, rec) != api.CodeSandboxEnded || rec.Header().Get("Retry-After") != "" {
		t.Fatalf("status = %d, Retry-After %q, body %s", rec.Code, rec.Header().Get("Retry-After"), rec.Body)
	}
	f.vmmd.mu.Lock()
	defer f.vmmd.mu.Unlock()
	if len(f.vmmd.seen) != 1 || len(res.asked()) != 0 {
		t.Fatalf("the command ran %d times and apid was asked %d times, want once and never", len(f.vmmd.seen), len(res.asked()))
	}
}
