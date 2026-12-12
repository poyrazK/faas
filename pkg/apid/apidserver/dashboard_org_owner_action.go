package apidserver

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/httpsec"
)

// orgOwnerActionData is what the confirm page needs. It carries no
// authority: the page calls the organization routes with the browser
// session, and those check the owner role, step-up and recent sign-in.
type orgOwnerActionData struct {
	Slug   string `json:"slug"`
	Action string `json:"action"`
	To     string `json:"to,omitempty"`
	// Kind, Name and From describe a move into Slug (ADR-20261129140000).
	Kind string `json:"kind,omitempty"`
	Name string `json:"name,omitempty"`
	From string `json:"from,omitempty"`
}

// dashboardOrgTransfer and dashboardOrgDelete render the confirm page the
// CLI hands transferring ownership and deleting an organization to
// (ADR-20261128150000): both need a signed-in browser, which the CLI's key
// is not.
//
// Mounted at GET /dashboard/orgs/{slug}/transfer?to=ACCOUNT_ID and
// GET /dashboard/orgs/{slug}/delete.
func (s *server) dashboardOrgTransfer(w http.ResponseWriter, r *http.Request) {
	to := r.URL.Query().Get("to")
	if _, err := uuid.Parse(to); err != nil {
		writeDashboardBadRequest(w, r, "to must be the new owner's account ID; list them with gregale org members list --org "+r.PathValue("slug"))
		return
	}
	s.renderOrgOwnerAction(w, r, "Transfer organization ownership", orgOwnerActionData{Action: "transfer", To: to})
}

func (s *server) dashboardOrgDelete(w http.ResponseWriter, r *http.Request) {
	s.renderOrgOwnerAction(w, r, "Delete organization", orgOwnerActionData{Action: "delete"})
}

// dashboardOrgConvert renders the confirm page the CLI hands converting an
// organization to a personal account to (ADR-20261204061753). The page runs
// the conversion as a dry run first and lists what would move.
//
// Mounted at GET /dashboard/orgs/{slug}/convert.
func (s *server) dashboardOrgConvert(w http.ResponseWriter, r *http.Request) {
	s.renderOrgOwnerAction(w, r, "Convert to a personal account", orgOwnerActionData{Action: "convert"})
}

// dashboardOrgMove renders the confirm page the CLI hands moving a project
// or a standalone app into an organization to (ADR-20261129140000). The page
// runs the move as a dry run first and lists what would move.
//
// Mounted at GET /dashboard/orgs/{slug}/move?kind=project|app&name=NAME[&from=ORG].
func (s *server) dashboardOrgMove(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	data := orgOwnerActionData{Action: "move", Kind: q.Get("kind"), Name: q.Get("name"), From: q.Get("from")}
	if data.Kind != api.OrgMoveKindProject && data.Kind != api.OrgMoveKindApp {
		writeDashboardBadRequest(w, r, `kind must be "project" or "app"`)
		return
	}
	// The move route checks the name; the page only carries it.
	if data.Name == "" || len(data.Name) > 100 || (data.From != "" && api.ValidateOrgSlug(data.From) != "") {
		writeDashboardBadRequest(w, r, "name must be the project or app slug, and from an organization slug")
		return
	}
	s.renderOrgOwnerAction(w, r, "Move "+data.Kind+" "+data.Name, data)
}

func (s *server) renderOrgOwnerAction(w http.ResponseWriter, r *http.Request, title string, data orgOwnerActionData) {
	acct, ok := AccountFrom(r.Context())
	if !ok {
		writeDashboardUnauthorized(w, r)
		return
	}
	data.Slug = r.PathValue("slug")
	if api.ValidateOrgSlug(data.Slug) != "" {
		writeDashboardBadRequest(w, r, "the organization slug is not valid")
		return
	}
	page := dashboard.Page{Title: title, Body: "org_owner_action", Account: acctViewFrom(acct), Data: data}
	if err := dashboard.Render(w, s.log, httpsec.NonceFromContext(r.Context()), page); err != nil {
		renderProblem(w, s.log, err)
	}
}
