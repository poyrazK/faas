package projectapps

// adr: 20261219113705 — slice 3, compose adoption.

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

// Stable problem codes for `deploy --project` adoption.
const (
	// CodeAdoptionRequired: a new service's name is held by one of the
	// caller's standalone apps and the deploy did not ask to adopt it.
	CodeAdoptionRequired = "project_app_adoption_required"
	// CodeAdoptionUnsupported: adoption was asked for in a deploy that
	// cannot move apps yet (an atomic release or a non-production
	// environment).
	CodeAdoptionUnsupported = "project_app_adoption_unsupported"
)

// Adoptable reports whether app is a standalone app of the deploying owner
// (account and organization, as the project gets them) that
// `deploy --project --adopt` may move into a project: the same apps
// `project add-app` moves (state.movableIntoProject). Any other app keeps the
// old allocation, a suffixed name.
func Adoptable(app state.App, accountID, orgID string) bool {
	return app.AccountID == accountID && app.OrgID == orgID && app.ProjectID == "" && app.Status != state.AppDeleted &&
		app.PreviewOfSlug == "" && app.Type != state.AppTypeFunction
}

// Adoption is one compose service that takes over a standalone app of the
// same name.
type Adoption struct {
	Service string
	App     state.App
}

// Adoptions resolves which selected services a project deploy maps onto the
// caller's standalone apps. A service qualifies when it has no app name yet
// (no existing member, explicit slug or prefix), is not a function, and its
// bare name is an adoptable app's slug. With adopt it is named after that
// app in slugs; without, it is returned in refused and the caller fails the
// plan rather than giving the service a suffixed name. Afterwards every
// selected service whose resolved slug is its own name and an adoptable app's
// slug is an adoption, which also covers an apply whose plan token already
// carries the names.
func Adoptions(workloads []reposcan.Workload, apps []state.App, accountID, orgID string, slugs map[string]string,
	selected func(reposcan.Workload) bool, adopt bool) (adoptions []Adoption, refused []string) {
	bySlug := make(map[string]state.App, len(apps))
	for _, app := range apps {
		if Adoptable(app, accountID, orgID) {
			bySlug[app.Slug] = app
		}
	}
	for _, w := range workloads {
		if !selected(w) || w.Function != nil {
			continue
		}
		if _, named := slugs[w.Name]; named || w.AppSlug != "" || w.SlugPrefix != "" {
			continue
		}
		if _, held := bySlug[w.Name]; !held {
			continue
		}
		if !adopt {
			refused = append(refused, w.Name)
			continue
		}
		slugs[w.Name] = w.Name
	}
	if !adopt {
		return nil, refused
	}
	for _, w := range workloads {
		if !selected(w) || w.Function != nil || slugs[w.Name] != w.Name {
			continue
		}
		if app, held := bySlug[w.Name]; held {
			adoptions = append(adoptions, Adoption{Service: w.Name, App: app})
		}
	}
	return adoptions, nil
}

// AdoptionRequiredProblem refuses a deploy whose new services' names are
// held by the caller's standalone apps: taking a suffixed name would leave
// the standalone app outside the project, and adopting it moves it in, so
// the owner chooses.
func AdoptionRequiredProblem(project string, services []string) *api.Problem {
	services = slices.Sorted(slices.Values(services))
	p := api.NewProblem(http.StatusConflict, CodeAdoptionRequired, "Service names are held by standalone apps",
		fmt.Sprintf("your standalone apps %s have the names of services in this deploy; deploy with --adopt to move them into project %s (they keep their URLs, domains, secrets and history), or rename the services",
			strings.Join(services, ", "), project))
	p.FixCommands = []string{"gregale deploy --project --adopt"}
	return p
}

// AdoptionUnsupportedProblem refuses adoption in a deploy that cannot move
// apps yet.
func AdoptionUnsupportedProblem(services []string, reason string) *api.Problem {
	return api.NewProblem(http.StatusConflict, CodeAdoptionUnsupported, "Apps cannot be adopted in this deploy",
		fmt.Sprintf("this deploy would adopt your standalone apps %s; %s", strings.Join(services, ", "), reason))
}

// AdoptedApps returns the adoptions' apps.
func AdoptedApps(adoptions []Adoption) []state.App {
	out := make([]state.App, 0, len(adoptions))
	for _, a := range adoptions {
		out = append(out, a.App)
	}
	return out
}

// AdoptedServices names the adoptions' services.
func AdoptedServices(adoptions []Adoption) []string {
	out := make([]string, 0, len(adoptions))
	for _, a := range adoptions {
		out = append(out, a.Service)
	}
	return out
}
