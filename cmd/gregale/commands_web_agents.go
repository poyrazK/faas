package main

// `gregale agent create` (dispatched as `web-agents create`;
// ADR-20261223163000 slice 2): one command from a name to an agent with a
// URL, a script tag and spending caps.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/idna"
	"golang.org/x/term"

	"github.com/onebox-faas/faas/cmd/gregale/templates"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	webAgentsUsage      = "usage: gregale agent <create|update|knowledge|connect|questions> [args]"
	webAgentCreateUsage = "usage: gregale agent create <name> [--path DIR] [--prompt TEXT] [--site ORIGIN]... [--no-learn] [--model NAME] [--daily-cost USD] " +
		"[--visitor-daily-tokens N] [--key-env NAME|--key-stdin|--key-file PATH|--integration ID]"
	webAgentTemplate = templates.WebAgentTemplate
	webAgentProvider = api.OutboundAIProviderAnthropic
	webAgentSecret   = "AGENT_SECRET"

	webAgentDefaultDailyCost     = "5"
	webAgentDefaultVisitorTokens = "200000"
)

// webAgentResult is the --json shape of `gregale agent create`. It never
// contains the provider key or AGENT_SECRET.
type webAgentResult struct {
	App           string `json:"app"`
	URL           string `json:"url"`
	ScriptTag     string `json:"script_tag"`
	Path          string `json:"path"`
	IntegrationID string `json:"integration_id"`
	// The integration's caps; null means it has none.
	DailyCostLimitMillicents *int64 `json:"daily_cost_limit_millicents"`
	VisitorDailyTokenLimit   *int64 `json:"visitor_daily_token_limit"`
	Model                    string `json:"model"`
	// DailyTokenLimit is the agent's own cap on a model Gregale supplies,
	// whose integration all apps share.
	DailyTokenLimit *int64 `json:"daily_token_limit,omitempty"`
	// Learned is the site this run read, if any; LearnError says why it could
	// not be read.
	Learned    *webAgentImport `json:"learned,omitempty"`
	LearnError string          `json:"learn_error,omitempty"`
}

type webAgentPlan struct {
	name, dir, prompt string
	sites             []string
	integrationID     string
	dailyCost         int64
	visitorTokens     int64
	// costNamed and tokensNamed mark caps given as flags: only those replace
	// a cap an earlier run, or the developer, already set.
	costNamed, tokensNamed bool
	key                    string
	keyExplicit            bool
	// linked is the app this directory already deploys, on a rerun.
	linked string
	// learn reads the first public site into a new agent.
	learn      bool
	learned    *webAgentImport
	learnError string
	// model is what --model or agent.json names. supplied is set when Gregale
	// supplies it: no key is needed, and all the account's apps share the
	// integration.
	model    string
	supplied *webAgentSuppliedModel
}

func cmdWebAgents(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, webAgentsUsage, "web-agents")
		return 1
	}
	switch args[0] {
	case subCreate:
		return cmdWebAgentCreate(args[1:])
	case subUpdate:
		return cmdWebAgentUpdate(args[1:])
	case "knowledge":
		return cmdWebAgentKnowledge(args[1:])
	case "connect":
		return cmdWebAgentConnect(args[1:])
	case "questions":
		return cmdWebAgentQuestions(args[1:])
	}
	parent, _ := lookupCliCommand("web-agents")
	return printUnknownSubcommand(os.Stderr, "web-agents", parent, args[0])
}

// cmdWebAgentCreate checks everything it can before it writes a file or
// creates anything, and picks up where an earlier run stopped.
func cmdWebAgentCreate(args []string) int {
	fs := newFlagSet("web-agents create", flag.ContinueOnError)
	path := fs.String("path", "", "project directory (default ./<name>)")
	prompt := fs.String("prompt", "", "the agent's instructions, written to agent.md")
	var sites repeatedFlag
	fs.Var(&sites, "site", "site that may show the chat, such as https://www.example.com (repeat)")
	model := fs.String("model", "", "a Claude model, or one Gregale supplies (gregale ai model list), which needs no key")
	noLearn := fs.Bool("no-learn", false, "do not read the site's pages into the agent")
	dailyCost := fs.String("daily-cost", webAgentDefaultDailyCost, "what the agent may spend per UTC day, in USD")
	visitorTokens := fs.String("visitor-daily-tokens", webAgentDefaultVisitorTokens, "tokens one visitor may use per UTC day")
	integration := fs.String("integration", "", "existing Anthropic AI integration to use; its caps stay as they are")
	keyEnv := fs.String("key-env", "", "environment variable holding the Anthropic key (default ANTHROPIC_API_KEY)")
	keyStdin := fs.Bool("key-stdin", false, "read the Anthropic key from stdin")
	keyFile := fs.String("key-file", "", "file holding the Anthropic key")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 {
		return printErr("Invalid agent create arguments", errors.New(webAgentCreateUsage))
	}
	plan := webAgentPlan{name: fs.Arg(0), dir: *path, prompt: strings.TrimSpace(*prompt), integrationID: *integration, learn: !*noLearn, model: *model,
		keyExplicit: *keyEnv != "" || *keyStdin || *keyFile != ""}
	fs.Visit(func(f *flag.Flag) {
		plan.costNamed = plan.costNamed || f.Name == "daily-cost"
		plan.tokensNamed = plan.tokensNamed || f.Name == "visitor-daily-tokens"
	})
	if err := plan.check(sites, *dailyCost, *visitorTokens); err != nil {
		return printErr("Invalid agent create arguments", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	keyStored, err := plan.preflight(ctx, client)
	if err != nil {
		return printErr("Could not create the agent; nothing was changed", err)
	}
	if plan.supplied == nil {
		if plan.key, err = readWebAgentKey(*keyEnv, *keyStdin, *keyFile, keyStored); err != nil {
			return printErr("Anthropic key needed; nothing was changed", err)
		}
	}
	if err := plan.writeProject(); err != nil {
		return printErr("Could not write the agent's files", err)
	}
	plan.learnFirstSite(ctx)
	return plan.launch(ctx, client)
}

// check validates the arguments without the network.
func (p *webAgentPlan) check(sites []string, dailyCost, visitorTokens string) error {
	if !api.ValidAppSlug(p.name) {
		return fmt.Errorf("%q is not an app name: use lowercase letters, digits and dashes", p.name)
	}
	if p.integrationID != "" && (p.costNamed || p.tokensNamed || p.keyExplicit) {
		return fmt.Errorf("--integration keeps that integration's key and caps; change them with gregale ai policy %s", p.integrationID)
	}
	var err error
	if p.dailyCost, err = parseUSDMillicents(dailyCost); err != nil || p.dailyCost == 0 {
		return fmt.Errorf("--daily-cost %q must be a dollar amount above 0", dailyCost)
	}
	if p.visitorTokens, err = parseTokenCount(visitorTokens); err != nil {
		return fmt.Errorf("--visitor-daily-tokens: %w", err)
	}
	for _, site := range sites {
		origin, err := webAgentSiteOrigin(site)
		if err != nil {
			return err
		}
		p.sites = append(p.sites, origin)
	}
	if p.dir == "" {
		p.dir = p.name
	}
	if p.dir, err = filepath.Abs(p.dir); err != nil {
		return fmt.Errorf("resolve --path: %w", err)
	}
	return nil
}

// webAgentSiteOrigin is the origin the chat's frame-ancestors lists. A bare
// host means https; a page's path is dropped, as an origin has none.
func webAgentSiteOrigin(site string) (string, error) {
	raw := strings.ToLower(strings.TrimSpace(site))
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "http" && u.Scheme != "https" || strings.ContainsAny(u.Host, "*;, '\"") {
		return "", fmt.Errorf("--site %q is not a site such as https://www.example.com", site)
	}
	host, ok := browserHost(u.Hostname())
	port := u.Port()
	if n, err := strconv.ParseUint(port, 10, 16); port != "" && err != nil {
		ok = false
	} else {
		port = strconv.FormatUint(n, 10)
	}
	if !ok {
		return "", fmt.Errorf("--site %q is not a site such as https://www.example.com", site)
	}
	if u.Port() == "" || u.Scheme == "https" && port == "443" || u.Scheme == "http" && port == "80" {
		return u.Scheme + "://" + host, nil
	}
	return u.Scheme + "://" + host + ":" + port, nil
}

// browserHost spells a host as a browser does in an origin: names outside
// ASCII in punycode, addresses in their short form. The agent compares its
// allowed_origins with that spelling at startup.
func browserHost(host string) (string, bool) {
	if strings.Contains(host, ":") {
		addr, err := netip.ParseAddr(host)
		return "[" + addr.String() + "]", err == nil && addr.Zone() == "" && !addr.Is4In6()
	}
	if strings.ContainsFunc(host, func(r rune) bool { return r > unicode.MaxASCII }) || strings.Contains(host, "xn--") {
		ascii, err := idna.Lookup.ToASCII(host)
		if err != nil {
			return "", false
		}
		host = ascii
	}
	if strings.Trim(host, "abcdefghijklmnopqrstuvwxyz0123456789._-") != "" {
		return "", false
	}
	// A browser reads a name that ends in a number as an IPv4 address.
	labels := strings.Split(strings.TrimSuffix(host, "."), ".")
	if last := labels[len(labels)-1]; last == "" || last[0] >= '0' && last[0] <= '9' && webAgentNumber(last) {
		addr, err := netip.ParseAddr(host)
		return host, err == nil && addr.Is4()
	}
	return host, true
}

func webAgentNumber(label string) bool {
	_, err := strconv.ParseUint(label, 0, 64)
	return err == nil || strings.Trim(label, "0123456789") == ""
}

// preflight refuses what cannot work before anything changes: a directory
// that is not this agent's, a name that is another app's, an account without the
// AI gateway. It reports whether the integration already has a key.
func (p *webAgentPlan) preflight(ctx context.Context, client *api.Client) (bool, error) {
	if err := p.checkDir(); err != nil {
		return false, err
	}
	if err := p.findSuppliedModel(ctx, client); err != nil {
		return false, err
	}
	// Any gateway read answers whether this account may use it, and why not.
	if _, err := client.GetOutboundAIPriceCatalog(ctx, webAgentProvider, ""); err != nil {
		return false, err
	}
	if p.linked != "" && p.linked != p.name {
		if err := p.checkLinkedName(ctx, client); err != nil {
			return false, err
		}
	}
	if p.linked == "" {
		if _, err := client.GetApp(ctx, p.name); err == nil {
			return false, fmt.Errorf("you already have an app named %s and %s does not deploy it; pick another name", p.name, p.dir)
		} else if !isNotFound(err) {
			return false, fmt.Errorf("look up %s: %w", p.name, err)
		}
	}
	if p.supplied != nil {
		return true, p.supplied.check(ctx, client)
	}
	return p.integrationKeyStored(ctx, client)
}

// checkLinkedName accepts a directory linked to another name only when that is
// the name this one becomes while another account holds it.
func (p *webAgentPlan) checkLinkedName(ctx context.Context, client *api.Client) error {
	acct, err := client.Whoami(ctx)
	if err != nil {
		return fmt.Errorf("look up the account: %w", err)
	}
	if p.linked == api.AnonymousAppSlug(acct.ID, p.name) ||
		slices.Contains(api.SuffixedAppSlugs(appSlugOwner(acct), p.name, appSlugAlternativeCount), p.linked) {
		return nil
	}
	return fmt.Errorf("%s holds the agent %s; pass another --path, or name %s to change that agent", p.dir, p.linked, p.linked)
}

func (p *webAgentPlan) integrationKeyStored(ctx context.Context, client *api.Client) (bool, error) {
	offers, err := client.ListOutboundIntegrationOffers(ctx)
	if err != nil {
		return false, fmt.Errorf("list integrations: %w", err)
	}
	var others []api.OutboundIntegrationOffer
	for _, offer := range offers.Items {
		if p.integrationID != "" && offer.ID == p.integrationID {
			if offer.AIProvider != webAgentProvider {
				return false, fmt.Errorf("integration %s is not an Anthropic AI integration", p.integrationID)
			}
			if !offer.CredentialConfigured {
				return false, fmt.Errorf("integration %s has no key stored", p.integrationID)
			}
			return true, nil
		}
		if p.integrationID == "" && p.linked != "" && offer.Name == webAgentIntegrationName(p.linked) && offer.AIProvider == webAgentProvider {
			return offer.CredentialConfigured, nil
		}
		if offer.AIProvider != "" && offer.Enabled && offer.OwnerKind == "customer" {
			others = append(others, offer)
		}
	}
	if p.integrationID != "" {
		return false, fmt.Errorf("integration %s was not found on this account", p.integrationID)
	}
	return false, checkRoomForIntegration(ctx, client, others)
}

// checkRoomForIntegration refuses an agent that needs a new integration on a
// plan with no room for one more.
func checkRoomForIntegration(ctx context.Context, client *api.Client, others []api.OutboundIntegrationOffer) error {
	if len(others) == 0 {
		return nil
	}
	acct, err := client.Whoami(ctx)
	if err != nil {
		return fmt.Errorf("look up the account's plan: %w", err)
	}
	limits, ok := api.OutboundAIAgentAllowanceForPlan(api.Plan(acct.Plan))
	if !ok || len(others) < limits.OutboundAIAgentIntegrationsMax {
		return nil
	}
	return fmt.Errorf("the %s plan includes %d AI integration and you have %s; use it with --integration %s, or delete it first: gregale ai integration delete %s",
		acct.Plan, limits.OutboundAIAgentIntegrationsMax, others[0].Name, others[0].ID, others[0].ID)
}

// webAgentIntegrationName names the integration only this agent uses. Caps
// belong to an integration, so a shared one would share them.
func webAgentIntegrationName(slug string) string { return "agent-" + slug }

// checkDir accepts a new directory, or one an earlier run wrote.
func (p *webAgentPlan) checkDir() error {
	if !webAgentProject(p.dir) {
		if err := checkDestEmpty(p.dir); err != nil {
			return fmt.Errorf("%s: %w", p.dir, err)
		}
		return nil
	}
	linked, contextPath, err := findProjectContext(p.dir)
	switch {
	case errors.Is(err, errProjectContextNotFound):
	case err != nil:
		return err
	case contextPath == projectContextPath(p.dir):
		p.linked = linked.App
	}
	current, err := os.ReadFile(filepath.Join(p.dir, "agent.md"))
	if err != nil {
		return err
	}
	if text := strings.TrimSpace(string(current)); p.prompt != "" && text != p.prompt {
		starter, err := webAgentStarterPrompt()
		if err != nil {
			return err
		}
		if text != starter {
			return fmt.Errorf("%s was edited; leave out --prompt to keep it", filepath.Join(p.dir, "agent.md"))
		}
	}
	return nil
}

func webAgentStarterPrompt() (string, error) {
	data, err := templates.FS.ReadFile(webAgentTemplate + "/agent.md")
	return strings.TrimSpace(string(data)), err
}

// webAgentProject reports a directory that holds the starter's files.
func webAgentProject(dir string) bool {
	for _, name := range []string{"agent.json", "agent.md", "handler.js"} {
		if info, err := os.Stat(filepath.Join(dir, name)); err != nil || info.IsDir() {
			return false
		}
	}
	return true
}

// readWebAgentKey reads the key from where the flags say, then
// ANTHROPIC_API_KEY, then a person at a terminal, without echo.
func readWebAgentKey(env string, fromStdin bool, file string, stored bool) (string, error) {
	defaultEnv := addAIProviders[webAgentProvider].keyEnv
	key, err := readAIProviderKey(webAgentProvider, defaultEnv, env, fromStdin, file, true)
	if err != nil || key != "" || stored {
		return key, err
	}
	f, ok := osStdin.(*os.File)
	if jsonOutput || nonInteractive || !ok || !term.IsTerminal(int(f.Fd())) {
		return "", fmt.Errorf("set %s, or pass --key-env, --key-stdin, --key-file or --integration", defaultEnv)
	}
	_, _ = fmt.Fprint(osStderr, "Anthropic API key (Gregale seals it; the agent never sees it): ")
	raw, err := term.ReadPassword(int(f.Fd()))
	_, _ = fmt.Fprintln(osStderr)
	if err != nil {
		return "", err
	}
	if key = strings.TrimSpace(string(raw)); key == "" {
		return "", errors.New("no key entered")
	}
	return key, nil
}

// writeProject writes the starter with the agent's instructions and sites.
// On a rerun it only adds what the arguments name.
func (p *webAgentPlan) writeProject() error {
	if !webAgentProject(p.dir) {
		if err := os.MkdirAll(p.dir, 0o755); err != nil {
			return err
		}
		if err := templates.Materialize(webAgentTemplate, p.dir); err != nil {
			return err
		}
		if _, err := writeProjectMCPConfig(p.dir); err != nil {
			return err
		}
	}
	if p.prompt != "" {
		if err := os.WriteFile(filepath.Join(p.dir, "agent.md"), []byte(p.prompt+"\n"), 0o644); err != nil {
			return err
		}
	}
	if err := p.writeModel(); err != nil {
		return err
	}
	return addWebAgentSites(filepath.Join(p.dir, "agent.json"), p.sites)
}

// addWebAgentSites adds sites to agent.json's allowed_origins and keeps
// every other setting.
func addWebAgentSites(path string, sites []string) error {
	if len(sites) == 0 {
		return nil
	}
	return editWebAgentConfig(path, func(config map[string]any) bool {
		origins, _ := config["allowed_origins"].([]any)
		added := false
		for _, site := range sites {
			if !slices.Contains(origins, any(site)) {
				origins, added = append(origins, site), true
			}
		}
		config["allowed_origins"] = origins
		return added
	})
}

func readWebAgentConfig(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var config map[string]any
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if config == nil {
		return nil, fmt.Errorf("%s holds no settings", path)
	}
	return config, nil
}

// editWebAgentConfig writes agent.json back when edit reports a change.
func editWebAgentConfig(path string, edit func(config map[string]any) bool) error {
	config, err := readWebAgentConfig(path)
	if err != nil || !edit(config) {
		return err
	}
	var out strings.Builder
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(config); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(out.String()), 0o644)
}

// launch creates the app, its gateway integration and caps, and deploys.
// The caps are in place before the agent can answer anyone.
func (p *webAgentPlan) launch(ctx context.Context, client *api.Client) int {
	slug, appURL, err := p.reserveApp(ctx, client)
	if err != nil {
		return p.printStopped("Could not create the app", err)
	}
	result := webAgentResult{App: slug, URL: appURL, Path: p.dir,
		ScriptTag: p.scriptTag(appURL), Model: p.model, Learned: p.learned, LearnError: p.learnError}
	setup := p.setupGateway
	if p.supplied != nil {
		setup = p.setupSuppliedModel
	}
	if err := setup(ctx, client, &result); err != nil {
		return p.printStopped("AI gateway setup failed", err)
	}
	if err := ensureWebAgentSecret(ctx, client, slug); err != nil {
		return p.printStopped("Could not set "+webAgentSecret, err)
	}
	if code := deployWebAgent(p.dir, slug); code != 0 {
		return code
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	p.printReady(result)
	return 0
}

// webAgentColor is what the page's script tag may hold unquoted.
var webAgentColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// scriptTag is the line for the developer's pages, in the agent's color.
func (p *webAgentPlan) scriptTag(appURL string) string {
	color := ""
	if config, err := readWebAgentConfig(filepath.Join(p.dir, "agent.json")); err == nil {
		if value, _ := config["color"].(string); webAgentColor.MatchString(value) {
			color = ` data-color="` + value + `"`
		}
	}
	return fmt.Sprintf(`<script src="%s/agent.js"%s defer></script>`, strings.TrimRight(appURL, "/"), color)
}

func (p *webAgentPlan) printStopped(title string, err error) int {
	code := printErr(title, err)
	// Its own line: printErr shows an API problem without the text around it.
	if !jsonOutput {
		_, _ = fmt.Fprintf(osStderr, "The agent's files are in %s. Run the same command again to continue from here.\n", p.dir)
	}
	return code
}

// reserveApp creates the app, or reads the one this directory deploys, and
// links the directory to it.
func (p *webAgentPlan) reserveApp(ctx context.Context, client *api.Client) (string, string, error) {
	if p.linked != "" {
		app, err := client.GetApp(ctx, p.linked)
		if err == nil {
			return p.linked, canonicalAppURL(app), nil
		}
		if !isNotFound(err) {
			return "", "", err
		}
		p.name = p.linked // deleted since: create it again
	}
	public := false
	req := buildCreateRequest(p.name, shapeApp, "", &public, nil)
	var app api.AppResponse
	slug, unavailable, err := createOrFetchAppWithAlternatives(ctx, client, req, req, p.dir, func(string) bool { return false }, &public, nil, nil, &app)
	if errors.Is(err, errDeployToAlternativeDeclined) {
		return "", "", fmt.Errorf("the name %s is taken and you already have an app named %s; pick another name", p.name, slug)
	}
	if err != nil {
		return "", "", err
	}
	printSlugAlternativeNotice(p.name, slug, unavailable)
	if err := rememberInitApp(p.dir, slug); err != nil {
		return "", "", fmt.Errorf("link %s to %s: %w", p.dir, slug, err)
	}
	if app.Slug == "" {
		app.Slug = slug
	}
	return slug, canonicalAppURL(app), nil
}

// setupGateway stores the key, caps the integration and binds it to the app.
func (p *webAgentPlan) setupGateway(ctx context.Context, client *api.Client, result *webAgentResult) error {
	setup := addAIProviders[webAgentProvider]
	origin, err := setup.origin("")
	if err != nil {
		return err
	}
	applied, err := addAIPlan{app: result.App, provider: webAgentProvider, integrationID: p.integrationID, name: webAgentIntegrationName(result.App),
		origin: origin, prefixes: setup.prefixes, key: p.key, keyExplicit: p.keyExplicit, setEnv: true}.apply(ctx, client)
	if err != nil {
		return err
	}
	result.IntegrationID = applied.IntegrationID
	offer, err := findOutboundIntegration(ctx, client, applied.IntegrationID)
	if err != nil {
		return fmt.Errorf("read the integration's caps: %w", err)
	}
	result.DailyCostLimitMillicents, result.VisitorDailyTokenLimit = offer.AIDailyCostLimitMillicents, offer.AIUserDailyTokenLimit
	setCost := p.costNamed || offer.AIDailyCostLimitMillicents == nil
	setTokens := p.tokensNamed || offer.AIUserDailyTokenLimit == nil
	if p.integrationID != "" || !setCost && !setTokens {
		return nil
	}
	policy := currentOutboundAIPolicy(offer)
	if setCost {
		policy.DailyCostLimitMillicents = &p.dailyCost
	}
	if setTokens {
		policy.UserDailyTokenLimit = &p.visitorTokens
	}
	// The log holds metadata, not messages, and is what lists each answer's
	// calls and tools in `gregale ai traces`.
	policy.RequestLogEnabled = true
	if err := client.SetOutboundIntegrationAIPolicy(ctx, applied.IntegrationID, policy); err != nil {
		return fmt.Errorf("set the agent's caps: %w", err)
	}
	result.DailyCostLimitMillicents, result.VisitorDailyTokenLimit = policy.DailyCostLimitMillicents, policy.UserDailyTokenLimit
	return nil
}

// ensureWebAgentSecret gives the app a signing secret and keeps the one it
// has: a new one would end every open conversation.
func ensureWebAgentSecret(ctx context.Context, client *api.Client, slug string) error {
	existing, err := client.ListSecretsWithScope(ctx, slug, "")
	if err != nil {
		return err
	}
	if slices.ContainsFunc(existing.Secrets, func(s api.AppSecretResponse) bool { return s.Key == webAgentSecret }) {
		return nil
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	return client.SetSecretWithScope(ctx, slug, webAgentSecret, hex.EncodeToString(secret), "")
}

// deployWebAgent runs the ordinary deploy.
var deployWebAgent = func(dir, slug string) int {
	return printOneDocument(func() int {
		// A paid plan's default rollout starts a redeploy at 1% of traffic, so a
		// rerun would report a site or prompt that visitors do not get yet.
		return cmdDeployTarball([]string{"--path", dir, "--name", slug, "--no-require-authn", "--rollout", "immediate"})
	})
}

// printOneDocument holds back what run prints under --json, so the command
// prints only its own result. When run fails, its receipt is the result: it
// is the only place a failed build is explained.
func printOneDocument(run func() int) int {
	if !jsonOutput {
		return run()
	}
	out := osStdout
	var receipt bytes.Buffer
	osStdout = &receipt
	defer func() { osStdout = out }()
	code := run()
	if code != 0 {
		_, _ = out.Write(receipt.Bytes())
	}
	return code
}

// webAgentDollars drops the digits below a cent when they are zero.
func webAgentDollars(millicents int64) string {
	return strings.TrimSuffix(formatMillicentsUSD(millicents), "000")
}

func (p *webAgentPlan) printReady(result webAgentResult) {
	out := osStdout
	PrintOK(out, "Your agent is live: %s", result.URL)
	if p.learned != nil {
		_, _ = fmt.Fprintf(out, "It has read %d pages of %s and answers from them. Refresh them: gregale agent knowledge import\n", p.learned.Pages, p.learned.URL)
	}
	_, _ = fmt.Fprintf(out, "\nPut it on your site with one line:\n  %s\n", result.ScriptTag)
	if len(p.sites) == 0 {
		_, _ = fmt.Fprintf(out, "  First name the site and deploy again: add it to allowed_origins in %s. localhost works already.\n", filepath.Join(p.dir, "agent.json"))
	}
	_, _ = fmt.Fprintln(out, "WordPress, Shopify, Webflow, React, desktop and mobile: https://gregale.dev/docs/add-agent-to-site")
	switch {
	case p.supplied != nil:
		p.supplied.printCaps(out, result)
	case result.DailyCostLimitMillicents != nil:
		_, _ = fmt.Fprintf(out, "\n%s stops at %s a day", map[bool]string{true: "It", false: "Its integration, with every app that uses it,"}[p.integrationID == ""], webAgentDollars(*result.DailyCostLimitMillicents))
		if result.VisitorDailyTokenLimit != nil {
			_, _ = fmt.Fprintf(out, ", and at %d tokens a day per visitor", *result.VisitorDailyTokenLimit)
		}
		_, _ = fmt.Fprintf(out, ".\n  Change it: gregale ai policy %s --daily-cost 25\n", result.IntegrationID)
	default:
		_, _ = fmt.Fprintf(out, "\nThis integration has no daily cost cap, and anyone can open the agent.\n  Set one: gregale ai policy %s --daily-cost 5\n", result.IntegrationID)
	}
	_, _ = fmt.Fprintf(out, "  See who uses it: gregale ai users %s\n", result.IntegrationID)
	_, _ = fmt.Fprintf(out, "\nMake it yours: edit agent.md and knowledge/ in %s, then run there:\n  gregale deploy --rollout immediate\n", p.dir)
}
