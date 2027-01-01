package sandboxes

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// AccountRunStore lists runs across an account's sessions.
type AccountRunStore interface {
	ListAccountSandboxRuns(ctx context.Context, accountID string, f agentstore.SandboxRunFilter) ([]agentstore.SandboxDesktopRun, error)
}

const accountRunPageDefault = 50

var runStates = map[string]bool{api.SandboxDesktopRunQueued: true, api.SandboxDesktopRunThinking: true, api.SandboxDesktopRunActing: true,
	api.SandboxDesktopRunWaitingForPerson: true, api.SandboxDesktopRunSucceeded: true, api.SandboxDesktopRunFailed: true,
	api.SandboxDesktopRunCancelled: true}

// ListAll handles GET /v1/browser-runs and GET /v1/desktop-runs: the
// account's runs of the kind in every session, including runs started on a
// session that was already open. Like a batch's reads, it works while the
// kind is switched off.
func (k RunKind) ListAll(h *Handler, w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	store, ok := h.Store.(AccountRunStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity(k.noun+" are unavailable on this control-plane host"))
		return
	}
	q := r.URL.Query()
	limit := accountRunPageDefault
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > api.SandboxRunListPageMax {
			api.WriteProblem(w, api.ErrValidation("limit must be between 1 and "+strconv.Itoa(api.SandboxRunListPageMax)))
			return
		}
		limit = n
	}
	f := agentstore.SandboxRunFilter{Browser: k.id == agentstore.RunKindBrowser, State: q.Get("state"), Before: q.Get("before"),
		AppRead: CanAccessLinkedApp(r, acct), Limit: limit + 1}
	if f.State != "" && !runStates[f.State] {
		api.WriteProblem(w, api.ErrValidation("state is not a run state"))
		return
	}
	runs, err := store.ListAccountSandboxRuns(r.Context(), acct.ID, f)
	if errors.Is(err, agentstore.ErrSandboxRunCursor) {
		api.WriteProblem(w, api.ErrValidation("before must be the next_before of an earlier page"))
		return
	}
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.run.list", err))
		return
	}
	out := api.SandboxRunList{Runs: make([]api.SandboxDesktopRun, 0, min(len(runs), limit))}
	for i, run := range runs {
		if i == limit {
			out.NextBefore = runs[i-1].Cursor()
			break
		}
		run.Answer, run.Data, run.Schema = nil, nil, nil // Up to 200 KB a run.
		out.Runs = append(out.Runs, RunView(run, nil))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}
