package consumersignup

// adr: 20261126175800 — the public side of a sold MCP server's listing:
// its JSON, its page and its MCP registry server.json. They answer only
// while the seller has the listing published.

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/mcpcontract"
	"github.com/onebox-faas/faas/pkg/apid/mcplisting"
	"github.com/onebox-faas/faas/pkg/apistatus"
	"github.com/onebox-faas/faas/pkg/state"
)

// publicListing resolves a published listing behind the public read rate
// limit; on false it has written the response.
func (s *Service) publicListing(w http.ResponseWriter, r *http.Request) (state.App, state.APIConsumerSignupSettings, state.MCPListing, bool) {
	if !s.allow(s.Host.ClientIP(r), false) {
		rateLimited(w, api.CodeConsumerSignupRateLimited, "too many requests from this address", api.ConsumerSignupReadsPerIPPerMinute)
		return state.App{}, state.APIConsumerSignupSettings{}, state.MCPListing{}, false
	}
	app, set, ok := s.publicApp(w, r, false)
	if !ok {
		return state.App{}, state.APIConsumerSignupSettings{}, state.MCPListing{}, false
	}
	listings, ok := s.Host.Store().(state.MCPListingStore)
	if !ok {
		httpkit.NotFound(w, "this MCP server is not listed")
		return state.App{}, state.APIConsumerSignupSettings{}, state.MCPListing{}, false
	}
	listing, err := listings.GetMCPListing(r.Context(), app.AccountID, app.ID)
	if errors.Is(err, state.ErrNotFound) {
		httpkit.NotFound(w, "this MCP server is not listed")
		return state.App{}, state.APIConsumerSignupSettings{}, state.MCPListing{}, false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not read the listing"))
		return state.App{}, state.APIConsumerSignupSettings{}, state.MCPListing{}, false
	}
	// The endpoint was checked when published; a custom domain removed since
	// may belong to someone else now, so the page never points at it.
	if !mcplisting.OnAppHost(listing.Endpoint, s.Host.AppHosts(r.Context(), app)) {
		httpkit.NotFound(w, "this MCP server is not listed")
		return state.App{}, state.APIConsumerSignupSettings{}, state.MCPListing{}, false
	}
	return app, set, listing, true
}

// Listing serves a published listing's JSON.
func (s *Service) Listing(w http.ResponseWriter, r *http.Request) {
	app, set, listing, ok := s.publicListing(w, r)
	if !ok {
		return
	}
	out := api.PublicMCPListingResponse{App: app.Slug, Title: listing.Title, Summary: listing.Summary, Endpoint: listing.Endpoint,
		Tools: mcplisting.Tools(listing.Tools), Plans: []api.ConsumerSignupPlan{}, TrialDays: set.TrialDays, SignupOpen: set.Enabled,
		Install: mcplisting.Install(app.Slug, listing.Endpoint), PublishedAt: listing.PublishedAt}
	if set.Enabled {
		out.SignupURL = strings.TrimRight(s.Host.PublicOrigin(), "/") + "/v1/consumer-signup/" + url.PathEscape(app.Slug) + "/page"
	}
	out.Livemode = s.liveMode(r.Context(), app.AccountID)
	plans, err := s.OfferedPlans(r.Context(), app, set)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not read the plans"))
		return
	}
	out.Plans = plans
	if listing.ShowUsage {
		open, err := s.Host.Store().(state.MCPListingStore).CountOpenMCPListingCustomers(r.Context(), app.AccountID, app.ID)
		if err != nil {
			api.WriteProblem(w, api.ErrInternal("could not read the listing"))
			return
		}
		out.Customers = &open
	}
	out.Changelog = s.listingChangelog(r.Context(), app)
	out.ToolScan = s.listingToolScan(r.Context(), app, listing)
	if released, err := s.Host.ServerStatusReleased(r.Context(), app.AccountID); listing.ShowStatus && err == nil && released {
		out.Status = s.listingStatus(r.Context(), app)
	}
	w.Header().Set("Access-Control-Allow-Origin", "*")
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// listingChangelog lists the tool contract changes shipped since the
// listing was published (ADR-20261127191645). The page is still worth
// serving without them, so a read error leaves them out.
func (s *Service) listingChangelog(ctx context.Context, app state.App) []api.MCPContractChangelogEntry {
	store, ok := s.Host.Store().(state.MCPContractStore)
	if !ok {
		return nil
	}
	checks, err := store.ListMCPContractChangelog(ctx, app.AccountID, app.ID, api.MCPContractChangelogMax)
	if err != nil || len(checks) == 0 {
		return nil
	}
	return mcpcontract.Changelog(checks)
}

// listingToolScan is the tool safety scan badge of the tools the server
// serves now: the effective contract baseline's scan, or the listing's when
// it is not gated (ADR-20261128135329). A read error leaves it out.
func (s *Service) listingToolScan(ctx context.Context, app state.App, listing state.MCPListing) *api.MCPToolScanBadge {
	if store, ok := s.Host.Store().(state.MCPContractStore); ok && len(listing.Contract) > 0 {
		baseline, err := store.MCPContractBaseline(ctx, app.ID)
		if err != nil || baseline.AccountID != app.AccountID {
			return nil
		}
		source := api.MCPToolScanSourceListing
		if baseline.FromDeployment != "" {
			source = api.MCPToolScanSourceDeployment
		}
		return mcplisting.ToolScanBadge(baseline.ToolScan, baseline.ToolScanAt, source)
	}
	return mcplisting.ToolScanBadge(listing.ToolScan, listing.ToolScanAt, api.MCPToolScanSourceListing)
}

// listingStatus is the public status block (ADR-20261209184217 §3): the
// record from real calls and an open readiness incident's scope and start.
// The page is still worth serving without it, so a read error leaves it out.
func (s *Service) listingStatus(ctx context.Context, app state.App) *api.MCPListingStatus {
	store, ok := s.Host.Store().(state.APIStatusStore)
	if !ok {
		return nil
	}
	status, err := apistatus.ReadPublic(ctx, store, app.ID, s.now())
	if err != nil {
		return nil
	}
	if incidents, ok := s.Host.Store().(state.MCPReadinessIncidentStore); ok {
		if timeline, err := incidents.ListMCPReadinessIncidents(ctx, app.AccountID, app.ID, "", "", 50); err == nil {
			status.Incident = OpenIncident(timeline.Events)
		}
	}
	return &status
}

// OpenIncident is the most recently started readiness incident whose
// newest event fired and did not resolve, from events newest first; nil
// when none is open.
func OpenIncident(events []api.MCPReadinessIncidentEvent) *api.MCPListingIncident {
	type seen struct {
		open    bool
		scope   string
		started time.Time
	}
	byID := map[string]*seen{}
	order := []string{}
	for _, e := range events {
		inc, ok := byID[e.IncidentID]
		if !ok {
			// The first (newest) event decides whether the incident is open.
			inc = &seen{open: e.Event == "alert.fired"}
			byID[e.IncidentID] = inc
			order = append(order, e.IncidentID)
		}
		if e.Event == "alert.fired" {
			inc.scope, inc.started = e.ReadinessScope, e.OccurredAt
		}
	}
	var out *api.MCPListingIncident
	for _, id := range order {
		if inc := byID[id]; inc.open && (out == nil || inc.started.After(out.StartedAt)) {
			out = &api.MCPListingIncident{Scope: inc.scope, StartedAt: inc.started.UTC()}
		}
	}
	return out
}

// ListingPage serves a published listing's page.
func (s *Service) ListingPage(w http.ResponseWriter, r *http.Request) {
	if _, _, _, ok := s.publicListing(w, r); !ok {
		return
	}
	servePageFile(w, "listing.html", "text/html; charset=utf-8")
}

// ListingScript serves the listing page's script.
func (s *Service) ListingScript(w http.ResponseWriter, _ *http.Request) {
	servePageFile(w, "listing.js", "text/javascript; charset=utf-8")
}

// ListingStyle serves the listing page's stylesheet.
func (s *Service) ListingStyle(w http.ResponseWriter, _ *http.Request) {
	servePageFile(w, "listing.css", "text/css; charset=utf-8")
}

// ServerJSON serves the listing in the MCP registry server.json format
// when the seller set a registry name.
func (s *Service) ServerJSON(w http.ResponseWriter, r *http.Request) {
	app, _, listing, ok := s.publicListing(w, r)
	if !ok {
		return
	}
	if listing.RegistryName == "" {
		httpkit.NotFound(w, "this MCP server has no registry name")
		return
	}
	doc, err := mcplisting.ServerJSON(listing, app.Slug, s.Host.PublicOrigin())
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not render server.json"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(doc)
}
