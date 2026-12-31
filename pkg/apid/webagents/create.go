package webagents

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode"

	"github.com/onebox-faas/faas/cmd/gregale/templates"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sitelearn"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/webagents"
	"github.com/onebox-faas/faas/pkg/webagent"
)

// sourceURL is the source a deployment of ours reports.
const sourceURL = "local-tar://" + webagent.SourceRepo

// nameAlternatives is how many other names are tried when another account has
// the one asked for.
const nameAlternatives = 3

// creation is one agent being created. Every step first looks whether an
// earlier call already did it.
type creation struct {
	h      *Handler
	client *api.Client
	acct   state.Account
	req    api.CreateWebAgentRequest
	origin string
	app    api.AppResponse
	latest string // the status of the app's newest deployment, if it has one
	out    api.WebAgent
}

// Create handles POST /v1/web-agents.
func (h *Handler) Create(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.CreateWebAgentRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, maxBody) {
		return
	}
	c := &creation{h: h, client: h.client(r), acct: acct, req: req}
	if err := c.check(); err != nil {
		h.fail(w, r, "check agent", err)
		return
	}
	finished, err := c.run(r.Context())
	if err != nil {
		h.fail(w, r, "create agent", err)
		return
	}
	status := http.StatusCreated
	if finished {
		status = http.StatusOK
	} else {
		h.Audit(r.Context(), "web_agent.created", acct.ID, map[string]any{"app_id": c.app.ID, "app": c.app.Slug})
	}
	h.answer(w, r, state.App{ID: c.app.ID, Slug: c.app.Slug}, status, c.out)
}

// check validates the request without changing anything.
func (c *creation) check() error {
	if strings.TrimSpace(c.req.Site) == "" {
		return invalid("site is required: the website that gets the agent")
	}
	if err := checkSite(c.req.Site); err != nil {
		return err
	}
	c.origin, _ = webagent.SiteOrigin(c.req.Site)
	if c.req.Name == "" {
		if c.req.Name = webagent.AppName(c.origin); c.req.Name == "" {
			return invalid("name is required: no app name can be made from %s", c.origin)
		}
	}
	if !api.ValidAppSlug(c.req.Name) {
		return invalid("name %q is not an app name: use lowercase letters, digits and dashes", c.req.Name)
	}
	c.req.AnthropicKey = strings.TrimSpace(c.req.AnthropicKey)
	switch {
	case c.req.KeyLater && (c.req.AnthropicKey != "" || c.req.IntegrationID != ""):
		return invalid("key_later is for an agent without a key; leave out anthropic_key and integration_id, or key_later")
	case c.req.AnthropicKey != "" && c.req.IntegrationID != "":
		return invalid("send anthropic_key or integration_id, not both")
	case c.req.IntegrationID != "" && (c.req.DailyCostLimitMillicents != nil || c.req.VisitorDailyTokenLimit != nil):
		return invalid("an existing integration keeps its caps; leave out daily_cost_limit_millicents and visitor_daily_token_limit")
	case strings.ContainsAny(c.req.AnthropicKey, " \t\r\n"):
		return invalid("anthropic_key is not a key")
	}
	for name, limit := range map[string]*int64{"daily_cost_limit_millicents": c.req.DailyCostLimitMillicents, "visitor_daily_token_limit": c.req.VisitorDailyTokenLimit} {
		if limit != nil && *limit < 1 {
			return invalid("%s must be above 0", name)
		}
	}
	return checkChange(&c.req.Settings)
}

// run creates what is missing. finished means there was nothing to do.
func (c *creation) run(ctx context.Context) (finished bool, err error) {
	// Any gateway read answers whether this account may use it, and why not.
	if _, err := c.client.GetOutboundAIPriceCatalog(ctx, api.OutboundAIProviderAnthropic, ""); err != nil {
		return false, err
	}
	offers, err := c.client.ListOutboundIntegrationOffers(ctx)
	if err != nil {
		return false, fmt.Errorf("list integrations: %w", err)
	}
	if err := c.findApp(ctx); err != nil {
		return false, err
	}
	// A build that failed is tried again.
	if c.latest != "" && c.latest != failed {
		own, ok := ownOffer(offers.Items, c.app.Slug)
		c.out.NeedsKey = ok && !own.CredentialConfigured
		return true, nil
	}
	offer, err := c.checkIntegration(offers.Items)
	if err != nil {
		return false, err
	}
	if err := c.prepare(ctx); err != nil {
		return false, err
	}
	// The site is read while the app is set up and its build starts.
	learned := c.learn(ctx)
	if err := c.connectModel(ctx, offer); err != nil {
		return false, errors.Join(err, <-learned)
	}
	if err := c.ensureSecret(ctx); err != nil {
		return false, errors.Join(err, <-learned)
	}
	deployment, err := deploy(ctx, c.client, c.app.Slug)
	if err != nil {
		return false, errors.Join(err, <-learned)
	}
	c.out.DeploymentID = deployment.ID
	return false, <-learned
}

// findApp finds the agent's app from an earlier call, or picks a name for a
// new one. It creates nothing.
func (c *creation) findApp(ctx context.Context) error {
	app, err := c.client.GetApp(ctx, c.req.Name)
	if isStatus(err, http.StatusNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return c.adopt(ctx, app)
}

// adopt continues with an app this account has when an earlier call made it.
func (c *creation) adopt(ctx context.Context, app api.AppResponse) error {
	agent, err := c.h.Store.Get(ctx, app.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	latest, err := newest(ctx, c.client, app.Slug)
	if err != nil {
		return err
	}
	if !agent.Hosted && latest.ID != "" {
		return refuse(http.StatusConflict, api.CodeConflict, "Name in use", fmt.Sprintf("you already have an app named %s; send another name", app.Slug))
	}
	c.app, c.latest = app, latest.Status
	return nil
}

// failed is the status of a deployment that never served.
const failed = "failed"

// newest is the app's newest deployment, or none.
func newest(ctx context.Context, client *api.Client, slug string) (api.DeploymentResponse, error) {
	list, err := client.ListAppDeployments(ctx, slug, "", 1)
	if err != nil || len(list.Items) == 0 {
		return api.DeploymentResponse{}, err
	}
	return list.Items[0], nil
}

// checkIntegration finds the integration the agent will use, and refuses a
// request that cannot get one before anything is created.
func (c *creation) checkIntegration(offers []api.OutboundIntegrationOffer) (api.OutboundIntegrationOffer, error) {
	var others []api.OutboundIntegrationOffer
	for _, offer := range offers {
		anthropic := offer.AIProvider == api.OutboundAIProviderAnthropic
		switch {
		case c.req.IntegrationID != "" && offer.ID == c.req.IntegrationID:
			if !anthropic || !offer.CredentialConfigured {
				return offer, invalid("integration %s is not an Anthropic AI integration with a key", offer.ID)
			}
			return offer, nil
		case c.req.IntegrationID == "" && c.app.Slug != "" && isOwn(offer, c.app.Slug):
			c.out.NeedsKey = !offer.CredentialConfigured && c.req.AnthropicKey == ""
			if c.out.NeedsKey && !c.req.KeyLater {
				return offer, invalid("anthropic_key is required")
			}
			return offer, nil
		case offer.AIProvider != "" && offer.Enabled && offer.OwnerKind == "customer":
			others = append(others, offer)
		}
	}
	switch {
	case c.req.IntegrationID != "":
		return api.OutboundIntegrationOffer{}, invalid("integration %s was not found on this account", c.req.IntegrationID)
	case c.req.AnthropicKey == "" && !c.req.KeyLater:
		return api.OutboundIntegrationOffer{}, invalid("anthropic_key or integration_id is required; key_later creates the agent without them")
	}
	c.out.NeedsKey = c.req.AnthropicKey == ""
	if limits, ok := api.OutboundAIAgentAllowanceForPlan(c.acct.Plan); ok && len(others) >= limits.OutboundAIAgentIntegrationsMax {
		return api.OutboundIntegrationOffer{}, refuse(http.StatusConflict, api.CodeConflict, "No room for another AI integration",
			fmt.Sprintf("the %s plan includes %d AI integration and you have %s; send its id as integration_id: %s", c.acct.Plan, limits.OutboundAIAgentIntegrationsMax, others[0].Name, others[0].ID))
	}
	return api.OutboundIntegrationOffer{}, nil
}

// isOwn reports whether an integration was made for the agent of an app.
func isOwn(offer api.OutboundIntegrationOffer, slug string) bool {
	return offer.AIProvider == api.OutboundAIProviderAnthropic && offer.Name == webagent.IntegrationName(slug)
}

func ownOffer(offers []api.OutboundIntegrationOffer, slug string) (api.OutboundIntegrationOffer, bool) {
	i := slices.IndexFunc(offers, func(offer api.OutboundIntegrationOffer) bool { return isOwn(offer, slug) })
	if i < 0 {
		return api.OutboundIntegrationOffer{}, false
	}
	return offers[i], true
}

// prepare creates the app and its settings.
func (c *creation) prepare(ctx context.Context) error {
	if c.app.ID == "" {
		if err := c.createApp(ctx); err != nil {
			return err
		}
	}
	if err := c.h.Store.Ensure(ctx, c.app.ID, true); err != nil {
		return err
	}
	// The site that shows the chat is allowed to.
	origins := []string{c.origin}
	if c.req.Settings.AllowedOrigins != nil {
		origins = append(origins, *c.req.Settings.AllowedOrigins...)
	}
	c.req.Settings.AllowedOrigins = &origins
	return c.change(ctx, c.req.Settings)
}

func (c *creation) change(ctx context.Context, req api.WebAgentSettingsChange) error {
	change, err := settingsChange(req)
	if err != nil {
		return err
	}
	return c.h.Store.Change(ctx, c.app.ID, change)
}

func (c *creation) createApp(ctx context.Context) error {
	names := []string{c.req.Name}
	for i := 0; i < len(names); i++ {
		public := false
		app, err := c.client.CreateApp(ctx, api.CreateAppRequest{Slug: names[i], RequireAuthn: &public})
		if err == nil {
			c.app = app
			return nil
		}
		if !isStatus(err, http.StatusConflict) {
			return err
		}
		if i == 0 {
			names = append(names, api.SuffixedAppSlugs(c.nameOwner(ctx), c.req.Name, nameAlternatives)...)
		}
		if i+1 == len(names) {
			break
		}
		// An earlier call may have got this far with the next name.
		if app, err := c.client.GetApp(ctx, names[i+1]); err == nil {
			return c.adopt(ctx, app)
		}
	}
	return refuse(http.StatusConflict, api.CodeConflict, "Name in use", fmt.Sprintf("the name %s is taken; send another name", c.req.Name))
}

// nameOwner is who the alternative names belong to, as in the CLI.
func (c *creation) nameOwner(ctx context.Context) string {
	if me, err := c.client.Whoami(ctx); err == nil && me.KeyOrg != nil && me.KeyOrg.ID != "" {
		return "org:" + me.KeyOrg.ID
	}
	return c.acct.ID
}

// connectModel stores the key, caps the integration and binds it to the app.
// The caps are in place before the agent can answer anyone.
func (c *creation) connectModel(ctx context.Context, offer api.OutboundIntegrationOffer) error {
	var err error
	if offer.ID == "" {
		offer, err = c.client.CreateOutboundIntegration(ctx, api.CreateOutboundIntegrationRequest{Name: webagent.IntegrationName(c.app.Slug), Origin: webagent.AnthropicOrigin,
			AllowedMethods: []string{http.MethodGet, http.MethodPost}, AllowedPathPrefixes: []string{webagent.AnthropicPathPrefix}, AIProvider: api.OutboundAIProviderAnthropic})
		if err != nil {
			return fmt.Errorf("create the AI integration: %w", err)
		}
	}
	c.out.IntegrationID = offer.ID
	if c.req.IntegrationID == "" {
		if err := c.setCaps(ctx, offer); err != nil {
			return err
		}
	}
	if c.req.AnthropicKey != "" {
		if err := c.client.PutOutboundCredential(ctx, offer.ID, c.req.AnthropicKey); err != nil {
			return fmt.Errorf("store the key: %w", err)
		}
	}
	if _, err := c.client.BindOutboundIntegration(ctx, c.app.Slug, offer.ID); err != nil {
		return fmt.Errorf("connect the AI integration: %w", err)
	}
	env := webagent.AnthropicEnv(offer.ID)
	names := make([]string, 0, len(env))
	for name := range env {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if err := c.client.SetSecretWithScope(ctx, c.app.Slug, name, env[name], ""); err != nil {
			return fmt.Errorf("set %s: %w", name, err)
		}
	}
	return nil
}

func (c *creation) setCaps(ctx context.Context, offer api.OutboundIntegrationOffer) error {
	cost, tokens := int64(api.WebAgentDailyCostDefaultMillicents), int64(api.WebAgentVisitorDailyTokensDefault)
	if c.req.DailyCostLimitMillicents != nil {
		cost = *c.req.DailyCostLimitMillicents
	}
	if c.req.VisitorDailyTokenLimit != nil {
		tokens = *c.req.VisitorDailyTokenLimit
	}
	// The log holds metadata, not messages.
	policy := api.PutOutboundAIPolicyRequest{AIProvider: api.OutboundAIProviderAnthropic, DailyCostLimitMillicents: &cost, UserDailyTokenLimit: &tokens, RequestLogEnabled: true}
	if err := c.client.SetOutboundIntegrationAIPolicy(ctx, offer.ID, policy); err != nil {
		return fmt.Errorf("set the agent's caps: %w", err)
	}
	return nil
}

// ensureSecret gives the app a signing secret and keeps the one it has.
func (c *creation) ensureSecret(ctx context.Context) error {
	existing, err := c.client.ListSecretsWithScope(ctx, c.app.Slug, "")
	if err != nil {
		return fmt.Errorf("list secrets: %w", err)
	}
	if slices.ContainsFunc(existing.Secrets, func(s api.AppSecretResponse) bool { return s.Key == webagent.SecretName }) {
		return nil
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	if err := c.client.SetSecretWithScope(ctx, c.app.Slug, webagent.SecretName, hex.EncodeToString(secret), ""); err != nil {
		return fmt.Errorf("set %s: %w", webagent.SecretName, err)
	}
	return nil
}

// learn reads the site in the background. A site that cannot be read is
// reported and does not stop the agent.
func (c *creation) learn(ctx context.Context) <-chan error {
	done := make(chan error, 1)
	if c.req.SkipSite {
		done <- nil
		return done
	}
	go func() {
		site, err := c.h.read(ctx, c.acct.ID, c.app.ID, c.req.Site, nil)
		var own *problemError
		switch {
		case errors.As(err, &own):
			c.out.SiteError, err = own.problem.Detail, nil
		case errors.Is(err, store.ErrTooManyReads):
			c.out.SiteError, err = "the account read too many websites this hour", nil
		case err == nil:
			err = c.keepSite(ctx, site)
		}
		done <- err
	}()
	return done
}

// keepSite stores the pages, and takes the agent's name and color from the
// site unless the request names them.
func (c *creation) keepSite(ctx context.Context, site *sitelearn.Site) error {
	if err := c.h.keep(ctx, c.app.ID, c.req.Site, site, nil); err != nil {
		return err
	}
	var change api.WebAgentSettingsChange
	if c.req.Settings.Name == nil {
		name := siteName(site.Name)
		change.Name = &name
	}
	if c.req.Settings.Color == nil {
		change.Color = &site.Color
	}
	// Where the site really is: with www. or without.
	if origins := *c.req.Settings.AllowedOrigins; len(origins) < api.WebAgentOriginsMax {
		origins = append(slices.Clone(origins), site.URL)
		change.AllowedOrigins = &origins
	}
	return c.change(ctx, change)
}

// siteName makes a site's own name one that settings accept.
func siteName(name string) string {
	printable := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, name)
	return clean(strings.Join(strings.Fields(printable), " "), api.WebAgentNameMaxChars)
}

// deploy builds and starts the newest starter, for all visitors at once.
func deploy(ctx context.Context, client *api.Client, slug string) (api.DeploymentResponse, error) {
	var tarball bytes.Buffer
	if err := templates.WriteTarGz(templates.WebAgentTemplate, &tarball); err != nil {
		return api.DeploymentResponse{}, fmt.Errorf("pack the starter: %w", err)
	}
	deployment, err := client.DeployFromSourceTarball(ctx, slug, &tarball, "web-agent.tar.gz",
		api.SourceTarballDeployRequest{Repo: webagent.SourceRepo, Canary: &api.CanaryPresetSpec{Preset: "none"}})
	if err != nil {
		return deployment, fmt.Errorf("deploy: %w", err)
	}
	return deployment, nil
}

// Update handles POST /v1/apps/{slug}/web-agent/update.
func (h *Handler) Update(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	deployment, err := h.update(r.Context(), h.client(r), app)
	if err != nil {
		h.fail(w, r, "update agent", err)
		return
	}
	h.Audit(r.Context(), "web_agent.updated", acct.ID, map[string]any{"app_id": app.ID, "deployment_id": deployment.ID})
	h.answer(w, r, app, http.StatusAccepted, api.WebAgent{DeploymentID: deployment.ID})
}

func (h *Handler) update(ctx context.Context, client *api.Client, app state.App) (api.DeploymentResponse, error) {
	agent, err := h.Store.Get(ctx, app.ID)
	if err != nil {
		return api.DeploymentResponse{}, err
	}
	latest, err := newest(ctx, client, app.Slug)
	if err != nil {
		return api.DeploymentResponse{}, fmt.Errorf("list deployments: %w", err)
	}
	if !agent.Hosted || latest.ID != "" && latest.SourceURL != sourceURL {
		return api.DeploymentResponse{}, refuse(http.StatusConflict, api.CodeConflict, "Deployed from your files",
			"this agent runs your own files, which an update would replace; run gregale agent update in its directory")
	}
	return deploy(ctx, client, app.Slug)
}

func isStatus(err error, status int) bool {
	var ae *api.APIError
	return errors.As(err, &ae) && ae.Problem.Status == status
}
