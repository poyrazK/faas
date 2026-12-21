package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dataapi/clientgen"
)

// dataAPIEverydayUsage lists the verbs `gregale data-api` shows; the rest
// live under `data-api advanced` (ADR-20261129120500).
const dataAPIEverydayUsage = "usage: gregale data-api <create|deploy|delete|configure|status|health|diagnostics|usage|types|sync|policy|search|server-key|live|storage|hooks|dev|onboard|integrate|advanced>"

// dataAPIAdvancedVerbs run under `data-api advanced`. Their earlier
// top-level names keep dispatching, so scripts and CI do not break.
var dataAPIAdvancedVerbs = []string{"connect", "write-readiness", "write-check", "rotation", "transaction", "verify", "explain", "fixture", "migration", "install", "check", "diff", "refresh", "replay"}

func cmdDataAPIAdvanced(args []string) int {
	if len(args) == 0 || !slices.Contains(dataAPIAdvancedVerbs, args[0]) {
		PrintUsage(os.Stderr, "usage: gregale data-api advanced <"+strings.Join(dataAPIAdvancedVerbs, "|")+">", "data-api")
		return 1
	}
	return cmdDataAPI(args)
}

func cmdDataAPI(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, dataAPIEverydayUsage, "data-api")
		return 1
	}
	// Earlier tree spellings of verbs now under `advanced` (`data-api write
	// readiness`, `data-api rotation check`) keep running their command.
	if args[0] != "advanced" {
		if alias, used, ok := matchCliTreeAlias(append([]string{"data-api", "advanced"}, args...)); ok && used > 2 {
			if rewritten := joinTreeRewrite(alias, args[used-2:]); len(rewritten) > 1 && rewritten[1] == "advanced" {
				return cmdDataAPI(rewritten[1:])
			}
		}
	}
	switch args[0] {
	case "advanced":
		return cmdDataAPIAdvanced(args[1:])
	case "connect":
		return cmdDataAPIConnect(args[1:])
	case "write-readiness":
		return cmdDataAPIConnectWriteReadiness(args[1:])
	case "write-check":
		return cmdDataAPIConnectWriteCheck(args[1:])
	case "integrate":
		return cmdDataAPIIntegrate(args[1:])
	case "rotation":
		return cmdDataAPIRotation(args[1:])
	case "health":
		return cmdDataAPIHealth(args[1:])
	case "transaction":
		return cmdDataAPITransaction(args[1:])
	case "verify":
		return cmdDataAPIVerify(args[1:])
	case "explain":
		return cmdDataAPIExplain(args[1:])
	case "fixture":
		return cmdDataAPIFixture(args[1:])
	case "migration":
		return cmdDataAPIMigration(args[1:])
	case "onboard":
		return cmdDataAPIOnboard(args[1:])
	case "install":
		return cmdDataAPIInstall(args[1:])
	case "dev":
		return cmdDataAPIDev(args[1:])
	case "create":
		return cmdDataAPICreate(args[1:])
	case "delete":
		return cmdDataAPIDelete(args[1:])
	case "types":
		return cmdDataAPITypes(args[1:])
	case "check":
		return cmdDataAPICheck(args[1:])
	case "diff":
		return cmdDataAPIDiff(args[1:])
	case "refresh":
		return cmdDataAPIRefresh(args[1:])
	case "replay":
		return cmdDataAPIReplay(args[1:])
	case "diagnostics":
		return cmdDataAPIDiagnostics(args[1:])
	case "status":
		return cmdDataAPIStatus(args[1:])
	case "configure":
		return cmdDataAPIConfigure(args[1:])
	case "import":
		return cmdDataAPIImport(args[1:])
	case "keys":
		return cmdDataAPIKeys(args[1:])
	case "move":
		return cmdDataAPIMove(args[1:])
	case "server-key":
		return cmdDataAPIServerKey(args[1:])
	case "usage":
		return cmdDataAPIUsage(args[1:])
	case "live":
		return cmdDataAPILive(args[1:])
	case "storage":
		return cmdDataAPIStorage(args[1:])
	case "hooks":
		return cmdDataAPIHooks(args[1:])
	case "deploy":
		return cmdDataAPIDeploy(args[1:])
	case "sync":
		return cmdDataAPISync(args[1:])
	case "policy":
		return cmdDataAPIPolicy(args[1:])
	case "search":
		return cmdDataAPISearch(args[1:])
	case "cron":
		return cmdDataAPICron(args[1:])
	case "agents":
		return cmdDataAPIAgents(args[1:])
	case "history":
		return cmdDataAPIHistory(args[1:])
	case "insights":
		return cmdDataAPIInsights(args[1:])
	default:
		return printErr("Unknown Data API command", fmt.Errorf("use create, deploy, delete, configure, status, health, diagnostics, usage, types, sync, policy, search, cron, agents, history, insights, keys, import, move, server-key, live, storage, hooks, dev, onboard, integrate, or advanced for qualification and recovery tools"))
	}
}

// A snapshot restart would preserve PostgREST's stale schema cache. Use the
// existing fresh-restart lifecycle to rebuild it on every active instance.
func cmdDataAPIRefresh(args []string) int {
	fs := newFlagSet("data-api refresh", flag.ContinueOnError)
	wait := fs.Bool("wait", false, "wait for fresh-restart completion and Data API readiness")
	timeout := fs.Duration("timeout", 5*time.Minute, "deadline for the complete refresh wait (maximum 1h)")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !api.ValidAppSlug(fs.Arg(0)) || *timeout <= 0 || *timeout > time.Hour {
		PrintUsage(os.Stderr, "usage: gregale data-api refresh NAME [--wait [--timeout DURATION]]", "data-api")
		return 1
	}
	var explicitTimeout bool
	fs.Visit(func(f *flag.Flag) { explicitTimeout = explicitTimeout || f.Name == "timeout" })
	if explicitTimeout && !*wait {
		return printErr("Invalid flags", errors.New("--timeout requires --wait"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	if *wait {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *timeout)
		defer cancel()
	}
	var healthURL string
	if *wait {
		app, getErr := client.GetApp(ctx, fs.Arg(0))
		if getErr != nil {
			return printErr("Could not inspect Data API app", getErr)
		}
		healthURL, err = dataAPIReadinessURL(app)
		if err != nil {
			return printErr("Could not check Data API readiness", err)
		}
	}
	result, err := refreshDataAPIFresh(ctx, client, fs.Arg(0))
	if err != nil {
		return printErr("Could not refresh Data API schema", err)
	}
	if *wait {
		if err = waitDataAPIRefresh(ctx, client, fs.Arg(0), result.WakeID, healthURL, time.Second); err != nil {
			return printErr("Could not verify Data API schema refresh", dataAPIRefreshDiagnostic(err))
		}
		if jsonOutput {
			return jsonOut(writeJSON(dataAPIRefreshReceipt{AppRestartResponse: result, Status: "completed", Ready: true}))
		}
		PrintOK(osStdout, "Schema refresh completed for %s (wake_id=%s); Data API is ready", fs.Arg(0), result.WakeID)
		return 0
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	PrintOK(osStdout, "Schema refresh requested for %s. Verify runtime readiness at %s before using the new contract", fs.Arg(0), api.DataAPIReadinessPath)
	return 0
}

func cmdDataAPICreate(args []string) int {
	return cmdDataAPICreateContext(context.Background(), args)
}

func cmdDataAPICreateContext(ctx context.Context, args []string) int {
	return cmdDataAPICreateContextWithReceipt(ctx, args, dataAPICreateReceiptHooks{})
}

type dataAPICreateReceiptHooks struct {
	app        func(api.AppResponse, api.ManagedPostgresDatabase) error
	binding    func(api.ManagedPostgresBinding) error
	deployment func(api.DeploymentResponse)
}

func cmdDataAPICreateContextWithReceipt(ctx context.Context, args []string, hooks dataAPICreateReceiptHooks) int {
	fs := newFlagSet("data-api create", flag.ContinueOnError)
	database := fs.String("database", "", "managed PostgreSQL name or ID")
	schema := fs.String("schema", "api", "exposed schema (api, or public with --read-only)")
	readOnly := fs.Bool("read-only", false, "use a SELECT-only public-schema binding and reject mutation requests")
	scope := fs.String("scope", api.DefaultEnvScope, "environment scope")
	issuer := fs.String("issuer", "", "HTTPS application JWT issuer")
	jwks := fs.String("jwks-url", "", "HTTPS application JWKS URL")
	audience := fs.String("audience", "", "required application JWT audience")
	origins := fs.String("origins", "", "comma-separated allowed browser origins")
	resume := fs.Bool("resume", false, "resume configuration and deployment of an existing app")
	authApp := unreleasedStringFlagContext(ctx, fs, "auth", "Auth app whose tokens to verify (default: the database's or account's only Auth app)")
	publicRead := fs.String("public-read", "", "comma-separated schema.relation list readable without a token")
	publicRPC := fs.String("public-rpc", "", "comma-separated schema.function list callable without a token by GET")
	aggregates := fs.Bool("aggregates", false, "enable aggregate queries (also enables the SQL deadline)")
	migrations := fs.String("migrations", "", "migration directory run as this app's release task (default ./migrations when present)")
	separateMigrations := fs.Bool("separate-migrations", false, "apply migrations from a separate app instead of this app's release task (needed for coordinated refresh)")
	releaseCommand := fs.String("release-command", dataAPIDefaultReleaseCommand, "single-app release command run with "+dataAPIMigrationEnv)
	project := fs.String("project", "", "create the app in this project, so the project's environment clones copy it")
	if err := fs.Parse(normalizeDataAPITypeArgs(args)); err != nil {
		return 1
	}
	schemaExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "schema" {
			schemaExplicit = true
		}
	})
	if *readOnly && !schemaExplicit {
		*schema = "public"
	}
	explicitIssuer := dataAPIHTTPS(*issuer) && dataAPIHTTPS(*jwks) && strings.TrimSpace(*audience) != ""
	if *authApp != "" && (*issuer != "" || *jwks != "" || *audience != "") {
		return printErr("Invalid flags", errors.New("--auth replaces --issuer, --jwks-url and --audience; pass one or the other"))
	}
	// With application Auth on and no verifier named, the API verifies the
	// account's Gregale Auth app (ADR-20261129120500). Partial issuer flags
	// stay a usage error rather than silently switching to Auth.
	defaultAuth := applicationAuthForAccountContext(ctx) && *authApp == "" && *issuer == "" && *jwks == "" && *audience == "" && !*resume
	if fs.NArg() != 1 || !api.ValidAppSlug(fs.Arg(0)) || *database == "" || (!*readOnly && *schema != "api") || (*readOnly && *schema != "public") || api.ValidateScope(*scope) != nil || (*authApp == "" && !explicitIssuer && !defaultAuth) {
		PrintUsage(os.Stderr, dataAPICreateUsage(), "data-api")
		return 1
	}
	if *publicRead != "" && !validDataAPIPublicRead(*publicRead) {
		return printErr("Invalid --public-read", fmt.Errorf("list at most %d unique schema.relation names", api.DataAPIPublicReadMaxRelations))
	}
	if *publicRPC != "" && !validDataAPIPublicRPC(*publicRPC) {
		return printErr("Invalid --public-rpc", fmt.Errorf("list at most %d unique schema.function names", api.DataAPIPublicRPCMaxFunctions))
	}
	// One app serves the API and runs migrations as its release task unless
	// the schema is owned elsewhere (ADR-20261129120500).
	singleApp, err := dataAPICreateSingleApp(fs, *migrations, *separateMigrations, *readOnly)
	if err != nil {
		return printErr("Invalid flags", err)
	}
	if *migrations == "" && singleApp && dataAPILocalMigrationsDir(fs.Arg(0)) {
		*migrations = dataAPIDefaultMigrationsDir
	}
	if *migrations != "" {
		if _, err := checkedDataAPIMigrations(*migrations, *releaseCommand); err != nil {
			return printErr("Invalid --migrations", err)
		}
	}
	for _, origin := range strings.Split(*origins, ",") {
		if origin != "" && !dataAPIOrigin(origin) {
			return printErr("Invalid origin", errors.New("origins must be HTTPS origins without credentials, paths, queries or fragments"))
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	projectID, err := createProjectID(ctx, client, *project)
	if err != nil {
		return printErr("Could not resolve the project", err)
	}
	// A Gregale Auth app is also served at the API's /auth/v1 for supabase-js.
	authSlug := ""
	authURL := ""
	if *authApp != "" {
		resolved, err := resolveAuthIssuer(ctx, client, *authApp)
		if err != nil {
			return printErr("Could not resolve the Auth app", err)
		}
		*issuer, *jwks, *audience = resolved.Issuer, resolved.JWKSURL, resolved.Audience
		authURL = resolved.Issuer
		authSlug = *authApp
	}
	db, err := resolveManagedPostgresDatabase(ctx, client, *database)
	if err != nil {
		return printErr("Could not resolve PostgreSQL database", err)
	}
	if db.State != "ready" {
		return printErr("Database unavailable", errors.New("the managed database must be ready"))
	}
	if defaultAuth {
		slug, err := defaultDataAPIAuthApp(ctx, client, db.ID)
		if err != nil {
			return printErr("No token verifier chosen", err)
		}
		resolved, err := resolveAuthIssuer(ctx, client, slug)
		if err != nil {
			return printErr("Could not resolve the Auth app", err)
		}
		*issuer, *jwks, *audience = resolved.Issuer, resolved.JWKSURL, resolved.Audience
		authURL = resolved.Issuer
		authSlug = slug
		if !jsonOutput {
			fmt.Fprintf(os.Stderr, "Verifying tokens from Auth app %s (pass --auth or --issuer to choose another)\n", slug)
		}
	}
	// Check the backend offers data_api credentials before creating anything.
	// On production-us the command created an app first and only then failed
	// the binding, leaving an undeployed app on the plan's app count (hunt #9
	// H9-P119; live test 2026-10-14 hit the 100-app cap instead). An unreadable
	// capability answer does not block: the binding still decides.
	access := "data_api"
	if *readOnly {
		access = "read_only"
	}
	if caps, capErr := client.GetManagedPostgresCapabilities(ctx, db.Region); capErr == nil && !slices.Contains(caps.CredentialAccess, access) {
		return printErr("Data API not offered", fmt.Errorf("the database's backend in %s does not offer data_api credential access; no app was created", db.Region))
	}
	var app api.AppResponse
	if *resume {
		app, err = client.GetApp(ctx, fs.Arg(0))
		if err == nil {
			err = resumedAppInProject(app, *project, projectID)
		}
	} else {
		requireAuthn := false
		app, err = client.CreateApp(ctx, api.CreateAppRequest{Slug: fs.Arg(0), Type: "app", RequireAuthn: &requireAuthn, ProjectID: projectID})
	}
	if err != nil {
		return printErr("Could not create Data API app", err)
	}
	if app.Type != "" && app.Type != "app" {
		return printErr("Invalid Data API app", errors.New("data APIs require an app workload"))
	}
	if hooks.app != nil {
		if err := hooks.app(app, db); err != nil {
			return printErr("Could not record created Data API app", err)
		}
	}
	// Retain partially configured intent on failure: the ordinary app and
	// binding recovery paths own cleanup and retries, never an ad-hoc rollback.
	settings := map[string]string{"DATA_API_SCHEMAS": *schema, "DATA_API_ISSUER": *issuer, "DATA_API_JWKS_URL": *jwks, "DATA_API_AUDIENCE": *audience, "DATA_API_ALLOWED_ORIGINS": *origins, "DATA_API_PUBLIC_READ": *publicRead, "DATA_API_PUBLIC_RPC": *publicRPC, "DATA_API_READ_ONLY": fmt.Sprint(*readOnly)}
	// Usage reporting is on for new APIs whenever the platform API is HTTPS.
	if origin, ok := dataAPIUsageURL(client.BaseURL()); ok {
		settings[dataAPIUsageURLKey] = origin
	}
	// Query shapes (operators and column names, never values) are on for new
	// APIs so `data-api insights` has something to rank (ADR-20261130200000).
	settings["DATA_API_QUERY_SHAPES"] = "1"
	if *aggregates {
		settings["DATA_API_SQL_DEADLINE"], settings["DATA_API_AGGREGATES"] = "1", "1"
	}
	if err := configureDataAPI(ctx, client, app, db.ID, *scope, settings, hooks.binding); err != nil {
		return printErr("Data API configuration failed; the app is retained for recovery", err)
	}
	// Supabase clients take the URL and a publishable key (ADR-20261208120000).
	// A resumed create keeps the key it already handed out; only
	// `data-api keys --rotate` replaces it.
	publishableKey, err := dataAPIPublishableKeyFor(ctx, client, app.Slug, *scope)
	if err != nil {
		return printErr("Could not set up the publishable key", err)
	}
	if err := storeDataAPIClientSettings(ctx, client, app.Slug, *scope, publishableKey, authURL); err != nil {
		return printErr("Data API configuration failed; the app is retained for recovery", err)
	}
	if authSlug != "" {
		if err := linkDataAPIAuthForwarding(ctx, client, app.Slug, authSlug, *scope, false); err != nil {
			return printErr("Data API configuration failed; the app is retained for recovery", err)
		}
	}
	if !jsonOutput {
		fmt.Fprintf(os.Stderr, "Publishable key for supabase-js and anonymous clients: %s (gregale data-api keys %s shows it again)\n", publishableKey, app.Slug)
	}
	if singleApp {
		if err := attachDataAPIMigrationBinding(ctx, client, app, db.ID, *scope); err != nil {
			return printErr("Migration binding failed; the app is retained for recovery", err)
		}
	}
	if *migrations != "" {
		return deploySingleAppDataAPI(ctx, client, app.Slug, *scope, *migrations, *releaseCommand, "15m")
	}
	code := deployDataAPIRuntime(ctx, client, app.Slug, *scope, "", hooks.deployment)
	if code == 0 && singleApp && !jsonOutput {
		fmt.Fprintf(os.Stderr, "Next: add numbered SQL migrations and ship them with `gregale data-api deploy %s` from the directory holding migrations/ (start from `gregale init --template data-api-starter`).\n", app.Slug)
	}
	return code
}

func configureDataAPI(ctx context.Context, client *api.Client, app api.AppResponse, database, scope string, settings map[string]string, callbacks ...func(api.ManagedPostgresBinding) error) error {
	access := "data_api"
	if settings["DATA_API_READ_ONLY"] == "true" {
		access = "read_only"
	}
	binding, err := createDataAPIBinding(ctx, client, database, addResourceIdempotencyKey("data-api", app.ID, database, scope), api.CreateManagedPostgresBindingRequest{AppID: app.ID, Scope: scope, EnvironmentKey: "DATABASE_URL", Access: access})
	if err != nil {
		return err
	}
	if binding, err = waitForManagedPostgresBinding(ctx, client, binding, addResourceDefaultWait); err != nil {
		return err
	}
	if len(callbacks) > 0 && callbacks[0] != nil {
		if err := callbacks[0](binding); err != nil {
			return err
		}
	}
	// PostgreSQL's extra egress port stays subject to the plan gate; plans
	// without extra ports rely on the binding's own database egress.
	ports := []int{5432}
	// Application JWTs are verified by the Data API runtime. Paid-plan edge
	// defaults require an owner API key, which would reject those JWTs first.
	requireAuthn := false
	publicAuth := openPublicAuthAfterTokenRemoval(app)
	update := api.UpdateAppRequest{EgressPorts: &ports, RequireAuthn: &requireAuthn, PublicAuth: publicAuth, SetPublicAuth: publicAuth != nil}
	setDataAPILifecycle(&update)
	// One instance serves only its engine pool's worth of requests (each
	// waits on database round trips), so the API scales out past it instead
	// of answering 503 (ADR-20261022203523 amendment 2). A value the app
	// already declares stays unless it is a CLI default for another size.
	update.ScalingPolicy = dataAPIScaleOutPolicyChecked(ctx, client, app, 0, true, settings[dataAPIPoolKey] != "")
	for {
		_, err = client.UpdateApp(ctx, app.Slug, update)
		var apiErr *APIError
		switch {
		case err == nil:
		case update.ScalingPolicy != nil && dataAPIScaleOutRefused(err):
			// An older control plane: the API works, it scales out later.
			_ = reportDataAPIScaleOut(os.Stderr, app.Slug, errDataAPIScaleOutUnavailable)
			update.ScalingPolicy = nil
			continue
		case update.EgressPorts != nil && errors.As(err, &apiErr) && apiErr.Problem.Code == api.CodePlanEgressPortsNotAllowed:
			// A plan without extra egress ports reaches its database through
			// the binding itself (ADR-20261026150000); keep the other settings.
			update.EgressPorts = nil
			continue
		default:
			return err
		}
		break
	}
	// --origins is optional: the runtime reads a missing
	// DATA_API_ALLOWED_ORIGINS as "no browser origins". Writing it empty
	// failed with "secret value must not be empty" after the app and its
	// database binding already existed (ChronoLake finding 21).
	for _, key := range []string{"DATA_API_SCHEMAS", "DATA_API_ISSUER", "DATA_API_JWKS_URL", "DATA_API_AUDIENCE", "DATA_API_READ_ONLY"} {
		if err = client.SetSecretWithScope(ctx, app.Slug, key, func() string {
			if key == "DATA_API_READ_ONLY" && settings[key] == "" {
				return "false"
			}
			return settings[key]
		}(), scope); err != nil {
			return err
		}
	}
	// Optional owner opt-ins are stored only when requested; absence keeps them off.
	for _, key := range []string{"DATA_API_ALLOWED_ORIGINS", "DATA_API_PUBLIC_READ", "DATA_API_PUBLIC_RPC", "DATA_API_SQL_DEADLINE", "DATA_API_AGGREGATES", "DATA_API_QUERY_SHAPES", dataAPIUsageURLKey} {
		if settings[key] == "" {
			continue
		}
		if err = client.SetSecretWithScope(ctx, app.Slug, key, settings[key], scope); err != nil {
			return err
		}
	}
	return nil
}

// The runtime stops PostgREST before a snapshot and starts it after a restore,
// so no snapshot holds a SQL session (templates/data-api/engine.mjs).
func setDataAPILifecycle(update *api.UpdateAppRequest) { update.SetDataAPILifecycle() }

func dataAPIHTTPS(value string) bool {
	u, err := url.Parse(value)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

func dataAPIOrigin(value string) bool {
	u, err := url.Parse(value)
	return err == nil && dataAPIHTTPS(value) && u.Path == "" && u.RawQuery == ""
}

var dataAPIFingerprint = regexp.MustCompile(`(?m)^// Schema fingerprint: ([a-f0-9]{64})$`)

func cmdDataAPITypes(args []string) int {
	fs := newFlagSet("data-api types", flag.ContinueOnError)
	output := fs.String("output", "", "write generated types atomically to a file")
	check := fs.Bool("check", false, "fail if --output differs from the database contract")
	snapshot := fs.Bool("snapshot", false, "export a JSON contract baseline for data-api diff")
	validators := fs.Bool("validators", false, "include typed runtime table and RPC argument validators")
	numericMode := fs.String("numeric-mode", "number", "TypeScript JSON numbers: number, lossless (decimal strings), or exact (ExactNumber)")
	language := fs.String("language", "typescript", "client language: typescript, python or go")
	pkg := fs.String("package", "gregaledata", "Go package name for --language go")
	snapshotFile := fs.String("snapshot-file", "", "render Python or Go from a saved snapshot without contacting the API")
	timeout := fs.Duration("timeout", 2*time.Minute, "maximum task wait")
	// This command never downloads credentials or introspects customer SQL
	// from apid. A bounded manual task runs inside the selected app revision.
	if err := fs.Parse(normalizeDataAPITypeArgs(args)); err != nil {
		return 1
	}
	usage := "usage: gregale data-api types NAME [--output FILE] [--check] [--snapshot | --validators] [--timeout DURATION]\n       gregale data-api types [NAME | --snapshot-file FILE] --language python|go [--package NAME] [--output FILE [--check]]"
	if *language != "typescript" {
		// Python and Go render from the contract snapshot, locally or via the app task.
		named := fs.NArg() == 1 && api.ValidAppSlug(fs.Arg(0))
		if *numericMode != "number" || !dataAPIDiagnosticAllowed(*language, "python", "go") || named == (*snapshotFile != "") || fs.NArg() > 1 || *snapshot || *validators || (*check && *output == "") || (*language == "python" && *pkg != "gregaledata") || !clientgen.GoPackageValid(*pkg) || *timeout <= 0 || *timeout > time.Hour {
			PrintUsage(os.Stderr, usage, "data-api")
			return 1
		}
		return dataAPIClientTypes(fs.Arg(0), *language, *pkg, *snapshotFile, *output, *check, *timeout)
	}
	if !dataAPIDiagnosticAllowed(*numericMode, "number", "lossless", "exact") || (*numericMode != "number" && (*snapshot || *validators)) || fs.NArg() != 1 || !api.ValidAppSlug(fs.Arg(0)) || (*check && *output == "") || (*snapshot && *validators) || *snapshotFile != "" || *pkg != "gregaledata" || *timeout <= 0 || *timeout > time.Hour {
		PrintUsage(os.Stderr, usage, "data-api")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	var task api.AppTaskResponse
	if *snapshot {
		task, err = generateDataAPIContract(ctx, client, fs.Arg(0))
	} else if *validators {
		task, err = generateDataAPIInputValidators(ctx, client, fs.Arg(0))
	} else {
		task, err = generateDataAPITypes(ctx, client, fs.Arg(0))
	}
	if err != nil {
		return printErr("Schema generation failed", err)
	}
	if !*snapshot {
		task.StdoutTail = dataAPITypesForMode(task, *numericMode)
	}
	if err = writeDataAPITypes(*output, *check, task.StdoutTail); err != nil {
		return printErr("Could not export schema types", err)
	}
	if *snapshot {
		if *output == "" {
			_, err = fmt.Fprint(osStdout, task.StdoutTail)
			if err != nil {
				return printErr("Could not write snapshot", err)
			}
		} else if jsonOutput {
			return jsonOut(writeJSON(map[string]any{"task_id": task.ID, "deployment_id": task.DeploymentID, "output": *output}))
		} else {
			PrintOK(osStdout, "Database snapshot written: %s", *output)
		}
		return 0
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"task_id": task.ID, "deployment_id": task.DeploymentID, "fingerprint": dataAPIFingerprint.FindStringSubmatch(task.StdoutTail)[1], "output": *output, "types": task.StdoutTail}))
	}
	if *output == "" {
		_, err = fmt.Fprint(osStdout, task.StdoutTail)
		if err != nil {
			return printErr("Could not write types", err)
		}
	} else {
		PrintOK(osStdout, "Database types %s: %s", map[bool]string{true: "match", false: "written"}[*check], *output)
	}
	return 0
}

var dataAPINumericRisk = regexp.MustCompile(`(?m)^Data API numeric precision: (bigint,numeric|bigint|numeric)$`)
var dataAPIContractOutputLimit = regexp.MustCompile(`(?m)^Data API contract output limit: (types|validators|schema) exceeds (1048576|8388608) bytes$`)

func dataAPITypesForMode(task api.AppTaskResponse, numericMode string) string {
	switch numericMode {
	case "lossless":
		return dataAPILosslessTypes(task.StdoutTail)
	case "exact":
		return dataAPIExactTypes(task.StdoutTail)
	}
	if risk := dataAPINumericRisk.FindStringSubmatch(task.StderrTail); risk != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Data API numeric precision: PostgreSQL %s may lose precision with JavaScript numbers. Select exact numeric mode and pass dataAPINumericMode to your client.\n", risk[1])
	}
	return task.StdoutTail
}

var dataAPITypeTokens = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|//[^\n]*|\bnumber\b`)

func dataAPIExactTypes(source string) string {
	result := dataAPITypeTokens.ReplaceAllStringFunc(source, func(token string) string {
		if token == "number" {
			return "ExactNumber"
		}
		return token
	})
	return "import type { ExactNumber } from '@gregale/data'\n" + strings.Replace(result, "// Generated by gregale data-api types. Do not edit.\n", "// Generated by gregale data-api types. Do not edit.\n// numericMode: exact (tagged JSON numbers).\n", 1) + "\nexport const dataAPINumericMode = \"exact\" as const\n"
}

func dataAPILosslessTypes(source string) string {
	result := dataAPITypeTokens.ReplaceAllStringFunc(source, func(token string) string {
		if token == "number" {
			return "string"
		}
		return token
	})
	result = strings.Replace(result, "export type Json = string | string |", "export type Json = string |", 1)
	return strings.Replace(result, "// Generated by gregale data-api types. Do not edit.\n", "// Generated by gregale data-api types. Do not edit.\n// numericMode: lossless (all JSON numbers are decimal strings).\n", 1) + "\nexport const dataAPINumericMode = \"lossless\" as const\n"
}

func generateDataAPIInputValidators(ctx context.Context, client *api.Client, slug string) (api.AppTaskResponse, error) {
	task, err := runDataAPIContractTask(ctx, client, slug, api.DataAPIContractValidators, "start input validator generation")
	if err == nil && (!strings.Contains(task.StdoutTail, "export const inputValidators = {") || !strings.Contains(task.StdoutTail, "export const rpcValidators = {")) {
		err = errors.New("runtime does not support table and RPC argument validator generation; update the Data API runtime")
	}
	return task, err
}

func generateDataAPITypes(ctx context.Context, client *api.Client, slug string) (api.AppTaskResponse, error) {
	return runDataAPIContractTask(ctx, client, slug, api.DataAPIContractTypes, "start schema generation")
}

// runDataAPIContractTask runs one contract inspection on the Data API's own
// route (ADR-20261027123814); an apid that predates it gets the same command
// as an ordinary app task.
func runDataAPIContractTask(ctx context.Context, client *api.Client, slug string, kind api.DataAPIContractTaskKind, operation string) (api.AppTaskResponse, error) {
	task, err := client.CreateDataAPIContractArtifactTask(ctx, slug, kind)
	legacy := routeNotOffered(err)
	if legacy {
		task, err = client.CreateAppTask(ctx, slug, kind.Request())
	}
	if err != nil {
		return task, fmt.Errorf("%s: %w", operation, err)
	}
	return waitDataAPIContractTask(ctx, client, slug, task, kind == api.DataAPIContractSchema, legacy)
}

// --check is a boolean; the positional normalizer for PostgreSQL flags would
// otherwise treat an app following it as the flag's value.
func normalizeDataAPITypeArgs(args []string) []string {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		return append(append([]string{}, args[1:]...), args[0])
	}
	return args
}

func waitDataAPIContractTask(ctx context.Context, client *api.Client, slug string, task api.AppTaskResponse, snapshot, legacy bool) (api.AppTaskResponse, error) {
	for !task.Status.Terminal() {
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return task, ctx.Err()
		case <-timer.C:
		}
		var err error
		if legacy {
			task, err = client.GetAppTask(ctx, slug, task.ID)
		} else {
			task, err = client.GetDataAPIContractTask(ctx, slug, task.ID)
		}
		if err != nil {
			return task, err
		}
	}
	if task.Status != api.AppTaskStatusSucceeded {
		if limit := dataAPIContractOutputLimit.FindStringSubmatch(task.StderrTail); limit != nil {
			detail := "reduce the schema exposed by this Data API"
			if limit[2] == "1048576" {
				detail = "upgrade the serving Data API runtime and management API for larger downloads"
			}
			return task, fmt.Errorf("%s; %s", limit[0], detail)
		}
		return task, fmt.Errorf("task %s ended with status %s", task.ID, task.Status)
	}
	outputLimit := api.AppTaskDefaultMaxOutputBytes
	if !legacy && api.IsDataAPIContractArtifactTask(task.Command, task.CommandShell) {
		if task.OutputTruncated {
			return task, fmt.Errorf("data API contract artifact exceeded its %d-byte output limit", api.DataAPIContractArtifactBytes)
		}
		content, err := client.DownloadDataAPIContractArtifact(ctx, slug, task.ID, task.DeploymentID)
		if err != nil {
			return task, err
		}
		task.StdoutTail = string(content)
		outputLimit = api.DataAPIContractArtifactBytes
	}
	if snapshot {
		if task.OutputTruncated || len(task.StdoutTail) > outputLimit {
			return task, errors.New("schema snapshot was truncated")
		}
		_, err := parseDataAPIContract([]byte(task.StdoutTail))
		return task, err
	}
	if task.OutputTruncated || len(task.StdoutTail) > outputLimit || !strings.HasPrefix(task.StdoutTail, "// Generated by gregale data-api types. Do not edit.\n") || !dataAPIFingerprint.MatchString(task.StdoutTail) {
		return task, errors.New("schema generation returned incomplete or invalid output")
	}
	return task, nil
}

func writeDataAPITypes(output string, check bool, content string) error {
	if output == "" {
		return nil
	}
	if check {
		current, err := os.ReadFile(output)
		if err != nil {
			return err
		}
		if string(current) != content {
			return errors.New("database contract is stale; regenerate with gregale data-api types")
		}
		return nil
	}
	f, err := os.CreateTemp(filepath.Dir(output), ".gregale-types-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err = f.WriteString(content); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Chmod(0o644); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), output)
}
