package sandboxdata

// Implicit resume (ADR-20261122132055 §1): a call whose token no longer
// reaches a VM, because the session paused, or moved on resume or drain, or
// was read before it booted, asks apid for the session. apid resumes a
// paused session and, once it runs, signs a fresh token naming its VM; the
// call then runs there, and the answer carries the token in
// api.SandboxTokenHeader for the caller's next calls. The call waits up to
// SandboxResumeWaitSec, then answers 503 with Retry-After.

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
)

// Resumer asks apid to resume a call's session; apidgrpc's Auth client
// implements it through the gateway's wiring.
type Resumer interface {
	// ResumeForCall answers the session's state and, once it runs on a VM,
	// a fresh token. ErrResumeGone: the session ended or is closing.
	// ErrResumeUnavailable: apid cannot resume it (persistent sessions
	// off, or an apid from before implicit resume). ErrResumePlan: the
	// account's plan has no persistent sessions.
	ResumeForCall(ctx context.Context, token string) (Resumed, error)
	// ResumeForFileLink answers where a file link's session runs (NodeID
	// and InstanceID, once it runs), resuming a paused one; errors as
	// ResumeForCall.
	ResumeForFileLink(ctx context.Context, fileToken string) (Resumed, error)
}

// Resumed is apid's answer: a fresh session token for a call, or the
// placement for a file link.
type Resumed struct {
	State      string
	Token      string
	NodeID     string
	InstanceID string
}

var (
	// ErrResumeGone: the session no longer takes calls.
	ErrResumeGone = errors.New("sandboxdata: the session no longer takes calls")
	// ErrResumeUnavailable: apid cannot resume the session.
	ErrResumeUnavailable = errors.New("sandboxdata: the session cannot be resumed here")
	// ErrResumePlan: the account's plan has no persistent sessions (a
	// downgrade); the session stays paused until an upgrade.
	ErrResumePlan = errors.New("sandboxdata: the account's plan has no persistent sessions")
)

const (
	// resumePoll is how often a waiting call asks apid again.
	resumePoll = 500 * time.Millisecond
	// resumeRetryAfterSec is the Retry-After of a call that waited out
	// SandboxResumeWaitSec.
	resumeRetryAfterSec = 2
)

// callState is one request's token, kept so a call can resume its session
// and later calls of the same request use the fresh token. link is a file
// link's token, which asks apid for the placement instead.
type callState struct {
	w      http.ResponseWriter
	token  string
	link   string
	claims *sandboxtoken.Claims
	// answered: a VM already answered one of the request's calls, so the
	// handler may have started its response, and a fresh token set on it
	// now would never reach the client.
	answered bool
	// cancel ends the request's context; admitted, cleanups: the request's
	// traffic security enrollment (Handler.admit).
	cancel   context.CancelCauseFunc
	admitted bool
	cleanups []func()
	// noResume: the route never resumes a paused session
	// (ADR-20261214155209 §2), though it is admitted like any call.
	noResume bool
}

type callStateKey struct{}

// withCallState gives each request a callState.
func withCallState(next http.HandlerFunc) http.HandlerFunc { return callStateRoute(next, false) }

// withAdmittedCallState gives each request a callState that is admitted
// like any call but never resumes the session.
func withAdmittedCallState(next http.HandlerFunc) http.HandlerFunc { return callStateRoute(next, true) }

func callStateRoute(next http.HandlerFunc, noResume bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancelCause(r.Context())
		st := &callState{w: w, cancel: cancel, noResume: noResume}
		defer func() {
			for i := len(st.cleanups) - 1; i >= 0; i-- {
				st.cleanups[i]()
			}
			cancel(nil)
		}()
		next(w, r.WithContext(context.WithValue(ctx, callStateKey{}, st)))
	}
}

func callStateFrom(ctx context.Context) *callState {
	st, _ := ctx.Value(callStateKey{}).(*callState)
	return st
}

// canResume reports whether a call that missed its VM may ask apid: not
// once an earlier call of the request was answered, since the resumed
// session's token could no longer be sent back.
func (h *Handler) canResume(st *callState) bool {
	return h.Resumer != nil && st != nil && !st.noResume && !st.answered && (st.token != "" || st.link != "")
}

// markAnswered records that a VM answered one of the request's calls.
func markAnswered(st *callState) {
	if st != nil {
		st.answered = true
	}
}

// resume waits for the call's session to run again and returns its claims
// (the placement old named, when it resumed in place), or the problem to
// answer. missed is the problem the
// call met (nil when the token named no VM at all: then apid failing to
// answer is the retryable 409 sandbox_not_ready such a call always got, not
// a 404 that would make a client give up on a live session).
func (h *Handler) resume(ctx context.Context, st *callState, old sandboxtoken.Claims, missed *api.Problem) (sandboxtoken.Claims, *api.Problem) {
	unplaced := missed == nil
	if missed == nil {
		missed = api.NewProblem(http.StatusNotFound, api.CodeSandboxNotFound, "Sandbox not found", "the session has ended or does not run here")
	}
	deadline := h.now().Add(time.Duration(api.SandboxResumeWaitSec) * time.Second)
	for {
		res, err := h.ask(ctx, st)
		switch {
		case errors.Is(err, ErrResumeGone):
			return sandboxtoken.Claims{}, api.NewProblem(http.StatusNotFound, api.CodeSandboxNotFound, "Sandbox not found",
				"the session has ended or does not run here")
		case errors.Is(err, ErrResumePlan):
			// As POST /resume answers it (ADR-20261122132055 amendment).
			return sandboxtoken.Claims{}, api.NewProblem(http.StatusForbidden, api.CodeAgentLimit, "Sandbox limit reached",
				"the account's plan has no persistent sandbox sessions; upgrade to resume this one").WithLimit(0, 1).WithDocs(api.PlansDocsURL)
		case err != nil:
			if !errors.Is(err, ErrResumeUnavailable) && h.Log != nil {
				h.Log.Warn("sandboxdata: resume for a call", "sandbox_id", old.SandboxID, "err", err)
			}
			if unplaced && st.link != "" {
				// A link's holder has no session token to read again: the
				// link itself is what to retry.
				st.w.Header().Set("Retry-After", "1")
				return sandboxtoken.Claims{}, api.NewProblem(http.StatusServiceUnavailable, api.CodeSandboxNotReady, "Sandbox not ready",
					"the session is not running yet; retry the link shortly")
			}
			if unplaced {
				st.w.Header().Set("Retry-After", "1")
				return sandboxtoken.Claims{}, api.NewProblem(http.StatusConflict, api.CodeSandboxNotReady, "Sandbox not ready",
					"the session is still starting; read it again for a token that reaches its VM")
			}
			return sandboxtoken.Claims{}, missed
		}
		if st.link != "" && res.NodeID != "" && res.InstanceID != "" {
			// The same placement is a session resumed in place as often
			// as one that never left (see the token case below).
			c := old
			c.NodeID, c.InstanceID = res.NodeID, res.InstanceID
			st.claims = &c
			return c, nil
		}
		if st.link == "" && res.Token != "" {
			c, err := h.Tokens.Verify(res.Token, h.now())
			if err != nil || !c.Placed() || c.SandboxID != old.SandboxID {
				return sandboxtoken.Claims{}, missed
			}
			// A fresh token naming the placement the call just missed is
			// not "no move": a session keeps its instance name for life and
			// resumes on the node that holds its capture, so a resume in
			// place looks exactly like this (prod 2026-12-23: every such
			// call resumed its session and was answered 404). The caller
			// runs the call there once more; a second miss keeps the
			// original answer.
			st.token, st.claims = res.Token, &c
			st.w.Header().Set(api.SandboxTokenHeader, res.Token)
			st.w.Header().Set(api.SandboxTokenExpiresHeader, c.ExpiresAt.UTC().Format(time.RFC3339))
			return c, nil
		}
		if !h.now().Before(deadline) {
			st.w.Header().Set("Retry-After", strconv.Itoa(resumeRetryAfterSec))
			return sandboxtoken.Claims{}, api.NewProblem(http.StatusServiceUnavailable, api.CodeSandboxNotReady, "Sandbox resuming",
				"the session is "+res.State+"; retry the call shortly")
		}
		select {
		case <-ctx.Done():
			return sandboxtoken.Claims{}, api.NewProblem(http.StatusGatewayTimeout, api.CodeInternal, "Sandbox call interrupted",
				"the call ended before the session resumed")
		case <-time.After(resumePoll):
		}
	}
}

const (
	// resumeAskShare is how long one answer from apid serves every call
	// waiting on the same credential, so calls polling out of step share
	// it instead of each asking apid.
	resumeAskShare = resumePoll / 2
	// resumeAskTimeout bounds one shared ask, which outlives the caller
	// that started it.
	resumeAskTimeout = 10 * time.Second
)

// resumeAsks coalesces the asks of calls waiting on one session: calls with
// the same token (or file link) share one in-flight ask and its answer for
// resumeAskShare, so a burst of calls to a paused session costs apid one
// ask per poll, as previews' resumes do. Keyed by the credential, never the
// session ID alone, so a call only ever gets an answer its own token earns.
type resumeAsks struct {
	group singleflight.Group
	mu    sync.Mutex
	last  map[string]askAnswer
}

type askAnswer struct {
	res Resumed
	err error
	at  time.Time
}

func (h *Handler) ask(ctx context.Context, st *callState) (Resumed, error) {
	key := "call:" + st.token
	if st.link != "" {
		key = "link:" + st.link
	}
	// The share window is wall-clock time, not h.now(): it paces asks to
	// apid, while h.now() is the clock tokens and deadlines are read on.
	a := &h.resumes
	now := time.Now()
	a.mu.Lock()
	if got, ok := a.last[key]; ok && now.Sub(got.at) < resumeAskShare {
		a.mu.Unlock()
		return got.res, got.err
	}
	a.mu.Unlock()
	v, _, _ := a.group.Do(key, func() (any, error) {
		askCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), resumeAskTimeout)
		defer cancel()
		var ans askAnswer
		if st.link != "" {
			ans.res, ans.err = h.Resumer.ResumeForFileLink(askCtx, st.link)
		} else {
			ans.res, ans.err = h.Resumer.ResumeForCall(askCtx, st.token)
		}
		ans.at = time.Now()
		a.mu.Lock()
		if a.last == nil {
			a.last = map[string]askAnswer{}
		}
		for k, old := range a.last {
			if ans.at.Sub(old.at) >= resumeAskShare {
				delete(a.last, k)
			}
		}
		a.last[key] = ans
		a.mu.Unlock()
		return ans, nil
	})
	ans := v.(askAnswer)
	return ans.res, ans.err
}
