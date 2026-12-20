package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgressetup"
)

// `gregale auth init` (ADR-1190 amendment "Quickstart") sets Auth up for the
// project in the current directory: it creates (after confirming) or reuses
// a managed database and an Auth app, then adds @gregale/auth, a sign-in
// flow on the hosted pages and the Auth URL to the project. It never
// overwrites a file: one that exists is skipped and reported.

const authInitUsage = "usage: gregale auth init [NAME] [--database DATABASE] [--framework next|react|html|node|python] [--dir DIR] [--site-url URL] [--region REGION] [--email-provider resend|postmark|gregale --email-from FROM --email-api-key-stdin] [--typescript] [--src] [--next-major N] [--fastapi] [--esm] [--yes] [--dry-run] [--no-write] [--local [--port N]]"

// authProject is what init found in the project directory.
type authProject struct {
	Framework  string `json:"framework"`
	TypeScript bool   `json:"typescript"`
	// Base is the directory the files go under ("" or "src" for Next.js and
	// Node; where index.html is for plain HTML).
	Base      string `json:"-"`
	NextMajor int    `json:"-"`
	ESM       bool   `json:"-"`
	FastAPI   bool   `json:"-"`
	DevURL    string `json:"-"`
}

// authFile is one file init adds. Action: create, exists (skipped) or
// written. Content is reported only with --no-write.
type authFile struct {
	Path   string `json:"path"`
	Action string `json:"action"`
	// Existing is the file that already takes Path's place under another
	// extension or edge name (middleware.js for proxy.ts).
	Existing string `json:"existing,omitempty"`
	Content  string `json:"content,omitempty"`
}

// authEnvChange is the Auth URL in the project's env file. Action: add,
// present, or differs (left alone; the file has another value).
type authEnvChange struct {
	File   string `json:"file"`
	Key    string `json:"key"`
	Value  string `json:"value"`
	Action string `json:"action"`
}

// authDependency is the SDK in the project's manifest. Action: add,
// present, or manual (Instruction says what to run).
type authDependency struct {
	File        string `json:"file,omitempty"`
	Name        string `json:"name,omitempty"`
	Action      string `json:"action"`
	Instruction string `json:"instruction,omitempty"`
}

type authInitResource struct {
	Name   string `json:"name"`
	ID     string `json:"id,omitempty"`
	Action string `json:"action"` // create, reuse or none
}

type authInitResult struct {
	App       authInitResource `json:"app"`
	Database  authInitResource `json:"database"`
	URL       string           `json:"url,omitempty"`
	Issuer    string           `json:"issuer,omitempty"`
	Framework string           `json:"framework"`
	SiteURL   string           `json:"site_url"`
	Cost      string           `json:"cost,omitempty"`
	// Email is the Auth app's email provider (resend, postmark) or "none":
	// without one, sign-up confirmations, password resets and magic links
	// fail with email_provider_unconfigured.
	Email      string         `json:"email,omitempty"`
	Files      []authFile     `json:"files"`
	Env        *authEnvChange `json:"env,omitempty"`
	Dependency authDependency `json:"dependency"`
	DryRun     bool           `json:"dry_run,omitempty"`
	NextSteps  []string       `json:"next_steps"`
	// redirectStep asks to allow the sign-in return URL on a reused app.
	redirectStep string
	// emailStep asks for an email provider when people must confirm their
	// address and none is set up.
	emailStep string
	// local wires the project to gregale auth dev; devCommand starts it
	// with the port and site URL the project was wired for.
	local      bool
	devCommand string
}

type authInitOptions struct {
	name, database, framework, dir, siteURL, region string
	emailProvider, emailFrom, emailAPIKey           string
	yes, dryRun, noWrite, typescript, src, fastapi  bool
	esm, local                                      bool
	nextMajor, port                                 int
}

func cmdAuthInit(args []string) int {
	opts, ok := parseAuthInitFlags(args)
	if !ok {
		return 1
	}
	project, err := detectAuthProject(opts.dir, opts.framework)
	if err != nil {
		return printErr("Could not tell the project's framework", err)
	}
	project = overrideAuthProject(project, opts)
	if opts.name == "" {
		opts.name = defaultAuthAppName(opts.dir)
	}
	if opts.siteURL == "" {
		opts.siteURL = project.DevURL
	}
	if !api.ValidAppSlug(opts.name) || !authRedirectURL(opts.siteURL) {
		PrintUsage(os.Stderr, authInitUsage, "auth")
		return 1
	}
	if opts.local {
		return localAuthInit(opts, project)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	result, existing, code := planAuthInit(ctx, client, opts, project)
	if code != 0 {
		return code
	}
	if opts.dryRun {
		return printAuthInit(result)
	}
	if code := confirmAuthInit(result, opts.yes); code != 0 {
		return code
	}
	if code := provisionAuthInit(ctx, client, opts, &result, existing); code != 0 {
		return code
	}
	if err := wireAuthProject(opts.dir, project, &result, !opts.noWrite); err != nil {
		return printErr("Auth is deployed, but wiring the project failed", err)
	}
	return printAuthInit(result)
}

func parseAuthInitFlags(args []string) (authInitOptions, bool) {
	fs := newFlagSet("auth init", flag.ContinueOnError)
	database := fs.String("database", "", "existing managed PostgreSQL name or ID (default: reuse or create NAME-db)")
	framework := fs.String("framework", "", "next, react, html, node or python (default: detected)")
	dir := fs.String("dir", ".", "project directory")
	siteURL := fs.String("site-url", "", "application URL users return to after sign-in (default: the framework's local dev URL)")
	region := fs.String("region", "", "region for a new database (default: the platform default)")
	yes := fs.Bool("yes", false, "create the database and Auth app without asking")
	dryRun := fs.Bool("dry-run", false, "show what would be created and written, and change nothing")
	noWrite := fs.Bool("no-write", false, "set up Auth but return the project files instead of writing them")
	typescript := fs.Bool("typescript", false, "write TypeScript files (default: when tsconfig.json exists)")
	src := fs.Bool("src", false, "put Next.js or Node files under src/ (default: when the project uses src/)")
	nextMajor := fs.Int("next-major", 0, "Next.js major version (default: from package.json); 16 and later get proxy instead of middleware")
	fastapi := fs.Bool("fastapi", false, "add the FastAPI dependency to the Python verifier (default: when FastAPI is a dependency)")
	esm := fs.Bool("esm", false, "the Node project is an ES module package (default: from package.json)")
	local := fs.Bool("local", false, "wire the project to gregale auth dev on localhost instead of creating anything")
	port := fs.Int("port", 0, fmt.Sprintf("with --local: the port gregale auth dev listens on (default %d)", authDevDefaultPort))
	emailProvider := fs.String("email-provider", "", "email provider for a new Auth app: resend, postmark, or gregale (no API key) (without one, sign-up confirmations and password resets fail)")
	emailFrom := fs.String("email-from", "", "with --email-provider: sender address, or a display name with the address in angle brackets")
	emailKeyStdin := fs.Bool("email-api-key-stdin", false, "with --email-provider: read the provider API key from stdin (prompted on a terminal; pass --yes when piping it)")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() > 1 {
		if err == nil {
			PrintUsage(os.Stderr, authInitUsage, "auth")
		}
		return authInitOptions{}, false
	}
	opts := authInitOptions{name: fs.Arg(0), database: strings.TrimSpace(*database), framework: *framework, dir: *dir, siteURL: *siteURL, region: strings.TrimSpace(*region), yes: *yes, dryRun: *dryRun, noWrite: *noWrite, typescript: *typescript, src: *src, nextMajor: *nextMajor, fastapi: *fastapi, esm: *esm, local: *local, port: *port}
	if opts.local && opts.port == 0 {
		opts.port = authDevDefaultPort
	}
	if *emailProvider != "" || *emailFrom != "" || *emailKeyStdin {
		if opts.local {
			PrintUsage(os.Stderr, authInitUsage, "auth")
			return authInitOptions{}, false
		}
		email := authCreateOptions{}
		if err := authEmailSettings(&email, *emailProvider, *emailFrom, *emailKeyStdin); err != nil {
			printErr("Invalid email settings", err)
			return authInitOptions{}, false
		}
		opts.emailProvider, opts.emailFrom, opts.emailAPIKey = email.emailProvider, email.emailFrom, email.emailAPIKey
	}
	if (opts.framework != "" && !authFrameworks[opts.framework]) || opts.nextMajor < 0 || (opts.local && (opts.database != "" || opts.region != "" || opts.yes)) ||
		(!opts.local && opts.port != 0) || opts.port < 0 || opts.port > 65535 {
		PrintUsage(os.Stderr, authInitUsage, "auth")
		return authInitOptions{}, false
	}
	return opts, true
}

// localAuthInit wires the project to the local Auth app (gregale auth dev,
// ADR-20261129091127) without an account or any resource.
func localAuthInit(opts authInitOptions, project authProject) int {
	origin := fmt.Sprintf("http://localhost:%d", opts.port)
	// auth dev must listen where the project points, and send sign-ins back
	// to the site URL init used; both default to the same values there.
	dev := "gregale auth dev"
	if opts.port != authDevDefaultPort {
		dev += fmt.Sprintf(" --port %d", opts.port)
	}
	// auth dev detects the project again without --framework, so the site
	// URL and directory init used are always named.
	if opts.dir != "" && opts.dir != "." {
		dev += " --dir " + authDevArg(opts.dir)
	}
	dev += " --site-url " + authDevArg(opts.siteURL)
	result := authInitResult{
		App: authInitResource{Name: "gregale auth dev", Action: "local"}, Database: authInitResource{Action: "none"},
		URL: origin, Issuer: origin + "/auth/v1", Framework: project.Framework, SiteURL: opts.siteURL, DryRun: opts.dryRun, local: true, devCommand: dev,
	}
	if err := wireAuthProject(opts.dir, project, &result, !opts.noWrite && !opts.dryRun); err != nil {
		return printErr("Wiring the project failed", err)
	}
	return printAuthInit(result)
}

var authFrameworks = map[string]bool{"next": true, "react": true, "html": true, "node": true, "python": true}

var authDevURLs = map[string]string{"next": "http://localhost:3000", "react": "http://localhost:5173", "html": "http://localhost:8080", "node": "http://localhost:3000", "python": "http://localhost:8000"}

// defaultAuthAppName is the project directory's name with -auth, as a slug.
func defaultAuthAppName(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "auth"
	}
	slug := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(filepath.Base(abs)), "-"), "-")
	if len(slug) > 40 {
		slug = strings.Trim(slug[:40], "-")
	}
	if slug == "" || !api.ValidAppSlug(slug+"-auth") {
		return "auth"
	}
	return slug + "-auth"
}

type authPackageJSON struct {
	Type            string            `json:"type"`
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
}

func (p authPackageJSON) dep(name string) (string, bool) {
	if v, ok := p.Dependencies[name]; ok {
		return v, true
	}
	v, ok := p.DevDependencies[name]
	return v, ok
}

func authPathExists(dir string, name string) bool {
	_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name)))
	return err == nil
}

// detectAuthProject reads the project directory: package.json dependencies
// (next; vite with react; otherwise Node), Python manifests, or index.html.
// framework, when given, overrides the detection.
func detectAuthProject(dir, framework string) (authProject, error) {
	var pkg authPackageJSON
	hasPackage := false
	if raw, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		if err := json.Unmarshal(raw, &pkg); err != nil {
			return authProject{}, fmt.Errorf("read package.json: %w", err)
		}
		hasPackage = true
	}
	python := authPathExists(dir, "pyproject.toml") || authPathExists(dir, "requirements.txt") || authPathExists(dir, "setup.py")
	html := authPathExists(dir, "index.html") || authPathExists(dir, "public/index.html")
	if framework == "" {
		_, next := pkg.dep("next")
		_, vite := pkg.dep("vite")
		_, react := pkg.dep("react")
		switch {
		case next:
			framework = "next"
		case vite && react:
			framework = "react"
		case react:
			return authProject{}, errors.New("found React without Vite (such as Create React App), which init does not wire; pass --framework html or wire @gregale/auth by hand")
		case python:
			// A Python app with a package.json for frontend assets is still Python.
			framework = "python"
		case hasPackage:
			framework = "node"
		case html:
			framework = "html"
		default:
			return authProject{}, errors.New("found no package.json, Python project or index.html; pass --framework next|react|html|node|python")
		}
	}
	project := authProject{Framework: framework, TypeScript: authPathExists(dir, "tsconfig.json"), ESM: pkg.Type == "module", DevURL: authDevURLs[framework]}
	switch framework {
	case "next":
		if authPathExists(dir, "src/app") || (!authPathExists(dir, "app") && authPathExists(dir, "src")) {
			project.Base = "src"
		}
		version, _ := pkg.dep("next")
		project.NextMajor = leadingNumber(version)
	case "node":
		if authPathExists(dir, "src") {
			project.Base = "src"
		}
	case "html":
		if !authPathExists(dir, "index.html") && authPathExists(dir, "public/index.html") {
			project.Base = "public"
		}
	case "python":
		project.TypeScript = false
		project.FastAPI = authPythonMentions(dir, "fastapi")
	}
	return project, nil
}

// overrideAuthProject applies --typescript, --src, --next-major, --fastapi
// and --esm, for a directory that does not hold the project (the MCP setup
// tool's).
func overrideAuthProject(project authProject, opts authInitOptions) authProject {
	if opts.typescript && project.Framework != "python" {
		project.TypeScript = true
	}
	if opts.src && (project.Framework == "next" || project.Framework == "node") {
		project.Base = "src"
	}
	if opts.nextMajor > 0 && project.Framework == "next" {
		project.NextMajor = opts.nextMajor
	}
	if opts.fastapi && project.Framework == "python" {
		project.FastAPI = true
	}
	if opts.esm && project.Framework == "node" {
		project.ESM = true
	}
	return project
}

var authScriptExtensions = []string{".ts", ".tsx", ".js", ".jsx", ".mjs"}

// authPathTaken returns the existing file that takes name's place: the same
// path under any script extension, and for Next.js either edge file
// (middleware or proxy), since Next.js refuses two of either.
func authPathTaken(dir, name string) (string, bool) {
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	stems := []string{stem}
	if base := path.Base(stem); base == "middleware" || base == "proxy" {
		stems = []string{path.Join(path.Dir(stem), "middleware"), path.Join(path.Dir(stem), "proxy")}
	}
	exts := []string{ext}
	for _, script := range authScriptExtensions {
		if ext == script {
			exts = authScriptExtensions
		}
	}
	for _, candidate := range stems {
		for _, e := range exts {
			if authPathExists(dir, candidate+e) {
				return candidate + e, true
			}
		}
	}
	return "", false
}

// leadingNumber is the major version in a range such as ^16.0.1, or 0.
func leadingNumber(version string) int {
	digits := regexp.MustCompile(`\d+`).FindString(version)
	n, _ := strconv.Atoi(digits)
	return n
}

// authPythonMentions reports a dependency named at the start of a
// requirements line or quoted, as in pyproject.toml's dependencies list.
func authPythonMentions(dir, name string) bool {
	for _, manifest := range []string{"requirements.txt", "pyproject.toml"} {
		raw, err := os.ReadFile(filepath.Join(dir, manifest))
		if err == nil && regexp.MustCompile(`(?im)(^\s*|["'])`+regexp.QuoteMeta(name)+`\b`).Match(raw) {
			return true
		}
	}
	return false
}

// authInitExisting is what planning found and provisioning reuses.
type authInitExisting struct {
	database api.ManagedPostgresDatabase
}

// planAuthInit decides what to create or reuse without changing anything.
func planAuthInit(ctx context.Context, client *api.Client, opts authInitOptions, project authProject) (authInitResult, authInitExisting, int) {
	result := authInitResult{Framework: project.Framework, SiteURL: opts.siteURL, DryRun: opts.dryRun}
	result.App = authInitResource{Name: opts.name, Action: "create"}
	var existing authInitExisting
	app, err := client.GetApp(ctx, opts.name)
	switch {
	case err == nil:
		if opts.database != "" || opts.region != "" {
			return result, existing, printErr("Auth app exists", fmt.Errorf("%s already exists with its own database, so --database and --region do not apply; drop them, or choose another NAME", opts.name))
		}
		// Email settings of an existing app change through auth config,
		// which init does not run: refuse rather than drop them.
		if opts.emailProvider != "" {
			return result, existing, printErr("Auth app exists", fmt.Errorf("%s already exists, so init does not change its email provider; drop the --email flags and run: printf '%%s' \"$API_KEY\" | gregale auth config %s --email-provider %s --email-from %q --email-api-key-stdin", opts.name, opts.name, opts.emailProvider, opts.emailFrom))
		}
		code := reuseAuthApp(ctx, app, &result, authSignInReturn(project, opts.siteURL))
		if code != 0 {
			return result, existing, code
		}
		result.Database = authInitResource{Action: "none"}
	case isNotFound(err):
		result.Email = authFirstNonEmpty(opts.emailProvider, "none")
		if opts.emailProvider == "" {
			result.emailStep = authEmailStep(opts.name)
		}
		// A full plan refuses the Auth app only after a new database was
		// made and waited for, so it is checked first.
		if account, err := client.Whoami(ctx); err != nil {
			return result, existing, printErr("Could not read your plan", err)
		} else if err := authAppRoom(account); err != nil {
			// One Auth app runs outside the deployed apps; only when the
			// account already has it does a full plan refuse another.
			apps, listErr := client.ListApps(ctx)
			if listErr != nil {
				return result, existing, printErr("Could not list your apps", listErr)
			}
			if hasExemptAuthApp(apps) {
				return result, existing, printErr("No room for the Auth app", err)
			}
		}
		db, code := planAuthDatabase(ctx, client, opts, &result)
		if code != 0 {
			return result, existing, code
		}
		existing.database = db
	default:
		return result, existing, printErr("Could not look up the Auth app", err)
	}
	// What wiring would change, read-only, for the dry run and the question.
	planned := result
	if planned.URL == "" {
		planned.URL = "<Auth app URL>"
	}
	if err := wireAuthProject(opts.dir, project, &planned, false); err != nil {
		return result, existing, printErr("Could not read the project", err)
	}
	for i := range planned.Files {
		planned.Files[i].Content = ""
	}
	planned.URL = result.URL
	return planned, existing, 0
}

// authSignInReturn is the URL the generated code asks the hosted pages to
// return to: Next.js's /sign-in page, else the site itself.
func authSignInReturn(project authProject, siteURL string) string {
	if project.Framework == "next" {
		return strings.TrimSuffix(siteURL, "/") + "/sign-in"
	}
	return siteURL
}

// reuseAuthApp accepts an existing app only when it answers as an Auth app.
func reuseAuthApp(ctx context.Context, app api.AppResponse, result *authInitResult, returnURL string) int {
	settings, err := fetchAuthSettings(ctx, app)
	if err != nil {
		return printErr("App exists but is not a running Auth app", fmt.Errorf("%s: %w; choose another NAME, or finish it with gregale auth create %s --database DATABASE --site-url URL --resume", app.Slug, err, app.Slug))
	}
	external, _ := authExternalOrigin(app)
	result.App = authInitResource{Name: app.Slug, ID: app.ID, Action: "reuse"}
	result.URL, result.Issuer = external, authSigningIssuer(settings, external+"/auth/v1")
	if warning := authIssuerMoved(settings, external+"/auth/v1"); warning != "" {
		PrintWarn(osStderr, "%s", warning)
	}
	if !authAllowsRedirect(settings, returnURL) {
		result.redirectStep = fmt.Sprintf("Allow %s to receive sign-ins: gregale auth config %s --redirect-urls %s", returnURL, app.Slug, strings.Join(append(append([]string{}, settings.RedirectURLs...), returnURL), ","))
	}
	result.Email = authFirstNonEmpty(settings.Email.Provider, "none")
	if authNeedsEmailProvider(settings) {
		result.emailStep = authEmailStep(app.Slug)
	}
	return 0
}

// authNeedsEmailProvider reports an Auth app whose people must confirm
// their address (sign-up open, no autoconfirm) while it has no provider to
// send the confirmation: every email sign-up fails.
func authNeedsEmailProvider(settings authPublicSettings) bool {
	return !settings.Email.Configured && settings.Signup.Enabled && !settings.Signup.Autoconfirm
}

// authEmailStep is the next step that sets up an email provider.
func authEmailStep(app string) string {
	return fmt.Sprintf("Add an email provider before anyone signs up: until then sign-up confirmations, password resets and magic links fail (email_provider_unconfigured). printf '%%s' \"$RESEND_API_KEY\" | gregale auth config %s --email-provider resend --email-from 'App <auth@your-domain>' --email-api-key-stdin (or postmark; see Email in docs/application-auth.md)", app)
}

// authAllowsRedirect mirrors the hosted pages' allowedRedirect: the target
// is the site URL or an allowed redirect URL, or lies under one's path at a
// segment boundary on the same origin.
func authAllowsRedirect(settings authPublicSettings, target string) bool {
	t, err := url.Parse(target)
	if err != nil {
		return false
	}
	targetPath := t.Path
	if targetPath == "" {
		targetPath = "/"
	}
	for _, base := range append([]string{settings.SiteURL}, settings.RedirectURLs...) {
		b, err := url.Parse(base)
		if err != nil || b.Scheme != t.Scheme || b.Host != t.Host {
			continue
		}
		basePath := b.Path
		if basePath == "" {
			basePath = "/"
		}
		if targetPath == basePath || strings.HasPrefix(targetPath, strings.TrimSuffix(basePath, "/")+"/") {
			return true
		}
	}
	return false
}

// planAuthDatabase finds the named database (or NAME-db), or plans creating
// NAME-db within the plan's managed PostgreSQL allowance.
func planAuthDatabase(ctx context.Context, client *api.Client, opts authInitOptions, result *authInitResult) (api.ManagedPostgresDatabase, int) {
	reference := opts.database
	if reference == "" {
		reference = opts.name + "-db"
	}
	list, err := client.ListManagedPostgresDatabases(ctx)
	if err != nil {
		return api.ManagedPostgresDatabase{}, printErr("Could not list managed PostgreSQL databases", err)
	}
	db, found, err := postgressetup.FindDatabase(list.Items, reference)
	if err != nil {
		return db, printErr("Could not resolve PostgreSQL database", err)
	}
	if found {
		result.Database = authInitResource{Name: db.Name, ID: db.ID, Action: "reuse"}
		return db, 0
	}
	if opts.database != "" {
		return db, printErr("Could not resolve PostgreSQL database", fmt.Errorf("no managed PostgreSQL database is named %q", opts.database))
	}
	account, err := client.Whoami(ctx)
	if err != nil {
		return db, printErr("Could not read your plan", err)
	}
	cost, err := authDatabaseCost(api.Plan(account.Plan), list.Items)
	if err != nil {
		return db, printErr("Cannot create a database", err)
	}
	result.Database = authInitResource{Name: reference, Action: "create"}
	result.Cost = cost
	return db, 0
}

// hasExemptAuthApp reports whether the account already runs the one Auth app
// that is not counted against its deployed apps (ADR-20261206194000).
func hasExemptAuthApp(apps []api.AppResponse) bool {
	for _, app := range apps {
		if app.ManagedKind == "auth" && app.Status != "deleted" {
			return true
		}
	}
	return false
}

// authAppRoom reports why the account cannot deploy one more ordinary app,
// or nil. A first Auth app needs no room (hasExemptAuthApp). Init creates the app through
// POST /v1/apps with no organization or project, so apid counts it against
// the personal quota, which is the count and limit Whoami reports.
func authAppRoom(account api.AccountResponse) error {
	limit := account.Limits.DeployedApps
	if limit > 0 && account.AppCount >= limit {
		return fmt.Errorf("the %s plan allows %d deployed apps and %d are in use; delete one (gregale app delete NAME) or change plan (gregale billing plan PLAN)", account.Plan, limit, account.AppCount)
	}
	return nil
}

// authDatabaseCost describes what a new development database uses of the
// plan, or why the plan cannot hold one.
func authDatabaseCost(plan api.Plan, databases []api.ManagedPostgresDatabase) (string, error) {
	limits, ok := api.ManagedPostgresLimitsFor(plan)
	if !ok {
		return "", fmt.Errorf("plan %q is unknown; pass --database with an existing database", plan)
	}
	if !api.ManagedPostgresIncluded(plan) {
		return "", fmt.Errorf("the %s plan includes no managed PostgreSQL; change plan with gregale billing plan hobby, or pass --database", plan)
	}
	inUse := 0
	for _, db := range databases {
		if db.State != "deleted" {
			inUse++
		}
	}
	if inUse >= limits.DatabasesMax {
		return "", fmt.Errorf("the %s plan includes %d managed database(s) and %d exist; pass --database with one of them", plan, limits.DatabasesMax, inUse)
	}
	return fmt.Sprintf("a development database that scales to zero when idle; the %s plan includes %d database(s) (%d in use), %d GiB of storage and %d compute-unit hours a month across them, then %s per compute-unit hour if compute overage is on",
		plan, limits.DatabasesMax, inUse, limits.StorageLimitBytes>>30, limits.MonthlyComputeUnitSeconds/3600, formatMillicentsUSD(api.ManagedPostgresOverageMillicentsPerComputeUnitHour)), nil
}

// confirmAuthInit shows what will be created and asks, unless --yes.
func confirmAuthInit(result authInitResult, yes bool) int {
	if result.App.Action != "create" && result.Database.Action != "create" {
		return 0
	}
	if yes {
		return 0
	}
	w := osStderr
	_, _ = fmt.Fprintln(w, "gregale auth init will:")
	if result.Database.Action == "create" {
		_, _ = fmt.Fprintf(w, "  create managed PostgreSQL %q: %s\n", result.Database.Name, result.Cost)
	} else {
		_, _ = fmt.Fprintf(w, "  use managed PostgreSQL %q\n", result.Database.Name)
	}
	_, _ = fmt.Fprintf(w, "  create and deploy the Auth app %q (one app on your plan; it parks when idle), returning sign-ins to %s\n", result.App.Name, result.SiteURL)
	if result.Email == "none" {
		_, _ = fmt.Fprintln(w, "  with no email provider: sign-up confirmations and password resets fail until you add one (--email-provider)")
	} else if result.Email != "" {
		_, _ = fmt.Fprintf(w, "  send its email with %s\n", result.Email)
	}
	added := 0
	for _, file := range result.Files {
		if file.Action == "create" {
			added++
		}
	}
	_, _ = fmt.Fprintf(w, "  add %d file(s) to this project; existing files are kept\n", added)
	return confirmYesNo("Continue?", "--yes", "creating the database and Auth app")
}

// provisionAuthInit creates the database and Auth app the plan names.
func provisionAuthInit(ctx context.Context, client *api.Client, opts authInitOptions, result *authInitResult, existing authInitExisting) int {
	if result.App.Action != "create" {
		return 0
	}
	db := existing.database
	if result.Database.Action == "create" {
		scaleToZero := true
		// The key is new for each run (retries inside the run share it), so a
		// database deleted since an earlier run is never replayed.
		nonce := make([]byte, 16)
		_, _ = rand.Read(nonce)
		created, err := client.CreateManagedPostgresDatabase(api.ContextWithIdempotencyKey(ctx, addResourceIdempotencyKey("auth-init-db", result.Database.Name, hex.EncodeToString(nonce))), api.CreateManagedPostgresDatabaseRequest{
			Name: result.Database.Name, Region: defaultPostgresRegion(ctx, client, opts.region), ServiceClass: "development", ScaleToZero: &scaleToZero,
		})
		if err != nil {
			return printErr("Could not create managed PostgreSQL database", err)
		}
		db = created
		if !jsonOutput {
			PrintOK(osStderr, "Creating managed PostgreSQL %s (this can take a few minutes)", db.Name)
		}
	}
	db, err := waitForManagedPostgresDatabase(ctx, client, db, 10*time.Minute)
	if err != nil {
		return printErr("Database unavailable", err)
	}
	result.Database.ID = db.ID
	authOpts := authCreateOptions{database: db.ID, scope: api.DefaultEnvScope, siteURL: result.SiteURL, emailProvider: opts.emailProvider, emailFrom: opts.emailFrom, emailAPIKey: opts.emailAPIKey}
	// Deploy progress goes to stderr so stdout carries only init's result.
	saved := osStdout
	osStdout = osStderr
	external, code := deployAuthApp(ctx, client, result.App.Name, db.ID, authOpts, false)
	osStdout = saved
	if code != 0 {
		if result.Database.Action == "create" {
			PrintWarn(osStderr, "Managed PostgreSQL %s was created and is kept: rerun with --database %s, or delete it with gregale postgres delete %s", db.Name, db.Name, db.Name)
		}
		return code
	}
	result.URL, result.Issuer = external, external+"/auth/v1"
	return 0
}

// wireAuthProject renders the files with the Auth URL and writes those that
// do not exist, adds the Auth URL to the env file and the SDK to the
// manifest. Without write it only reports, with each file's content.
func wireAuthProject(dir string, project authProject, result *authInitResult, write bool) error {
	result.Files = authProjectFiles(project, result.URL)
	for i := range result.Files {
		file := &result.Files[i]
		target := filepath.Join(dir, filepath.FromSlash(file.Path))
		existing, taken := authPathTaken(dir, file.Path)
		switch {
		case taken:
			file.Action, file.Content = "exists", ""
			if existing != file.Path {
				file.Existing = existing
			}
		case !write:
			file.Action = "create"
		default:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(target, []byte(file.Content), 0o644); err != nil {
				return err
			}
			file.Action, file.Content = "written", ""
		}
	}
	env, err := authProjectEnv(dir, project, result.URL, write)
	if err != nil {
		return err
	}
	result.Env = env
	if result.Dependency, err = authProjectDependency(dir, project, write); err != nil {
		return err
	}
	result.NextSteps = authNextSteps(project, result)
	return nil
}

var authEnvKeys = map[string]string{"next": "NEXT_PUBLIC_GREGALE_AUTH_URL", "react": "VITE_GREGALE_AUTH_URL", "node": "GREGALE_AUTH_URL", "python": "GREGALE_AUTH_URL"}

// authProjectEnv adds the Auth URL to .env.local (Next.js, Vite) or .env
// (backends). Plain HTML has the URL in its script instead.
func authProjectEnv(dir string, project authProject, value string, write bool) (*authEnvChange, error) {
	key := authEnvKeys[project.Framework]
	if key == "" {
		return nil, nil
	}
	name := ".env"
	if project.Framework == "next" || project.Framework == "react" {
		name = ".env.local"
	}
	change := &authEnvChange{File: name, Key: key, Value: value, Action: "add"}
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		k, v, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "export "), "=")
		if !ok || strings.TrimSpace(k) != key {
			continue
		}
		change.Action = "differs"
		if strings.Trim(strings.TrimSpace(v), `"'`) == value {
			change.Action = "present"
		}
		return change, nil
	}
	if !write {
		return change, nil
	}
	content := string(raw)
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return change, os.WriteFile(filepath.Join(dir, name), []byte(content+key+"="+value+"\n"), 0o644)
}

// authProjectDependency adds @gregale/auth to package.json, or the Python
// SDK to requirements.txt; other manifests get an instruction.
func authProjectDependency(dir string, project authProject, write bool) (authDependency, error) {
	switch project.Framework {
	case "html":
		return authDependency{Action: "present", Instruction: "gregale-auth.js loads @gregale/auth from esm.sh"}, nil
	case "python":
		return authPythonDependency(dir, write)
	}
	dep := authDependency{File: "package.json", Name: "@gregale/auth", Action: "add"}
	manifest := filepath.Join(dir, "package.json")
	raw, err := os.ReadFile(manifest)
	if errors.Is(err, os.ErrNotExist) {
		dep.Action, dep.Instruction = "manual", "npm install @gregale/auth"
		return dep, nil
	}
	if err != nil {
		return dep, err
	}
	var pkg authPackageJSON
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return dep, err
	}
	if _, ok := pkg.dep("@gregale/auth"); ok {
		dep.Action = "present"
		return dep, nil
	}
	updated, ok := addPackageDependency(raw, "@gregale/auth", authSDKVersion)
	if !ok {
		dep.Action, dep.Instruction = "manual", "npm install @gregale/auth"
		return dep, nil
	}
	if write {
		return dep, os.WriteFile(manifest, updated, 0o644)
	}
	return dep, nil
}

var packageDependencies = regexp.MustCompile(`"dependencies"\s*:\s*\{`)

// addPackageDependency inserts name into package.json's dependencies in
// place, keeping the file's formatting; ok is false when it cannot.
func addPackageDependency(raw []byte, name, version string) ([]byte, bool) {
	text := string(raw)
	entry := strconv.Quote(name) + ": " + strconv.Quote(version)
	var out string
	if loc := packageDependencies.FindStringIndex(text); loc != nil {
		rest := text[loc[1]:]
		trimmed := strings.TrimLeft(rest, " \t\r\n")
		indent := "    "
		if i := strings.Index(rest, "\n"); i >= 0 && strings.TrimSpace(rest[:i]) == "" {
			line := rest[i+1:]
			indent = line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		}
		if strings.HasPrefix(trimmed, "}") {
			out = text[:loc[1]] + entry + trimmed
		} else {
			out = text[:loc[1]] + "\n" + indent + entry + "," + rest
		}
	} else {
		end := strings.LastIndex(text, "}")
		if end < 0 {
			return nil, false
		}
		head := strings.TrimRight(text[:end], " \t\r\n")
		separator := ","
		if strings.HasSuffix(head, "{") {
			separator = ""
		}
		out = head + separator + "\n  \"dependencies\": {\n    " + entry + "\n  }\n" + text[end:]
	}
	var check authPackageJSON
	if !json.Valid([]byte(out)) || json.Unmarshal([]byte(out), &check) != nil || check.Dependencies[name] != version {
		return nil, false
	}
	return []byte(out), true
}

func authPythonDependency(dir string, write bool) (authDependency, error) {
	dep := authDependency{File: "requirements.txt", Name: authPythonRequirement, Action: "add"}
	if authPythonMentions(dir, "gregale-sdk") {
		dep.Action = "present"
		return dep, nil
	}
	manifest := filepath.Join(dir, "requirements.txt")
	raw, err := os.ReadFile(manifest)
	if errors.Is(err, os.ErrNotExist) {
		return authDependency{Action: "manual", Instruction: "add " + authPythonRequirement + " to your dependencies (for example: uv add '" + authPythonRequirement + "')"}, nil
	}
	if err != nil || !write {
		return dep, err
	}
	content := string(raw)
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return dep, os.WriteFile(manifest, []byte(content+authPythonRequirement+"\n"), 0o644)
}

func authNextSteps(project authProject, result *authInitResult) []string {
	var steps []string
	if result.emailStep != "" {
		steps = append(steps, result.emailStep)
	}
	if result.redirectStep != "" {
		steps = append(steps, result.redirectStep)
	}
	switch {
	case result.Dependency.Action == "manual":
		steps = append(steps, "Install the SDK: "+result.Dependency.Instruction)
	case result.Dependency.Action == "add" && project.Framework == "python":
		steps = append(steps, "Install the SDK: pip install -r requirements.txt")
	case result.Dependency.Action == "add":
		steps = append(steps, "Install the SDK: npm install")
	}
	if result.Env != nil && result.Env.Action == "differs" {
		steps = append(steps, fmt.Sprintf("%s already sets %s to another value; set it to %s", result.Env.File, result.Env.Key, result.URL))
	}
	switch project.Framework {
	case "next":
		if edge := authEdgeFile(result.Files); edge != nil && edge.Action == "exists" {
			steps = append(steps, fmt.Sprintf("%s already exists, so init did not protect /dashboard: in it, verify the %s cookie with verifier from lib/gregale-auth-server and redirect to /sign-in when it is missing or invalid (see the Quickstart in docs/application-auth.md)", authFirstNonEmpty(edge.Existing, edge.Path), authTokenCookie))
		} else {
			steps = append(steps, "Run the app and open /dashboard: middleware sends you to /sign-in, which uses the hosted pages", "Protect more routes in config.matcher; read the user in server code with currentUser()")
		}
	case "react":
		steps = append(steps, "Wrap your app in <AuthProvider client={auth}> (from '@gregale/auth/react', auth from './auth'), then put <RequireAuth> around protected routes and <UserBadge /> in the header")
	case "html":
		steps = append(steps, `Add <script type="module" src="/gregale-auth.js"></script> to your pages and a <button data-gregale-sign-in>Sign in</button>`)
	case "node":
		env := authFirstNonEmpty(authEnvFileName(result), ".env")
		// The helper is .mjs in a CommonJS project, whose entry file can only
		// require, and before Node 22.12 can load the helper only with import().
		load := "import 'dotenv/config'"
		if !project.ESM && !project.TypeScript {
			load = fmt.Sprintf("require('dotenv/config') (before Node 22.12, load the helper with import('./%s').then(...), since CommonJS has no top-level await)", path.Join(project.Base, "gregale-auth.mjs"))
		}
		run := fmt.Sprintf("Run it with the Auth URL from %[1]s: node --env-file=%[1]s <your entry file> (Node 20.6+), or npm install dotenv and put %[2]s first in your entry file", env, load)
		if project.TypeScript {
			run = fmt.Sprintf("Run it with the Auth URL from %[1]s: pass it to your TypeScript runner (for example tsx --env-file=%[1]s <your entry file>), or npm install dotenv and put %[2]s first in your entry file", env, load)
		}
		steps = append(steps, "Use requireUser (Express) or verifyRequest (fetch handlers) from the gregale-auth module on your API routes", run)
	case "python":
		env := authFirstNonEmpty(authEnvFileName(result), ".env")
		// load_dotenv() finds the file from the calling module's directory, not
		// the working directory.
		dotenv := "from dotenv import load_dotenv; load_dotenv()"
		if env != ".env" {
			dotenv = fmt.Sprintf("from dotenv import load_dotenv, find_dotenv; load_dotenv(find_dotenv(%q))", env)
		}
		load := fmt.Sprintf("Load the Auth URL from %s before importing gregale_auth (pip install python-dotenv, then %s), or export GREGALE_AUTH_URL", env, dotenv)
		if project.FastAPI {
			load = fmt.Sprintf("Load the Auth URL from %[1]s when you run it locally (uvicorn --env-file %[1]s, which needs python-dotenv), or export GREGALE_AUTH_URL", env)
		}
		steps = append(steps, "Call verify_header (or current_user with FastAPI) from gregale_auth on your API routes", load)
	}
	if result.local {
		deploy := "When you are ready to deploy, run gregale auth init again without --local: it creates the Auth app and gives the URL to put in " + authFirstNonEmpty(authEnvFileName(result), "your env file")
		if project.Framework == "html" {
			// The script holds the URL itself, and init never overwrites it.
			deploy = "Before you deploy, delete gregale-auth.js and run gregale auth init again without --local: the script points at " + result.URL + " until it is rewritten with the Auth app's URL"
		}
		return append([]string{"Start the local Auth app in another terminal: " + authFirstNonEmpty(result.devCommand, "gregale auth dev") + " (sign in as anyone@app.test with code " + authDevTestCode + ")"}, append(steps, deploy)...)
	}
	if key := authEnvKeys[project.Framework]; key != "" {
		steps = append(steps, fmt.Sprintf("When you deploy the app to Gregale: gregale env set --app APP --plain %s=%s", key, result.URL))
	}
	steps = append(steps, fmt.Sprintf("Before going live, set the site URL: gregale auth config %s --site-url https://your.app", result.App.Name))
	return steps
}

func authEnvFileName(result *authInitResult) string {
	if result.Env == nil {
		return ""
	}
	return result.Env.File
}

// authEdgeFile is the Next.js middleware or proxy file among files.
func authEdgeFile(files []authFile) *authFile {
	for i, file := range files {
		if stem := strings.TrimSuffix(path.Base(file.Path), path.Ext(file.Path)); stem == "middleware" || stem == "proxy" {
			return &files[i]
		}
	}
	return nil
}

func authFirstNonEmpty(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

func printAuthInit(result authInitResult) int {
	if result.NextSteps == nil {
		result.NextSteps = []string{}
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	w := io.Writer(osStdout)
	if result.DryRun {
		_, _ = fmt.Fprintf(w, "Auth app %s: %s\n", result.App.Name, result.App.Action)
		if result.Database.Action != "none" {
			_, _ = fmt.Fprintf(w, "Database %s: %s\n", result.Database.Name, result.Database.Action)
		}
		if result.Cost != "" {
			_, _ = fmt.Fprintf(w, "  %s\n", result.Cost)
		}
	} else {
		PrintOK(w, "Auth is set up for this %s project", authFrameworkNames[result.Framework])
		_, _ = fmt.Fprintf(w, "  Auth app: %s (%s)\n  issuer:   %s\n", result.App.Name, result.URL, result.Issuer)
	}
	for _, file := range result.Files {
		if file.Existing != "" {
			_, _ = fmt.Fprintf(w, "  %-8s %s (as %s)\n", file.Action, file.Path, file.Existing)
			continue
		}
		_, _ = fmt.Fprintf(w, "  %-8s %s\n", file.Action, file.Path)
	}
	if result.Env != nil {
		_, _ = fmt.Fprintf(w, "  %-8s %s in %s\n", result.Env.Action, result.Env.Key, result.Env.File)
	}
	if result.Dependency.Name != "" {
		_, _ = fmt.Fprintf(w, "  %-8s %s in %s\n", result.Dependency.Action, result.Dependency.Name, result.Dependency.File)
	}
	if len(result.NextSteps) > 0 {
		_, _ = fmt.Fprintln(w, "Next:")
		for _, step := range result.NextSteps {
			_, _ = fmt.Fprintf(w, "  - %s\n", step)
		}
	}
	return 0
}

var authFrameworkNames = map[string]string{"next": "Next.js", "react": "React (Vite)", "html": "HTML", "node": "Node.js", "python": "Python"}

// authDevArg quotes an argument for a POSIX shell when it needs it: in
// single quotes, where nothing expands; an embedded quote closes the string,
// adds an escaped quote and reopens it.
func authDevArg(arg string) string {
	if arg != "" && strings.IndexFunc(arg, shellUnsafe) < 0 {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

// shellUnsafe reports a rune a POSIX shell may treat specially unquoted.
func shellUnsafe(r rune) bool {
	safe := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:@%+=,", r)
	return !safe
}
