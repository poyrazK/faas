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
	rows, problem := s.firstGitPreviewRows(r, acct)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	out := api.FirstGitPreviewList{Items: []api.FirstGitPreview{}}
	for _, row := range rows {
		out.Items = append(out.Items, row.receipt)
	}
	writeJSON(w, http.StatusOK, out)
}

// firstGitPreviewRow is one retained review with the time it last moved: the
// plan, or the accepted deployment.
type firstGitPreviewRow struct {
	receipt api.FirstGitPreview
	updated time.Time
}

func (s *server) firstGitPreviewRows(r *http.Request, acct state.Account) ([]firstGitPreviewRow, *api.Problem) {
	store, ok := s.store.(state.FirstGitReviewStore)
	key := hostHMACKeyBytes()
	if !ok || len(key) == 0 {
		return nil, api.ErrCapacity("first preview reviews unavailable")
	}
	ids, err := store.ListFirstGitReviews(r.Context(), acct.ID)
	if err != nil {
		return nil, api.ErrCapacity("could not list first preview reviews")
	}
	var rows []firstGitPreviewRow
	now := time.Now()
	for _, id := range ids {
		p, problem := decodeFirstGitPreview(id, key, acct)
		if problem != nil || p.receiptExpired(now) {
			continue
		}
		app, dep, problem := s.acceptedFirstGitPreview(r, acct, p)
		if problem != nil {
			// A review this caller can no longer use is skipped; only a
			// server-side failure fails the whole list.
			if problem.Status < http.StatusInternalServerError {
				continue
			}
			return nil, problem
		}
		row := p.Receipt
		updated := row.ReviewExpires.Add(-api.FirstGitPreviewReviewTTL)
		if dep.ID != "" {
			row = s.firstGitDeploymentReceipt(p, app, dep)
			updated = dep.CreatedAt
		} else if !now.Before(*row.ReviewExpires) {
			continue
		}
		if dep.ID != "" {
			s.firstGitRecoveryActions(r, acct, p, &row)
		}
		rows = append(rows, firstGitPreviewRow{receipt: row, updated: updated})
	}
	return rows, nil
}
