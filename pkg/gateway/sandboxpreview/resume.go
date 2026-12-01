package sandboxpreview

// Implicit resume for previews (ADR-20261122132055 amendment "implicit
// resume"): a request to a private port of a paused session, carrying that
// port's valid preview token, asks apid to resume the session, waits up to
// SandboxResumeWaitSec and is then proxied to the session's new VM. Public
// ports never resume a session: anyone can reach them, and a resumed VM is
// billed. Concurrent requests with one token share each ask.

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Resumer asks apid to resume a private preview's session; the gateway's
// apid Auth client implements it through gatewayd-internal's wiring.
type Resumer interface {
	// ResumeForPreview answers the session's state and, once it runs on a
	// VM, its placement. ErrResumeGone: the session ended or is closing.
	// ErrResumeUnavailable: apid cannot resume it. ErrResumePlan: the
	// account's plan has no persistent sessions.
	ResumeForPreview(ctx context.Context, previewToken string) (Placement, error)
}

// Placement is apid's answer: NodeID and InstanceID are empty until the
// session runs.
type Placement struct {
	State      string
	NodeID     string
	InstanceID string
}

var (
	// ErrResumeGone: the session no longer takes requests.
	ErrResumeGone = errors.New("sandboxpreview: the session no longer takes requests")
	// ErrResumeUnavailable: apid cannot resume the session.
	ErrResumeUnavailable = errors.New("sandboxpreview: the session cannot be resumed here")
	// ErrResumePlan: the account's plan has no persistent sessions.
	ErrResumePlan = errors.New("sandboxpreview: the account's plan has no persistent sessions")
)

const (
	// resumePoll is how often a waiting request asks apid again.
	resumePoll = 500 * time.Millisecond
	// resumeRetryAfterSec is the Retry-After of a request that waited out
	// SandboxResumeWaitSec.
	resumeRetryAfterSec = 2
)

// resume waits for a paused session to run on a VM and returns its route
// with the placement, or writes the answer and returns false.
func (h *Handler) resume(w http.ResponseWriter, r *http.Request, id, token string, route Route) (Route, bool) {
	deadline := h.now().Add(time.Duration(api.SandboxResumeWaitSec) * time.Second)
	// An ask is shared by the session's waiting requests, so one going away
	// does not cancel it (the apid client bounds it).
	askCtx := context.WithoutCancel(r.Context())
	for {
		// Keyed by token, not the session alone: one waiter's expired
		// token must not answer every other waiter "gone".
		v, err, _ := h.group.Do("resume:"+id+":"+token, func() (any, error) {
			return h.Resumer.ResumeForPreview(askCtx, token)
		})
		switch {
		case errors.Is(err, ErrResumeGone):
			http.NotFound(w, r)
			return route, false
		case errors.Is(err, ErrResumePlan):
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeAgentLimit, "Sandbox limit reached",
				"the account's plan has no persistent sandbox sessions; upgrade to resume this one").WithLimit(0, 1).WithDocs(api.PlansDocsURL))
			return route, false
		case err != nil:
			if !errors.Is(err, ErrResumeUnavailable) {
				h.log().Warn("sandbox preview: resume", "sandbox_id", id, "err", err)
			}
			w.Header().Set("Retry-After", "1")
			writeUnavailable(w, "the sandbox session is not running")
			return route, false
		}
		if p := v.(Placement); p.NodeID != "" && p.InstanceID != "" {
			// It runs again: the cached route must not keep answering the
			// session's public ports "paused".
			route.NodeID, route.InstanceID, route.Paused = p.NodeID, p.InstanceID, false
			h.placed(id, route)
			return route, true
		}
		if !h.now().Before(deadline) {
			w.Header().Set("Retry-After", strconv.Itoa(resumeRetryAfterSec))
			writeUnavailable(w, "the sandbox session is resuming; retry shortly")
			return route, false
		}
		select {
		case <-r.Context().Done():
			return route, false
		case <-time.After(resumePoll):
		}
	}
}

// placed caches a resumed session's route, so the next requests go to its
// new VM without waiting for the cached paused route to expire.
func (h *Handler) placed(id string, route Route) {
	h.mu.Lock()
	h.routes[id] = cachedRoute{route: route, found: true, expires: h.now().Add(RouteCacheTTL)}
	h.mu.Unlock()
}
