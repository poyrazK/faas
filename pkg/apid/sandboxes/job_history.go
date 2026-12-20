package sandboxes

import (
	"net/http"
	"net/url"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

func (h *Handler) JobDefinitionHistory(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store := h.definitions(w)
	if store == nil {
		return
	}
	name := r.PathValue("name")
	var opts api.SandboxJobDefinitionHistoryOptions
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid definition history query"))
		return
	}
	for key, values := range q {
		if key != "limit" && key != "before_revision" {
			api.WriteProblem(w, api.ErrValidation("history accepts only limit and before_revision"))
			return
		}
		n, err := strconv.Atoi(values[0])
		if err != nil || len(values) != 1 || n < 1 {
			api.WriteProblem(w, api.ErrValidation(key+" must be a single positive integer"))
			return
		}
		if key == "limit" {
			opts.Limit = n
		} else {
			opts.BeforeRevision = n
		}
	}
	if prob := opts.Validate(name); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	history, err := store.SandboxJobDefinitionHistory(r.Context(), acct.ID, name, opts)
	if err != nil {
		h.definitionError(w, acct, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, history)
}
