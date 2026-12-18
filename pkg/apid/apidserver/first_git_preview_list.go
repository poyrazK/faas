package apidserver

import (
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Discovery never contacts GitHub or wakes an app. Re-read status on the
// selected operation to refresh configuration, head and response evidence.
func (s *server) listFirstGitPreviews(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	store, ok := s.store.(state.FirstGitReviewStore)
	key := hostHMACKeyBytes()
	if !ok || len(key) == 0 {
		api.WriteProblem(w, api.ErrCapacity("first preview reviews unavailable"))
		return
	}
	ids, err := store.ListFirstGitReviews(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list first preview reviews"))
		return
	}
	out := api.FirstGitPreviewList{Items: []api.FirstGitPreview{}}
	now := time.Now()
	for _, id := range ids {
		p, problem := decodeFirstGitPreview(id, key, acct)
		if problem != nil || p.receiptExpired(now) {
			continue
		}
		app, dep, problem := s.acceptedFirstGitPreview(r, acct, p)
		if problem != nil {
			if problem.Status == http.StatusForbidden || problem.Status == http.StatusConflict || problem.Status == http.StatusNotFound {
				continue
			}
			api.WriteProblem(w, problem)
			return
		}
		row := p.Receipt
		if dep.ID != "" {
			row = s.firstGitDeploymentReceipt(p, app, dep)
		} else if !now.Before(*row.ReviewExpires) {
			continue
		}
		if dep.ID != "" {
			if problem := s.firstGitRecoveryActions(r, acct, p, &row); problem != nil {
				api.WriteProblem(w, problem)
				return
			}
		}
		out.Items = append(out.Items, row)
	}
	writeJSON(w, http.StatusOK, out)
}
