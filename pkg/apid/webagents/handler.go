// Package webagents creates agents for websites without a CLI, keeps the
// settings and site pages a running agent picks up without a deploy, and
// serves them to it (ADR-20261223163000 decisions 14 and 15).
package webagents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sitelearn"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/webagents"
	"github.com/onebox-faas/faas/pkg/webagent"
)

// maxBody holds the largest settings, whose text JSON may escape.
const maxBody = 1 << 20

// Store keeps the agents; *store.Store implements it.
type Store interface {
	Ensure(ctx context.Context, appID string, hosted bool) error
	Get(ctx context.Context, appID string) (store.Agent, error)
	Change(ctx context.Context, appID string, change func(json.RawMessage) (json.RawMessage, error)) error
	Versions(ctx context.Context, appID string) ([]store.Version, error)
	Restore(ctx context.Context, appID string, revision int64) error
	Pages(ctx context.Context, appID string) ([]store.Page, error)
	SetSite(ctx context.Context, appID, site string, more bool, pages []store.Page) error
	TakeRead(ctx context.Context, accountID, appID string, now time.Time, limit int) error
	Seen(ctx context.Context, appID string, revision int64) error
	SetServices(ctx context.Context, appID string, change func([]api.WebAgentService) ([]api.WebAgentService, error)) error
	Tests(ctx context.Context, appID string) ([]api.WebAgentTest, error)
	SetTests(ctx context.Context, appID string, tests []api.WebAgentTest) error
	StartRun(ctx context.Context, run store.NewRun, now time.Time) (store.Run, error)
	SetRunInvocation(ctx context.Context, appID, runID, invocationID string) error
	Run(ctx context.Context, appID, runID string, now time.Time) (store.Run, error)
	Runs(ctx context.Context, appID string, now time.Time) ([]store.Run, error)
	ClaimRun(ctx context.Context, appID, runID string) (store.Run, error)
	EndRun(ctx context.Context, appID, runID, detail string) error
	Report(ctx context.Context, appID, runID string, index int, result store.Result) (store.Run, error)
}

// Handler serves the web agent routes.
type Handler struct {
	Store Store
	// API answers the calls that create an agent as the public API does. They
	// carry the caller's credentials, so its checks and limits apply.
	API http.Handler
	// ReadSite reads a website over a connection that reaches only public
	// addresses.
	ReadSite func(ctx context.Context, site string, opts sitelearn.Options) (*sitelearn.Site, error)
	// Services reads what services can do. It reaches only public addresses.
	Services *http.Client
	// EnterKey opens a one-time page on which the caller stores an
	// integration's key.
	EnterKey func(r *http.Request, acct state.Account, app state.App, integrationID, reason string) (api.SecretEntryResponse, error)
	// Offers lists an account's integrations. Whoever asks for a key need not
	// be allowed to.
	Offers func(ctx context.Context, accountID string) ([]state.OutboundIntegrationOffer, error)
	Audit  func(ctx context.Context, action, accountID string, fields map[string]any)
	// Failed logs an error and returns the problem to answer with.
	Failed func(ctx context.Context, operation string, err error) *api.Problem

	// reading limits how many sites and services are read at once.
	reading chan struct{}
}

// New returns a handler whose fields the caller sets.
func New() *Handler { return &Handler{reading: make(chan struct{}, api.WebAgentSiteReadsActive)} }

// problemError is an error that is already the answer.
type problemError struct{ problem *api.Problem }

func (e *problemError) Error() string { return e.problem.Detail }

func refuse(status int, code, title, detail string) error {
	return &problemError{api.NewProblem(status, code, title, detail)}
}

func invalid(format string, args ...any) error {
	return &problemError{api.ErrValidation(fmt.Sprintf(format, args...))}
}

func (h *Handler) fail(w http.ResponseWriter, r *http.Request, operation string, err error) {
	var own *problemError
	var inner *api.APIError
	if problem := refuseRun(err); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	switch {
	case errors.As(err, &own):
		api.WriteProblem(w, own.problem)
	case errors.As(err, &inner) && inner.Problem.Status >= 400 && inner.Problem.Status < 600:
		api.WriteProblem(w, &inner.Problem)
	case errors.Is(err, store.ErrNotFound):
		httpkit.NotFound(w, "this app has no such agent settings or test run")
	case errors.Is(err, store.ErrTooManyReads):
		api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Too many site reads",
			fmt.Sprintf("an account may read its websites %d times an hour; try again later", api.WebAgentSiteReadsPerHour)).WithHeader("Retry-After", "600"))
	default:
		api.WriteProblem(w, h.Failed(r.Context(), operation, err))
	}
}

// Get handles GET /v1/apps/{slug}/web-agent.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request, _ state.Account, app state.App) {
	h.answer(w, r, app, http.StatusOK, api.WebAgent{})
}

// answer writes the agent as it is now, with what the call added to it.
func (h *Handler) answer(w http.ResponseWriter, r *http.Request, app state.App, status int, with api.WebAgent) {
	out, err := h.describe(r, app.ID, app.Slug)
	if err != nil {
		h.fail(w, r, "read agent", err)
		return
	}
	out.IntegrationID, out.DeploymentID, out.SiteError, out.NeedsKey = with.IntegrationID, with.DeploymentID, with.SiteError, with.NeedsKey
	httpkit.WriteJSON(w, status, out)
}

func (h *Handler) describe(r *http.Request, appID, slug string) (api.WebAgent, error) {
	agent, err := h.Store.Get(r.Context(), appID)
	if err != nil {
		return api.WebAgent{}, err
	}
	address, err := agentURL(r.Context(), h.client(r), slug)
	if err != nil {
		return api.WebAgent{}, err
	}
	out := api.WebAgent{App: slug, URL: address, Hosted: agent.Hosted, Revision: agent.Revision, SeenRevision: agent.SeenRevision, UpdatedAt: agent.UpdatedAt,
		Services: shownServices(agent.Services)}
	if err := json.Unmarshal(agent.Settings, &out.Settings); err != nil {
		return api.WebAgent{}, fmt.Errorf("read settings: %w", err)
	}
	// The script takes the agent's color from the agent, so that a new color
	// needs no change on the site.
	out.ScriptTag = webagent.ScriptTag(out.URL, "")
	if !agent.SeenAt.IsZero() {
		out.SeenAt = &agent.SeenAt
	}
	if agent.SiteURL != "" {
		out.Site = &api.WebAgentSite{URL: agent.SiteURL, Pages: agent.Pages, More: agent.SiteMore, ReadAt: &agent.SiteReadAt}
	}
	return out, nil
}

// Change handles PATCH /v1/apps/{slug}/web-agent.
func (h *Handler) Change(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	var req api.WebAgentSettingsChange
	if !httpkit.DecodeJSONLimit(w, r, &req, maxBody) {
		return
	}
	change, err := settingsChange(req)
	if err == nil {
		err = h.Store.Change(r.Context(), app.ID, change)
	}
	if err != nil {
		h.fail(w, r, "change settings", err)
		return
	}
	h.Audit(r.Context(), "web_agent.settings_changed", acct.ID, map[string]any{"app_id": app.ID})
	h.answer(w, r, app, http.StatusOK, api.WebAgent{})
}

// Versions handles GET /v1/apps/{slug}/web-agent/versions.
func (h *Handler) Versions(w http.ResponseWriter, r *http.Request, _ state.Account, app state.App) {
	versions, err := h.Store.Versions(r.Context(), app.ID)
	if err != nil {
		h.fail(w, r, "list versions", err)
		return
	}
	out := api.WebAgentVersionList{Items: make([]api.WebAgentVersion, 0, len(versions))}
	for _, v := range versions {
		item := api.WebAgentVersion{Revision: v.Revision, ReplacedAt: v.ReplacedAt}
		if err := json.Unmarshal(v.Settings, &item.Settings); err != nil {
			h.fail(w, r, "read version", err)
			return
		}
		out.Items = append(out.Items, item)
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// Restore handles POST /v1/apps/{slug}/web-agent/versions/{revision}/restore.
func (h *Handler) Restore(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	revision, err := strconv.ParseInt(r.PathValue("revision"), 10, 64)
	if err != nil || revision < 1 {
		h.fail(w, r, "restore", invalid("revision must be a whole number above 0"))
		return
	}
	if err := h.Store.Restore(r.Context(), app.ID, revision); err != nil {
		h.fail(w, r, "restore", err)
		return
	}
	h.Audit(r.Context(), "web_agent.settings_restored", acct.ID, map[string]any{"app_id": app.ID, "revision": revision})
	h.answer(w, r, app, http.StatusOK, api.WebAgent{})
}

// Live handles GET /v1/runtime/web-agent: what the running agent of app reads.
// It answers whether or not the capability is on, so switching that off never
// changes an agent that visitors use.
func (h *Handler) Live(w http.ResponseWriter, r *http.Request, app state.App) {
	agent, err := h.Store.Get(r.Context(), app.ID)
	if err != nil {
		h.fail(w, r, "read live settings", err)
		return
	}
	if agent.SeenRevision != agent.Revision || time.Since(agent.SeenAt) > time.Minute {
		if err := h.Store.Seen(r.Context(), app.ID, agent.Revision); err != nil {
			h.fail(w, r, "record live settings", err)
			return
		}
	}
	tag := fmt.Sprintf(`"%d-%d"`, agent.Revision, agent.PagesRevision)
	w.Header().Set("ETag", tag)
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	out := api.WebAgentLive{Services: liveServices(agent.Services)}
	if err := json.Unmarshal(agent.Settings, &out.Settings); err != nil {
		h.fail(w, r, "read live settings", err)
		return
	}
	if out.Pages, err = h.livePages(r.Context(), app.ID); err != nil {
		h.fail(w, r, "read live pages", err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) livePages(ctx context.Context, appID string) ([]api.WebAgentPage, error) {
	pages, err := h.Store.Pages(ctx, appID)
	if err != nil {
		return nil, err
	}
	out := make([]api.WebAgentPage, 0, len(pages))
	for _, page := range pages {
		out = append(out, api.WebAgentPage{URL: page.URL, Title: page.Title, Text: page.Text})
	}
	return out, nil
}
