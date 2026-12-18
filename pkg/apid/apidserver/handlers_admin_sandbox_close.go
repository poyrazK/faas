package apidserver

import (
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// sandboxOperatorClosedMessage is the outcome message the account sees; the
// operator's note stays in the audit log.
const sandboxOperatorClosedMessage = "a Gregale operator closed this sandbox"

// closeAccountSandboxes is POST /v1/admin/accounts/{id}/sandbox-sessions/close:
// an operator closes every sandbox session of an account, paused ones
// included, so their stored bytes are freed (docs/runbooks/SandboxBeta.md).
// Queued sessions close at once; agentd closes the rest.
func (s *server) closeAccountSandboxes(w http.ResponseWriter, r *http.Request, operator state.Account) {
	targetID := r.PathValue("id")
	if _, err := uuid.Parse(targetID); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad account id", "expected UUID"))
		return
	}
	var req api.AccountSandboxCloseAction
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad JSON", err.Error()))
		return
	}
	if n := len(req.Note); n < 3 || n > 500 {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad note", "note must be 3..500 characters"))
		return
	}
	st := s.sandboxKeyGuard()
	if st == nil {
		api.WriteProblem(w, api.ErrCapacity("sandbox sessions are not configured on this apid"))
		return
	}
	if _, err := s.store.AccountByID(r.Context(), targetID); errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Account not found", "no account with that id"))
		return
	} else if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the account"))
		return
	}
	refs, err := st.CloseAccountSandboxes(r.Context(), targetID, agentstore.SandboxOutcomeOperatorClosed, sandboxOperatorClosedMessage)
	if err != nil {
		s.log.Warn("admin.sandbox_close", "account", targetID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not close the account's sandbox sessions"))
		return
	}
	closed := make([]string, 0, len(refs))
	for _, ref := range refs {
		closed = append(closed, ref.ID)
		s.audit.Emit(r.Context(), "sandbox.closed", &ref.AccountID, map[string]any{
			"sandbox_id": ref.ID, "reason": agentstore.SandboxOutcomeOperatorClosed,
			"actor": operator.ID, "actor_email": operator.Email, "note": logsanitize.Field(req.Note),
		})
	}
	s.log.Warn("operator closed account sandbox sessions", "account", targetID, "count", len(closed), "actor", operator.ID)
	writeJSON(w, http.StatusOK, api.AccountSandboxCloseResponse{AccountID: targetID, Closed: closed})
}
