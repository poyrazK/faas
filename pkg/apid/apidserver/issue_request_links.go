package apidserver

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

// issueRequestLinkLookups bounds how many occurrences of one issue detail
// are resolved through the request debugger's lookup. That lookup may ask
// every gateway (up to api.RequestJournalNodeLookupTimeout each), so only
// the newest occurrences are linked this way.
const issueRequestLinkLookups = 3

// linkIssueDebugRequests links occurrences that carry a request ID but no
// request-debugger link. The store only reads the control-plane request-ID
// journal; a cell that keeps the journal on its gateways
// (local_request_id_journal) left every request-ID-only exception unlinked
// (Issues prod hunt r124). The debugger's own resolution reads both, and the
// link is kept only when the request ran on the occurrence's deployment.
func (s *server) linkIssueDebugRequests(ctx context.Context, accountID, appID string, detail *api.IssueDetail) {
	looked := 0
	for i := range detail.Events {
		if looked == issueRequestLinkLookups {
			return
		}
		e := &detail.Events[i]
		if e.DebugRequestID != "" || e.RequestID == "" {
			continue
		}
		looked++
		res, err := s.resolveDebugRequest(ctx, accountID, appID, e.RequestID,
			e.OccurredAt.Add(-api.IssueMaxClockSkew), e.OccurredAt.Add(api.IssueMaxClockSkew), e.OccurredAt.Add(api.IssueMaxClockSkew))
		if err != nil || !res.found || !res.row.ID.Valid {
			continue
		}
		if e.DeploymentID != "" && uuidFromPg(res.row.DeploymentID) != e.DeploymentID {
			continue
		}
		if e.TraceID != "" && res.row.TraceID.Valid && res.row.TraceID.String != e.TraceID {
			continue
		}
		e.DebugRequestID = uuidFromPg(res.row.ID)
	}
}
