package apichange

import (
	"cmp"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// AddCallers counts the observed calls of each changed route. Observed routes
// hold real paths or the gateway's own templates, so one route of the document
// may match several.
func AddCallers(out *api.APIChanges, record state.APIChangeRecord, observed []state.APIRouteCalls) {
	for i := range out.Changes {
		change := &out.Changes[i]
		if change.Path == "" {
			continue
		}
		change.Callers = routeCallers(*change, record, observed)
	}
}

func routeCallers(change api.APIChange, record state.APIChangeRecord, observed []state.APIRouteCalls) *api.APIRouteCallers {
	out := &api.APIRouteCallers{}
	customers := map[string]*api.APICaller{}
	for _, calls := range observed {
		method, path, ok := strings.Cut(calls.Route, " ")
		if !ok || change.Method != "" && !strings.EqualFold(method, change.Method) || !matches(change.Path, path, record) {
			continue
		}
		out.Requests += calls.Requests
		if at := calls.LastCalledAt; out.LastCalledAt == nil || at.After(*out.LastCalledAt) {
			out.LastCalledAt = &at
		}
		if calls.ConsumerID == "" && calls.PlatformTenantID == "" {
			out.AnonymousRequests += calls.Requests
			continue
		}
		key := calls.ConsumerID + "/" + calls.PlatformTenantID
		caller := customers[key]
		if caller == nil {
			caller = &api.APICaller{ConsumerID: calls.ConsumerID, PlatformTenantID: calls.PlatformTenantID, Name: calls.Name}
			customers[key] = caller
		}
		caller.Requests += calls.Requests
		if calls.LastCalledAt.After(caller.LastCalledAt) {
			caller.LastCalledAt = calls.LastCalledAt
		}
	}
	out.Customers = make([]api.APICaller, 0, len(customers))
	for _, caller := range customers {
		out.Customers = append(out.Customers, *caller)
	}
	slices.SortFunc(out.Customers, func(a, b api.APICaller) int {
		return cmp.Or(cmp.Compare(b.Requests, a.Requests), strings.Compare(a.Name, b.Name), strings.Compare(a.ConsumerID, b.ConsumerID),
			strings.Compare(a.PlatformTenantID, b.PlatformTenantID))
	})
	if len(out.Customers) > api.APIChangeMaxCallers {
		out.Customers, out.Truncated = out.Customers[:api.APIChangeMaxCallers], true
	}
	return out
}

// matches reports whether a called path is the changed route, which may be
// below the document's base path.
func matches(template, called string, record state.APIChangeRecord) bool {
	candidates := []string{called}
	if record.BasePath != "" {
		if relative, ok := strings.CutPrefix(called, record.BasePath); ok && strings.HasPrefix(relative, "/") {
			candidates = append(candidates, relative)
		}
	}
	for _, path := range candidates {
		if _, fits := api.PathTemplateValues(template, path); fits && !slices.ContainsFunc(record.Literals[template], func(literal string) bool {
			_, own := api.PathTemplateValues(literal, path)
			return own
		}) {
			return true
		}
	}
	return false
}
