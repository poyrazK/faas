package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/httpsec"
)

func (s *server) dashboardPreviewRequestEvidence(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	actor, ok := AccountFrom(r.Context())
	if !ok {
		writeDashboardUnauthorized(w, r)
		return
	}
	evidence, problem := s.previewRequestEvidenceByLink(r, actor, api.PreviewRequestURLLookup{
		URL: "https://" + s.platformHost() + r.URL.RequestURI(),
	})
	if problem != nil {
		api.WriteProblemForRequest(w, r, problem)
		return
	}
	page := dashboard.Page{Title: "Preview request evidence", Body: "preview_request_evidence",
		Account: dashboardAccountView(actor, 0), Data: evidence}
	if err := dashboard.Render(w, s.log, httpsec.NonceFromContext(r.Context()), page); err != nil {
		renderProblem(w, s.log, err)
	}
}
