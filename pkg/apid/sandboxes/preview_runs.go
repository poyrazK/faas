package sandboxes

// Browser runs that test pull request previews (ADR-20270101160000). apid's
// worker starts one as the account; agentd closes its session when it ends.

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/desktoprun"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// PreviewRun is what a preview test needs of its browser run.
type PreviewRun struct {
	State, HelpReason, ErrorDetail string
	// Data is the agent's report once the run succeeded.
	Data json.RawMessage
	// Shots are the actions that kept the agent's screenshots, in order.
	Shots []int
}

// PreviewRunsReady says whether this host can start browser runs.
func (h *Handler) PreviewRunsReady() bool {
	if h == nil || h.Store == nil || h.Files == nil || !h.Browser || !h.WebNetwork || !h.BrowserRuns {
		return false
	}
	_, ok := h.Store.(RunStore)
	return ok
}

// PreviewRunRefusal says why acct cannot start body, which holds no secret
// yet, or nil.
func (h *Handler) PreviewRunRefusal(ctx context.Context, acct state.Account, body api.SandboxBrowserRunRequest) *api.Problem {
	store, ok := h.Store.(RunStore)
	if !ok {
		return api.ErrSandboxBrowserRunUnavailable()
	}
	return h.runRequestRefusal(ctx, store, acct, agentstore.Sandbox{Browser: true}, &body.SandboxDesktopRunRequest)
}

// StartPreviewRun opens a browser session and its run as acct. retry says
// that a refusal passes, such as when the account has no place for a run.
func (h *Handler) StartPreviewRun(ctx context.Context, acct state.Account, body api.SandboxBrowserRunRequest) (sandboxID, runID string, retry bool, p *api.Problem) {
	store, ok := h.Store.(RunStore)
	if !ok || !h.PreviewRunsReady() {
		return "", "", true, api.ErrSandboxBrowserRunUnavailable()
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/v1/browser-runs", nil)
	if err != nil {
		return "", "", true, api.ErrCapacity("the browser run could not be started")
	}
	sb, id, retry, p := h.startBrowserRun(r, store, acct, body, nil)
	return sb.ID, id, retry, p
}

// PreviewRun reads a run and, once it succeeded, its report and screenshots.
func (h *Handler) PreviewRun(ctx context.Context, acct state.Account, sandboxID, runID string) (PreviewRun, error) {
	store, ok := h.Store.(RunStore)
	if !ok {
		return PreviewRun{}, agentstore.ErrNotFound
	}
	run, err := store.GetSandboxDesktopRun(ctx, acct.ID, sandboxID, runID)
	if err != nil {
		return PreviewRun{}, err
	}
	out := PreviewRun{State: run.State, HelpReason: run.HelpReason, ErrorDetail: run.ErrorDetail, Data: run.Data}
	if run.State != api.SandboxDesktopRunSucceeded {
		return out, nil
	}
	steps, err := store.SandboxDesktopRunSteps(ctx, runID)
	if err != nil {
		return PreviewRun{}, err
	}
	for _, step := range steps {
		for _, res := range step.Results {
			if res.Member == desktoprun.ToolScreenshot && res.ShotSeq > 0 && !res.IsError {
				out.Shots = append(out.Shots, res.ShotSeq)
			}
		}
	}
	return out, nil
}

// CancelPreviewRun ends a run; agentd then closes its session.
func (h *Handler) CancelPreviewRun(ctx context.Context, acct state.Account, sandboxID, runID string) error {
	store, ok := h.Store.(RunStore)
	if !ok {
		return agentstore.ErrNotFound
	}
	_, err := store.CancelSandboxDesktopRun(ctx, acct.ID, sandboxID, runID)
	return err
}
