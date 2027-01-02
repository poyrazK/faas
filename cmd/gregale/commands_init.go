// commands_init.go — Wave 0 PR-B customer-facing scaffolder for the
// stateless contract. UX spec §8 promises four reference templates
// (`s3-uploader`, `slack-bot`, `rest-api-postgres`, `cron-worker`) that
// each name the managed service to plug in and fail clearly if the
// customer forgot to `gregale secrets set` the relevant env var. This file
// is the CLI half of that promise — `docs/storage.md` is the docs half.
//
// Command shape:
//
//	gregale init --template <name> --path <dir> [--deploy] [--name <slug>] [--secrets-file <path>]
//
// `--template` is required and validated against templates.Exists (the
// authoritative list in cmd/gregale/templates/embed.go). `--path` is the
// destination directory; created if missing, refused if non-empty. The
// fail-fast contract lives in the templates themselves (each handler
// exits / 500s with the exact `gregale secrets set` hint), not here.
//
// `--deploy` chains into cmdDeployTarball with --template + --name passed
// through. `--secrets-file` is forwarded too, so cmdDeployTarball creates the
// app, seals the supplied secrets, and only then starts the first deployment.
// The customer's `--path` stays as their working copy. We never chdir — the
// chain runs in the caller's cwd, the deployment is independent.
// Service-template next steps include `deploy --create-only` so an app can be
// reserved before `secrets set` targets its slug.
//
// In a terminal, a missing --template or --path is asked for (category,
// then template, then directory) instead of failing; scripts still get
// the usage error.
//
// What this command does NOT do (UX spec §8 doesn't promise it):
//   - update templates (`gregale init` is a one-time scaffolder)
//   - set secrets from inline arguments (use a --secrets-file so values stay
//     out of shell history)
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/onebox-faas/faas/cmd/gregale/templates"
	"github.com/onebox-faas/faas/pkg/api"
)

// initCmdUsage is the top-of-failure-line shown for `gregale init` errors.
// Mirrors PrintUsage's docs URL convention (output.go:144) so the line
// carries the stable docs site pointer.
const initCmdUsage = "usage: gregale init --template <name> --path <dir> [--deploy] [--name <slug>] [--secrets-file <path>] | --agents [--path <dir>] [--name <slug>] [--dry-run] | --list"

// initReceipt is the machine-readable result of a successful scaffolding
// operation. The path is absolute because that is what the CLI actually
// created, and because callers should not have to resolve it against a
// potentially different working directory.
type initReceipt struct {
	Template string `json:"template"`
	Path     string `json:"path"`
	Status   string `json:"status"`
	Deployed bool   `json:"deployed,omitempty"`
	// MCPConfig is the .mcp.json init wrote, so agents opened in the
	// project are offered Gregale's MCP server (ADR-20261109121411 §6).
	MCPConfig string `json:"mcp_config,omitempty"`
}

// initCmdDocsTopic identifies the CLI help topic passed to PrintUsage.
const initCmdDocsTopic = "init"

// cmdInit is the dispatcher for `gregale init`. Parses flags, validates,
// materializes, and (when --deploy) chains into cmdDeployTarball.
// Returns 0 on success, 1 on user error (per UX spec §3.2).
func cmdInit(args []string) int {
	fs := newFlagSet("init", flag.ContinueOnError)
	tpl := fs.String("template", "", "template name; list them with --list")
	dest := fs.String("path", "", "destination directory (created if missing; refused if non-empty)")
	deploy := fs.Bool("deploy", false, "after materializing, chain into `gregale deploy --template <name> --name <slug>`")
	name := fs.String("name", "", "app slug to pass to --deploy (default: derive from --path basename)")
	secretsFile := fs.String("secrets-file", "", "read KEY=VALUE pairs and set them before the first deployment (requires --deploy)")
	list := fs.Bool("list", false, "print available templates grouped by category and exit")
	noMCP := fs.Bool("no-mcp", false, "do not write .mcp.json")
	agents := fs.Bool("agents", false, "set up an existing project for coding agents instead of scaffolding one")
	dryRun := fs.Bool("dry-run", false, "with --agents, show the changes without writing them")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	// `gregale init --template X my-app` printed only the usage on prod
	// (prod hunt r47): with the template named, one bare word is the
	// directory, as in most scaffolders.
	if *tpl != "" && *dest == "" && fs.NArg() == 1 && !templates.Exists(fs.Arg(0)) {
		*dest = fs.Arg(0)
	} else if fs.NArg() != 0 {
		usage := initCmdUsage
		// `gregale init function-python313 .` printed only the usage on prod
		// (hunt 2026-11-21): name the command the words meant.
		if pos := fs.Args(); templates.Exists(pos[0]) && fs.NArg() <= 2 && *tpl == "" {
			dir := "./" + pos[0]
			if fs.NArg() == 2 {
				dir = pos[1]
			}
			usage += fmt.Sprintf("\n  error: the template is a flag; did you mean: gregale init --template %s --path %s", pos[0], recoveryArgument(dir))
		}
		PrintUsage(osStderr, usage, initCmdDocsTopic)
		return 1
	}
	if *agents {
		if *tpl != "" || *deploy || *secretsFile != "" || *list {
			PrintUsage(os.Stderr, initCmdUsage+"\n  error: --agents takes only --path, --name and --dry-run", initCmdDocsTopic)
			return 1
		}
		if *dest == "" {
			*dest = "."
		}
		return runInitAgents(*dest, *name, *dryRun, osStdout)
	}
	if *dryRun {
		PrintUsage(os.Stderr, initCmdUsage+"\n  error: --dry-run requires --agents", initCmdDocsTopic)
		return 1
	}
	// --list is a discovery short-circuit. It runs before --template /
	// --path validation so the customer can run `gregale init --list` on
	// its own (the most common onboarding-trail invocation).
	if *list {
		return runCmdInitList(osStdout)
	}
	if (*tpl == "" || *dest == "") && initCanPrompt() {
		view := discoveryCapabilityView()
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
		defer cancel()
		// Prompts go to stderr, like the app picker, so stdout stays the result.
		prompt := &startPrompt{reader: bufio.NewReader(osStdin), writer: osStderr}
		var err error
		if *tpl == "" {
			*tpl, err = chooseInitTemplate(ctx, prompt, view)
		}
		if err == nil && *dest == "" {
			*dest, err = prompt.text(ctx, "Directory", "./"+*tpl)
		}
		if errors.Is(err, context.Canceled) {
			return 130
		}
		// Closed input is no answer: report what is still missing below.
		if err != nil && !errors.Is(err, io.EOF) {
			return printErr("Could not read your choice", err)
		}
	}
	if *tpl == "" {
		PrintUsage(os.Stderr, initCmdUsage+"\n  error: --template is required; list templates with gregale init --list", initCmdDocsTopic)
		return 1
	}
	if *dest == "" {
		PrintUsage(os.Stderr, initCmdUsage+"\n  error: --path is required", initCmdDocsTopic)
		return 1
	}
	// A template --list leaves out still scaffolds when named; say before
	// any deploy that this account cannot run it.
	if what, capability, hidden := hiddenManifestCapability(context.Background(), *tpl, ""); hidden && !jsonOutput {
		_, _ = fmt.Fprintf(osStderr, "warning: %s uses %s, which is not enabled for this account; gregale deploy will refuse it (see gregale feature list --early-access)\n", what, capability)
	}
	initWriteMCP = !*noMCP
	return runCmdInitWithSecrets(*tpl, *dest, *deploy, *name, *secretsFile, osStdout, os.Stderr)
}

// initCanPrompt reports whether missing init choices may be asked for
// instead of failing: a person at a terminal, not a script.
func initCanPrompt() bool {
	return !jsonOutput && stdinIsTTY()
}

// chooseInitTemplate asks what to build, then which template of that kind.
// A category with one template needs no second question.
// chooseInitTemplate offers the templates view shows; the caller reads the
// view before the prompt's context exists.
func chooseInitTemplate(ctx context.Context, prompt *startPrompt, view capabilityView) (string, error) {
	var categories, labels []string
	for _, category := range templates.CategoryOrder {
		if len(shownTemplatesIn(view, category)) > 0 {
			categories = append(categories, category)
			labels = append(labels, templates.CategoryLabels[category])
		}
	}
	choice, err := prompt.choose(ctx, "What do you want to build?", labels, 0)
	if err != nil {
		return "", err
	}
	names := shownTemplatesIn(view, categories[choice])
	if len(names) == 1 {
		return names[0], nil
	}
	described := make([]string, len(names))
	for i, name := range names {
		described[i] = name + " · " + templates.Summary(name)
	}
	choice, err = prompt.choose(ctx, "Pick a template", described, 0)
	if err != nil {
		return "", err
	}
	return names[choice], nil
}

// listedTemplatesIn returns the customer-listed templates of one category in
// catalog order.
func listedTemplatesIn(category string) []string {
	var names []string
	for _, name := range templates.ListedNames() {
		if templates.CategoryFor(name) == category {
			names = append(names, name)
		}
	}
	return names
}

// shownTemplatesIn is listedTemplatesIn less the templates that need a
// capability the view hides.
func shownTemplatesIn(view capabilityView, category string) []string {
	var names []string
	for _, name := range listedTemplatesIn(category) {
		if templateShown(view, name) {
			names = append(names, name)
		}
	}
	return names
}

// runCmdInitList prints the built-in templates grouped by category, in the
// canonical order pinned by templates.CategoryOrder. Each category
// gets a header (category name) + a count + a comma-separated list
// of names. This is the only place the grouping is rendered; the
// underlying classification lives in templates.CategoryFor so future
// surfaces (CLI help, dashboard template picker) can reuse it.
//
// Human output is grouped for onboarding. Under --json the dispatcher
// emits the canonical template-name slice instead, so discovery is
// scriptable without scraping category headings.
func runCmdInitList(stdout io.Writer) int {
	// A template that needs a capability the account does not have is left
	// out, as GET /v1/templates leaves it out of the dashboard.
	view := discoveryCapabilityView()
	var shown []string
	for _, n := range templates.ListedNames() {
		if templateShown(view, n) {
			shown = append(shown, n)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSONTo(stdout, struct {
			Templates []string `json:"templates"`
		}{Templates: shown}))
	}
	width := 0
	for _, n := range shown {
		width = max(width, len(n))
	}
	for _, cat := range templates.CategoryOrder {
		inCat := shownTemplatesIn(view, cat)
		if len(inCat) == 0 {
			continue
		}
		_, _ = fmt.Fprintf(stdout, "%s (%d):\n", cat, len(inCat))
		for _, n := range inCat {
			line := fmt.Sprintf("  %-*s  %s", width, n, templates.Summary(n))
			if note := templateNeedsNote(n); note != "" {
				line += " (" + note + ")"
			}
			_, _ = fmt.Fprintln(stdout, strings.TrimRight(line, " "))
		}
	}
	_, _ = fmt.Fprintf(stdout, "Docs: %s\n", cliDocsURL)
	return 0
}

// runCmdInit is the pure-logic entry point. Pulled out so the test in
// commands_init_test.go can drive it directly without rebuilding the
// flag.FlagSet. osStdout / osStderr are parameters (not globals) so
// tests can pipe capture without touching the package-level seam.
//
// The function is total — every error path prints a UX-spec §3.2 line
// and returns an int exit code; no panics, no os.Exit inside.
func runCmdInit(tpl, dest string, deploy bool, name string, stdout, stderr io.Writer) int {
	return runCmdInitWithSecrets(tpl, dest, deploy, name, "", stdout, stderr)
}

// runCmdInitWithSecrets is the implementation behind runCmdInit. Keeping the
// original helper signature preserves the local scaffolder test seam while
// letting the CLI pass a secret file into the safe first-deploy path.
func runCmdInitWithSecrets(tpl, dest string, deploy bool, name, secretsFile string, stdout, stderr io.Writer) int {
	if secretsFile != "" && !deploy {
		return printErr("Invalid flags", errors.New("--secrets-file requires --deploy"))
	}
	// Step 1: validate the template name against the embedded list.
	// We use Exists (which wraps NameIsValid + Names membership) so a
	// bad flag like "--template ../../etc/passwd" is rejected before we
	// touch the embed FS.
	if !templateAvailable(tpl) {
		PrintUsage(stderr, fmt.Sprintf("unknown --template %q (known: %s)",
			tpl, strings.Join(templates.ListedNames(), ", ")), initCmdDocsTopic)
		return 1
	}
	if deploy && tpl == "coding-agent" {
		PrintUsage(stderr, "coding-agent is a functions project. Initialize without --deploy and follow README.md to configure and deploy it.", initCmdDocsTopic)
		return 1
	}
	if deploy && (templates.CategoryFor(tpl) == "operations" || templates.CategoryFor(tpl) == "durable-entities") {
		PrintUsage(stderr, fmt.Sprintf("%s requires a local SDK bundle; initialize without --deploy, follow README.md, then deploy the prepared source", tpl), initCmdDocsTopic)
		return 1
	}

	// Step 2: resolve --path to an absolute path. Customers pass
	// relative paths in 95% of cases; absolute resolution here makes
	// the rest of the function simpler (no need to chdir to check
	// emptiness).
	absDest, err := filepath.Abs(dest)
	if err != nil {
		return printErr("Could not resolve --path", err)
	}

	// Step 3: refuse non-empty destinations. Materialize over an
	// existing repo would silently overwrite customer work — that's
	// never the intent of `gregale init`. PrintFail + 1 follows the §3.2
	// user-error contract.
	if err := checkDestEmpty(absDest); err != nil {
		return printErr("Refusing to write into "+absDest, err)
	}

	// Step 4: create the destination directory. MkdirAll covers the
	// "single-level new dir" case (./uploader) and the "nested new
	// dirs" case (./tmp/foo/uploader) — the same shape mkdir(1) takes.
	if err := os.MkdirAll(absDest, 0o755); err != nil {
		return printErr("Could not create "+absDest, err)
	}

	slug := name
	if slug == "" {
		slug = sanitizeSlug(filepath.Base(absDest))
	}
	if tpl == templates.PrivateNode {
		err = templates.MaterializePrivateNode(absDest, slug)
	} else {
		err = templates.Materialize(tpl, absDest)
	}
	if err != nil {
		return printErr("Could not write template into "+absDest, err)
	}
	mcpConfig, err := writeProjectMCPConfig(absDest)
	if err != nil {
		return printErr("Could not write .mcp.json", err)
	}
	if jsonOutput {
		if !deploy {
			return writeInitJSON(stdout, initReceipt{Template: tpl, Path: absDest, Status: "created", MCPConfig: mcpConfig})
		}
		// The deploy composite has its own JSON receipt. Suppress that
		// nested output so `init --json --deploy` still emits exactly one
		// parseable document describing the complete operation.
		oldOut := osStdout
		osStdout = io.Discard
		code := deployInitTemplate(tpl, absDest, slug, secretsFile)
		osStdout = oldOut
		if code != 0 {
			return code
		}
		if err := rememberInitTemplate(tpl, absDest, slug); err != nil {
			_, _ = fmt.Fprintf(stderr, "warning: deployed %s but could not remember it in %s: %v; run gregale deploy --name %s there\n", slug, absDest, err, slug)
		}
		return writeInitJSON(stdout, initReceipt{Template: tpl, Path: absDest, Status: "created", Deployed: true, MCPConfig: mcpConfig})
	}

	// Step 6: surface the customer's next steps. Per-template
	// `gregale secrets set` hints live in the template README. Link to the
	// guide for the selected runtime/workflow so a plain function scaffold
	// does not send customers to unrelated storage documentation.
	PrintProgress(stdout, "Wrote %s template to %s", tpl, absDest)
	if mcpConfig != "" {
		PrintProgress(stdout, "Wrote .mcp.json: agents opened here are offered Gregale's MCP server")
	}
	PrintProgress(stdout, "Next:")
	for _, line := range nextStepsFor(tpl) {
		// The steps are written with a <dest> placeholder; show the
		// directory the user just created (hunt #9 H9-62).
		_, _ = fmt.Fprintf(stdout, "  %s\n", strings.ReplaceAll(line, "<dest>", recoveryArgument(dest)))
	}
	PrintProgress(stdout, "Docs: %s", docsURLForTemplate(tpl))

	if !deploy {
		return 0
	}
	PrintProgress(stdout, "Deploying %s as %s", tpl, slug)
	if code := deployInitTemplate(tpl, absDest, slug, secretsFile); code != 0 {
		return code
	}
	if err := rememberInitTemplate(tpl, absDest, slug); err != nil {
		_, _ = fmt.Fprintf(stderr, "warning: deployed %s but could not remember it in %s: %v; run gregale deploy --name %s there\n", slug, absDest, err, slug)
		return 0
	}
	PrintOK(stdout, "Remembered app %s in %s", slug, projectContextPath(absDest))
	return 0
}

func deployInitTemplate(tpl, dir, slug, secretsFile string) int {
	args := initDeployArgs(tpl, dir, slug, secretsFile)
	if templatesDeployAsMCP[tpl] {
		if mcpHostingAvailable() {
			return cmdMCPDeploy(args)
		}
		// MCP hosting needs streaming, which the plan lacks: deploy the app as
		// before rather than fail after the files are written.
		_, _ = fmt.Fprintf(osStderr, "Note: MCP hosting needs a plan with streaming; deploying %s as a private app. After upgrading, run: gregale mcp server deploy --path %s --name %s\n", slug, dir, slug)
		args = plainInitDeployArgs(tpl, dir, slug, secretsFile)
	}
	if tpl != templates.PrivateNode {
		return cmdDeployTarball(args)
	}
	return cmdDeployTarballToExisting(context.Background(), args, false, deployExecution{
		projectPlan: func(ctx context.Context, client *Client, plan api.PlanResponse) error {
			if err := validatePrivateNodePlan(plan, slug, ""); err != nil {
				return err
			}
			return verifyUnusedPrivateNodeProject(ctx, client, slug)
		},
	})
}

// initDeployArgs are the deploy flags `init --deploy` runs. A template whose
// callers cannot present a Gregale API key deploys public, as its README and
// next steps do (prod hunt r35: init --deploy still made them private).
func initDeployArgs(tpl, dir, slug, secretsFile string) []string {
	if templatesDeployAsMCP[tpl] {
		args := []string{"--path", dir, "--name", slug}
		if secretsFile != "" {
			args = append(args, "--secrets-file", secretsFile)
		}
		return args
	}
	return plainInitDeployArgs(tpl, dir, slug, secretsFile)
}

// mcpHostingAvailable reports whether the account's plan can host an MCP
// server (`mcp server deploy` needs streaming). When the plan cannot be read
// it answers true and lets the MCP deploy report the error.
func mcpHostingAvailable() bool {
	client, err := authedClient()
	if err != nil {
		return true
	}
	account, err := client.Whoami(context.Background())
	return err != nil || api.Plan(account.Plan).StreamingEnabled()
}

// plainInitDeployArgs are the `gregale deploy` flags for tpl.
func plainInitDeployArgs(tpl, dir, slug, secretsFile string) []string {
	args := []string{"--template", tpl, "--name", slug}
	if tpl == templates.PrivateNode {
		args = privateNodeDeployArgs(dir, slug)
		if jsonOutput || !stdinIsTTY() {
			args = append(args, "--yes")
		}
	}
	if secretsFile != "" {
		args = append(args, "--secrets-file", secretsFile)
	}
	if templatesPublicOnPurpose[tpl] {
		args = append(args, "--no-require-authn")
	}
	return args
}

func rememberInitTemplate(tpl, dir, slug string) error {
	if tpl != templates.PrivateNode {
		return rememberInitApp(dir, slug)
	}
	if err := ensureProjectContextIgnored(dir); err != nil {
		return fmt.Errorf("ignore local context: %w", err)
	}
	_, err := saveProjectContext(dir, localProjectContext{Version: projectContextVersion, Project: slug, App: slug})
	return err
}

// rememberInitApp saves the app init --deploy created as dir's standalone
// default, so a later plain gregale deploy there updates it instead of
// creating an app named after the directory. init created dir empty, so no
// other saved default can be replaced.
func rememberInitApp(dir, slug string) error {
	if err := ensureProjectContextIgnored(dir); err != nil {
		return fmt.Errorf("ignore local context: %w", err)
	}
	_, err := saveProjectContext(dir, localProjectContext{Version: standaloneContextVersion, App: slug})
	return err
}

func docsURLForTemplate(name string) string {
	switch name {
	case templates.PrivateNode:
		return "https://gregale.dev/docs/quickstart#deploy-a-private-node-app-on-free"
	case "hello-node", "hello-python", "hello-go", "customer-platform":
		return deployFromSourceDocsURL
	case "function-node", "function-python", "function-go", "function-node24", "function-python313", "function-rust", "ai-chat",
		"coding-agent", "agent-stateless-node", "agent-team-node", "agent-infinity-rust":
		return functionsDocsURL
	case "cron-example", "cron-worker", "event-worker", "queue-worker", "slack-bot", "webhook-receiver":
		return eventDrivenDocsURL
	case "s3-uploader", "object-storage-node", "object-storage-python", "rest-api-postgres", "rest-api-postgres-python":
		return storageDocsURL
	case "secret-reload-node":
		return secretsDocsURL
	case "durable-entity-node":
		return "https://gregale.dev/docs/durable-entity-development"
	case "web-agent":
		return "https://gregale.dev/docs/deploy-ai-agent#put-an-agent-on-your-website"
	case "pr-reviewer":
		return "https://gregale.dev/docs/agents-as-code"
	case "agent-node":
		return "https://gregale.dev/docs/agents-typescript"
	case "agent-seller-node":
		return "https://gregale.dev/docs/sell-agents"
	case "agent-chat-node":
		return "https://gregale.dev/docs/agent-conversations"
	case "flags-node":
		return "https://gregale.dev/docs/flags"
	case "web-watch":
		return "https://gregale.dev/docs/mcp-hosting#agent-web-watch"
	case "data-api", "data-api-starter", "data-api-teams", "data-api-support-console":
		return "https://gregale.dev/docs/data-api"
	case "mcp-node", "mcp-node-tasks", "mcp-go", "mcp-go-tasks", "mcp-python", "mcp-python-tasks":
		return "https://gregale.dev/docs/mcp"
	case "customer-operation-export", "customer-operation-job-export", "customer-operation-workflow-export":
		return "https://gregale.dev/docs/operations"
	default:
		return cliDocsURL
	}
}

func writeInitJSON(stdout io.Writer, receipt initReceipt) int {
	if err := writeJSONTo(stdout, receipt); err != nil {
		return printErr("JSON encode failed", err)
	}
	return 0
}

// checkDestEmpty returns an error if path exists and is non-empty.
// A missing path is fine (the caller will MkdirAll); an empty
// existing path is also fine. The function is split out so the test
// can exercise the edge cases without spinning up a real FS tree.
func checkDestEmpty(path string) error {
	entries, err := os.ReadDir(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("directory is not empty (found %d entr%s); pick a fresh path or `rm -rf` first",
			len(entries), pluralY(len(entries)))
	}
	return nil
}

func pluralY(n int) string {
	if n == 1 {
		return "y"
	}
	return "ies"
}

// requireTemplateSecretsBeforeFirstStart refuses the first deploy of a
// template that cannot start without secrets when none are supplied. On
// production-us `gregale init --template ai-chat --deploy` built for 7.6
// minutes and then failed with "no provider key set" (hunt #9, H9-164). An
// existing app may already hold its secrets, so only a missing app is refused;
// when the lookup fails for another reason the deploy proceeds as before.
func requireTemplateSecretsBeforeFirstStart(ctx context.Context, apps interface {
	GetApp(context.Context, string) (api.AppResponse, error)
}, tpl, secretsFile string, createOnly bool, slug string) error {
	if tpl == "" || createOnly {
		return nil
	}
	var missing error
	if secretsFile == "" {
		missing = validateTemplateSecrets(tpl, nil)
	}
	// A binding never comes from a secrets file, so a secrets file does not
	// excuse it: object-storage-node deployed with its token file and crashed
	// on startup_unavailable for want of its bucket (prod hunt r41).
	binding := templateRequiredBindings[tpl]
	bucket := templateRequiredBuckets[tpl]
	if missing == nil && binding == "" && bucket == "" {
		return nil
	}
	var ae *APIError
	if _, err := apps.GetApp(ctx, slug); !errors.As(err, &ae) || ae.Problem.Status != http.StatusNotFound {
		return nil
	}
	if tpl == "web-watch" {
		return fmt.Errorf("web-watch needs PostgreSQL before its first start. Run `gregale deploy --create-only --template web-watch --name %s --no-require-authn`, attach DATABASE_URL and MIGRATION_DATABASE_URL, then follow README.md to deploy and schedule checks", slug)
	}
	if binding != "" {
		return fmt.Errorf("template %s needs a managed database binding (%s) before its first start, so nothing was deployed. As README.md \"Configure and deploy\" shows: reserve the app with `gregale deploy --create-only --path . --dockerfile --name %s`, run `gregale postgres attach <database> %s --access migration --env %s`, wait until `gregale postgres bindings get <binding-id>` reports ready (attach opens outbound TCP 5432), then deploy", tpl, binding, slug, slug, binding)
	}
	if bucket != "" {
		return fmt.Errorf("template %s needs a managed bucket before its first start, so nothing was deployed. As README.md shows: reserve the app with `gregale deploy --create-only --template %s --name %s`, run `%s`, then deploy with your secrets file", tpl, tpl, slug, strings.ReplaceAll(bucket, "<slug>", slug))
	}
	return fmt.Errorf("%w; template %s cannot start without them. Pass --secrets-file <file> on the first deploy, or reserve the app with --create-only, set them with `gregale env set --app %s ...`, then deploy", missing, tpl, slug)
}

// validateTemplateSecrets catches an incomplete first-deploy bundle before
// CreateApp runs. The handler remains the runtime source of truth, but this
// local guard turns the common missing-secret case into a no-side-effect CLI
// error. Optional template settings are intentionally not listed here.
func validateTemplateSecrets(tpl string, pairs []secretsPair) error {
	present := make(map[string]struct{}, len(pairs))
	values := make(map[string]string, len(pairs))
	for _, pair := range pairs {
		present[pair.Key] = struct{}{}
		values[pair.Key] = pair.Value
	}
	var missing []string
	for _, key := range templateRequiredSecrets[tpl] {
		if _, ok := present[key]; !ok || strings.TrimSpace(values[key]) == "" {
			missing = append(missing, key)
		}
	}
	if tpl == "web-watch" && len(missing) == 0 {
		if len(strings.TrimSpace(values["WATCH_TOKEN"])) < 32 {
			return errors.New("WATCH_TOKEN must contain at least 32 characters")
		}
	}
	if tpl == "web-agent" && len(missing) == 0 {
		if len(strings.TrimSpace(values["AGENT_SECRET"])) < 32 {
			return errors.New("AGENT_SECRET must contain at least 32 characters")
		}
	}
	if tpl == "ai-chat" {
		openAI := strings.TrimSpace(values["OPENAI_API_KEY"]) != ""
		anthropic := strings.TrimSpace(values["ANTHROPIC_API_KEY"]) != ""
		gateway := strings.TrimSpace(values["GREGALE_AI_INTEGRATION_ID"]) != ""
		gatewayProvider := strings.TrimSpace(values["GREGALE_AI_PROVIDER"])
		switch {
		case gateway && (openAI || anthropic):
			return errors.New("ai-chat gateway mode (GREGALE_AI_INTEGRATION_ID) must not also set OPENAI_API_KEY or ANTHROPIC_API_KEY")
		case gateway && gatewayProvider != "openai" && gatewayProvider != "anthropic":
			return errors.New("ai-chat gateway mode requires GREGALE_AI_PROVIDER=openai or anthropic")
		case !gateway && openAI == anthropic:
			return errors.New("ai-chat requires exactly one of OPENAI_API_KEY or ANTHROPIC_API_KEY, or GREGALE_AI_INTEGRATION_ID with GREGALE_AI_PROVIDER for the Gregale AI gateway")
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required secret(s): %s", strings.Join(missing, ", "))
	}
	return nil
}

// nextStepsFor returns the customer-facing "next:" lines printed after
// a successful materialization. Service templates use --secrets-file for
// their first deploy so app creation, secret sealing, and runtime startup
// happen in one supported sequence. The CLI always emits the docs link
// afterwards, so this helper omits it; see the print loop in runCmdInit.
//
// Adding a service template: append a case below AND add the matching
// --secrets-file example plus post-deploy `gregale secrets set` guidance in
// the template README so the README and CLI hint stay in lockstep.
func nextStepsFor(tpl string) []string {
	switch tpl {
	case templates.PrivateNode:
		return []string{"Review and deploy the internal app with gregale start <dest>."}
	case "coding-agent":
		return []string{
			"cd <dest> && npm ci --ignore-scripts && npm test",
			"npm run demo   # offline pull request review with simulated services",
			"Follow README.md to configure sandbox access, GitHub and the model before running a live review.",
		}
	case "customer-operation-workflow-export":
		return []string{
			"cd <dest> && npm install --ignore-scripts && npm test   # installs @gregale/sdk-node from npm",
			"gregale operation validate --dir . --app <slug> --plan hobby",
			"gregale operation types --dir . --app <slug> --plan hobby",
			"Add `types --check` and `cd <dest> && npm run typecheck` to CI.",
			"Configure public selectors and the customer login as described in README.md.",
			"Read RECOVERY.md before approving a workflow resume; confirmed prefixes and files are retained.",
			"Workflow admission remains closed pending native qualification; the starter does not enable it.",
		}
	case "customer-operation-job-export":
		return []string{
			"cd <dest> && npm install --ignore-scripts && npm test   # installs @gregale/sdk-node from npm",
			"Build and register Dockerfile.job as customer-export-job; wait for its image to become ready.",
			"gregale operation validate --dir . --app <slug> --plan pro",
			"gregale operation types --dir . --app <slug> --plan pro",
			"Add `types --check` and `cd <dest> && npm run typecheck` to CI.",
			"Configure the public API and app selectors as described in README.md.",
			"Customer admission remains closed pending native qualification; the starter does not enable it.",
		}
	case "customer-operation-export":
		return []string{
			"cd <dest> && npm install --ignore-scripts && npm test   # installs @gregale/sdk-node from npm",
			"gregale operation validate --dir . --app <slug> --plan hobby",
			"gregale operation types --dir . --app <slug> --plan hobby",
			"Add `types --check` and `cd <dest> && npm run typecheck` to CI.",
			"Configure a qualified preview deployment and customer credentials as described in README.md.",
			"Customer admission remains closed by default; the starter does not enable it.",
		}
	case "mcp-node-tasks":
		return []string{"cd <dest> && npm ci && npm test", "Read README.md: Tasks are off until you bind PostgreSQL, set MCP_TASK_OWNER_KEY and set tasks.enabled in gregale-mcp.json.", "gregale mcp server deploy --path <dest> --name <slug>"}
	case "mcp-node":
		return []string{"cd <dest> && npm ci && npm test", "Review gregale-mcp.json: the sample catalog is public; configure external OAuth before adding sensitive entries.", "gregale mcp server deploy --path <dest> --name <slug>", "gregale mcp server doctor --app <slug> --legacy --stream-tool stream_demo"}
	case "mcp-go-tasks":
		return []string{"cd <dest> && go test ./...", "Read README.md: Tasks are off until you bind PostgreSQL, set MCP_TASK_OWNER_KEY and set tasks.enabled in gregale-mcp.json.", "gregale mcp server deploy --path <dest> --name <slug>"}
	case "mcp-python-tasks":
		return []string{"cd <dest> && python -m venv .venv && . .venv/bin/activate && pip install -r requirements.txt", "python -m unittest", "Read README.md: Tasks are off until you bind PostgreSQL, set MCP_TASK_OWNER_KEY and set tasks.enabled in gregale-mcp.json.", "gregale mcp server deploy --path <dest> --name <slug>"}
	case "mcp-go":
		return []string{"cd <dest> && go test ./...", "Review gregale-mcp.json: the sample catalog is public; configure external OAuth before adding sensitive entries.", "gregale mcp server deploy --path <dest> --name <slug>"}
	case "mcp-python":
		return []string{"cd <dest> && python -m venv .venv && . .venv/bin/activate && pip install -r requirements.txt", "python -m unittest", "Review gregale-mcp.json: the sample catalog is public; configure external OAuth before adding sensitive entries.", "gregale mcp server deploy --path <dest> --name <slug>"}
	case "customer-platform":
		return []string{
			"Reserve the app, then attach managed runtime and migration bindings:",
			"  gregale deploy --create-only --template customer-platform --name <slug>",
			"  gregale postgres attach <database> <slug> --access read_write --env DATABASE_URL",
			"  gregale postgres attach <database> <slug> --access migration --env MIGRATION_DATABASE_URL",
			"Use a runtime role without superuser or BYPASSRLS privileges.",
			"postgres attach opens outbound TCP 5432 itself; only an external PostgreSQL needs `gregale app <slug> egress-ports add 5432` (Pro/Scale).",
			"  cd <dest> && gregale deploy --name <slug> --platform-tenant-required --no-require-authn",
			"The Procfile release command installs the tenant-scoped document schema before activation.",
			"Onboard customers locally with `node tools/customer.js onboard <slug> <external-ref> <customer-name>`.",
			"Read README.md for external database secrets, credential issuance, rotation, usage, and suspension.",
		}
	case "object-storage-python":
		return []string{
			"cd <dest> && python -m venv .venv && . .venv/bin/activate && pip install -r requirements.txt",
			"python -m unittest discover -s tests -v",
			"Reserve the app, then attach a private managed bucket:",
			"  gregale deploy --create-only --template object-storage-python --name <slug>",
			"  gregale add bucket assets --app <slug> --permission read_write --prefix GREGALE_S3_ASSETS",
			"Set STORAGE_APP_TOKEN from a 0600 secrets file outside the source directory; see README.md.",
			"  cd <dest> && gregale deploy --name <slug> --secrets-file <secrets-file> --no-require-authn",
			"  (public on purpose: the app checks STORAGE_APP_TOKEN itself, and a Gregale API key would take the same Authorization header)",
			"Use a Bearer token for PUT/GET /objects/<key>; read /readyz (adoption and restore readiness) with `gregale release verify <deployment-id> --app <slug> --path /readyz`: the edge answers it publicly.",
		}
	case "object-storage-node":
		return []string{
			"cd <dest> && npm ci --ignore-scripts && npm test",
			"Reserve the app, then attach a private managed bucket:",
			"  gregale deploy --create-only --template object-storage-node --name <slug>",
			"  gregale add bucket assets --app <slug> --permission read_write --prefix GREGALE_S3_ASSETS",
			"Set STORAGE_APP_TOKEN from a 0600 secrets file outside the source directory; see README.md.",
			"  cd <dest> && gregale deploy --name <slug> --secrets-file <secrets-file> --no-require-authn",
			"  (public on purpose: the app checks STORAGE_APP_TOKEN itself, and a Gregale API key would take the same Authorization header)",
			"Use a Bearer token for PUT/GET /objects/<key>; read /readyz (storage adoption and restore readiness) with `gregale release verify <deployment-id> --app <slug> --path /readyz`: the edge answers it publicly.",
		}
	case "s3-uploader":
		return []string{
			"Create a 0600 secrets file outside this directory (one KEY=VALUE per line):",
			"  S3_BUCKET=...",
			"  S3_REGION=...",
			"  S3_ACCESS_KEY_ID=...",
			"  S3_SECRET_ACCESS_KEY=...",
			"  (optionally S3_ENDPOINT=https://<account>.r2.cloudflarestorage.com for R2/B2)",
			"First deploy with secrets sealed before startup:",
			"  cd <dest> && gregale deploy --secrets-file <secrets-file>",
			"After the app exists, rotate/add with `gregale env set --app <slug> ...`.",
			"Or reserve the app before setting secrets separately:",
			"  gregale deploy --create-only --template s3-uploader --name <slug>",
			"  gregale env set --app <slug> S3_BUCKET=... S3_REGION=... S3_ACCESS_KEY_ID=... S3_SECRET_ACCESS_KEY=...",
			"  cd <dest> && gregale deploy",
		}
	case "slack-bot":
		return []string{
			"Create a 0600 secrets file outside this directory (one KEY=VALUE per line):",
			"  SLACK_SIGNING_SECRET=...",
			"  (optional SLACK_BOT_TOKEN=xoxb-...)",
			"First deploy with secrets sealed before startup:",
			"  cd <dest> && gregale deploy --secrets-file <secrets-file> --no-require-authn",
			"  (public on purpose: the sender cannot present a Gregale API key; the handler checks the sender's own secret or signature)",
			"After the app exists, rotate/add with `gregale env set --app <slug> ...`.",
			"Or reserve the app before setting secrets separately:",
			"  gregale deploy --create-only --template slack-bot --name <slug>",
			"  gregale env set --app <slug> SLACK_SIGNING_SECRET=... SLACK_BOT_TOKEN=xoxb-...",
			"  cd <dest> && gregale deploy --no-require-authn",
		}
	case "auth":
		return []string{"Deploy application Auth bound to a ready managed database:", "  gregale auth create <slug> --database <database> --site-url https://app.example.com", "See README.md for sign-up, tokens and Data API RLS."}
	case "data-api":
		return []string{"Create the Data API with its database and application JWT issuer:", "  gregale data-api create <slug> --database <database> --issuer https://issuer.example --jwks-url https://issuer.example/jwks --audience <audience>", "Generate typed database contracts:", "  gregale data-api types <slug> --output database.types.ts", "See README.md for migration and RLS setup."}
	case "data-api-support-console":
		return []string{"Run the synthetic staff sign-in demo:", "  cd <dest> && npm ci && npm run demo", "Configure your OIDC provider, read-only API tokens and approved support views using README.md.", "Run npm test before deploying the console; the demo is never used in production."}
	case "data-api-teams":
		return []string{
			"Install the approved matching SDK bundle:",
			"  cd <dest> && gregale data-api install --bundle /path/to/data-api-bundle.json --client-directory client",
			"Verify the client, team access and reliable save scenarios:",
			"  gregale data-api serve --port 0 --once --check-types --check",
			"Start the API with `gregale data-api serve --port 0 --check` and follow README.md for the dashboard.",
			"The seed identities are local test data; provision real membership through reviewed owner migrations.",
		}
	case "data-api-starter":
		return []string{
			"With Node.js 22+, npm and local Docker, run the starter scenarios:",
			"  cd <dest> && gregale data-api serve --port 0 --once --replay data-api.requests.json",
			"Read README.md to reserve the migration app and attach its managed migration binding.",
			"Pin the paired CLI and SDK with node tools/artifacts.mjs pin /path/to/bundle/data-api-bundle.json.",
			"Create the Data API with your application JWT issuer, then automate changes:",
			"  gregale data-api sync notes-data --config data-api.json",
			"The scaffold includes versioned migrations, two-user RLS checks and application CI.",
		}
	case "web-watch":
		return []string{
			"Create a 0600 secrets file outside the project with a random WATCH_TOKEN (at least 32 characters).",
			"  gregale deploy --create-only --template web-watch --name <slug> --no-require-authn",
			"  gregale postgres attach <database> <slug> --access read_write --env DATABASE_URL",
			"  gregale postgres attach <database> <slug> --access migration --env MIGRATION_DATABASE_URL",
			"  cd <dest> && gregale deploy --source=worktree --name <slug> --secrets-file <secrets-file> --no-require-authn",
			"  gregale cron create --app <slug> --schedule '* * * * *' --path /tick --skip-if-running",
			"Connect to /mcp with the WATCH_TOKEN bearer. See README.md for search, webhooks and cron limits.",
		}
	case "rest-api-postgres", "rest-api-postgres-python":
		return []string{
			"Reserve the app, then attach managed runtime and migration bindings:",
			"  gregale deploy --create-only --template " + tpl + " --name <slug>",
			"  gregale postgres attach <database> <slug> --access read_write --env DATABASE_URL",
			"  gregale postgres attach <database> <slug> --access migration --env MIGRATION_DATABASE_URL",
			"postgres attach opens outbound TCP 5432 itself; only an external PostgreSQL needs `gregale app <slug> egress-ports add 5432` (Pro/Scale).",
			"  cd <dest> && gregale deploy --name <slug>",
			"The Procfile release command creates the schema before activation.",
			"For external PostgreSQL, run migrations locally; see README.md for gregale env set and --secrets-file setup.",
		}
	case "secret-reload-node":
		return []string{
			"Create a 0600 secrets file outside this directory (one KEY=VALUE per line):",
			"  DATABASE_URL=postgres://user:pass@host/db?sslmode=require",
			"First deploy with secrets sealed before startup:",
			"  cd <dest> && gregale deploy --secrets-file <secrets-file>",
			"After the app exists, rotate the credential with `gregale env rotate --app <slug> ... --wait-for-ack`.",
		}
	case "cron-example":
		// Prod hunt r39: the steps ended at deploy, so `init --deploy` left an
		// app that nothing ever called; the schedule was only in README.md.
		return []string{
			"cd <dest> && gregale deploy",
			"Schedule it (a POST to / every 5 minutes):",
			"  cd <dest> && gregale cron create --schedule '*/5 * * * *' --path /",
			"Watch it fire: cd <dest> && gregale logs --follow",
		}
	case "cron-worker":
		return []string{
			"Create a 0600 secrets file outside this directory (one KEY=VALUE per line):",
			"  QSTASH_CURRENT_SIGNING_KEY=...",
			"  QSTASH_NEXT_SIGNING_KEY=...",
			"  UPSTASH_REDIS_REST_URL=...",
			"  UPSTASH_REDIS_REST_TOKEN=...",
			"First deploy with secrets sealed before startup:",
			"  cd <dest> && gregale deploy --secrets-file <secrets-file> --no-require-authn",
			"  (public on purpose: the sender cannot present a Gregale API key; the handler checks the sender's own secret or signature)",
			"Then wire QStash to invoke the function (curl or the QStash dashboard).",
			"After the app exists, rotate/add with `gregale env set --app <slug> ...`.",
			"Or reserve the app before setting secrets separately:",
			"  gregale deploy --create-only --template cron-worker --name <slug>",
			"  gregale env set --app <slug> QSTASH_CURRENT_SIGNING_KEY=... QSTASH_NEXT_SIGNING_KEY=... UPSTASH_REDIS_REST_URL=... UPSTASH_REDIS_REST_TOKEN=...",
			"  cd <dest> && gregale deploy --no-require-authn",
		}
	case "webhook-receiver":
		return []string{
			"Create a 0600 secrets file outside this directory (one KEY=VALUE per line):",
			"  WEBHOOK_SECRET=$(openssl rand -hex 32)",
			"  (optional WEBHOOK_ALLOWED_PATHS=/stripe,/github)",
			"First deploy with secrets sealed before startup:",
			"  cd <dest> && gregale deploy --secrets-file <secrets-file> --no-require-authn",
			"  (public on purpose: the sender cannot present a Gregale API key; the handler checks the sender's own secret or signature)",
			"Wire the provider's webhook URL to https://<slug>.gregale.app/<your-path>.",
			"After the app exists, rotate/add with `gregale env set --app <slug> ...`.",
		}
	case "pr-reviewer":
		return []string{
			"cd <dest> && gregale agent validate",
			"Reserve the app and give your account a model key, named as in gregale.yaml:",
			"  gregale deploy --create-only --name <slug>",
			"  OPENAI_API_KEY=sk-... gregale add ai --app <slug> --provider openai --name openai --no-env",
			"Deploy; the test cases run first, and each is a run you pay for:",
			"  gregale deploy --name <slug>",
			"See README.md to review your repository's pull requests.",
		}
	case "agent-node":
		return []string{
			"cd <dest> && npm install && npm test   # writes the lockfile the deploy needs; no model key",
			"Reserve the app and give your account an Anthropic key:",
			"  gregale deploy --create-only --name <slug>",
			"  ANTHROPIC_API_KEY=sk-ant-... gregale add ai --app <slug> --provider anthropic --name anthropic --no-env",
			"Deploy; the test cases run first, and each is a run you pay for:",
			"  gregale deploy --name <slug>",
		}
	case "web-agent":
		return []string{
			"Edit agent.md (instructions), knowledge/ and agent.json (name, sites that may show the chat), then:",
			"  cd <dest> && gregale deploy --create-only --name <slug>",
			"  ANTHROPIC_API_KEY=sk-ant-... gregale add ai --app <slug> --provider anthropic",
			"Create a 0600 secrets file outside this directory with AGENT_SECRET=<output of openssl rand -hex 32>, and deploy:",
			"  gregale deploy --name <slug> --secrets-file <secrets-file> --no-require-authn",
			"Cap the spend with the integration ID that `gregale add ai` printed:",
			"  gregale ai policy <integration-id> --daily-cost 5 --user-daily-tokens 200000",
			"Then add this to your site, with the app's URL:",
			"  <script src=\"https://<your-app-url>/agent.js\" defer></script>",
		}
	case "ai-chat":
		return []string{
			"Create a 0600 secrets file outside this directory (set exactly one provider key):",
			"  OPENAI_API_KEY=sk-...  (or ANTHROPIC_API_KEY=sk-ant-...)",
			"  (or, for the Gregale AI gateway with no key in the app:",
			"   GREGALE_AI_INTEGRATION_ID=<integration-uuid> and GREGALE_AI_PROVIDER=openai|anthropic)",
			"  (optional OPENAI_MODEL=... and SYSTEM_PROMPT=...)",
			"First deploy with secrets sealed before startup:",
			"  cd <dest> && gregale deploy --secrets-file <secrets-file>",
			"After the app exists, rotate/add with `gregale env set --app <slug> ...`.",
			"Or reserve the app before setting secrets separately:",
			"  gregale deploy --create-only --template ai-chat --name <slug>",
			"  gregale env set --app <slug> OPENAI_API_KEY=sk-... (or ANTHROPIC_API_KEY=sk-ant-...)",
			"  cd <dest> && gregale deploy",
		}
	default:
		// The seven pre-existing templates don't need secrets; print
		// the bare deploy hint. Keeps the existing
		// `gregale deploy --template=hello-node` workflow discoverable
		// from `gregale init --template=hello-node` too.
		return []string{
			"Deploy from the new directory:",
			"  cd <dest> && gregale deploy",
		}
	}
}

// initWriteMCP is cleared by `gregale init --no-mcp`.
var initWriteMCP = true

// writeProjectMCPConfig adds a .mcp.json naming Gregale's hosted MCP server,
// so Claude Code and Cursor offer it to anyone who opens the project. It
// holds no secret: the agent signs in through the browser. A template that
// ships its own .mcp.json keeps it. Returns the path written, or "".
func writeProjectMCPConfig(dest string) (string, error) {
	if !initWriteMCP {
		return "", nil
	}
	path := filepath.Join(dest, ".mcp.json")
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	config := map[string]any{"mcpServers": map[string]any{mcpServerName: map[string]any{
		"type": "http",
		"url":  strings.TrimRight(apiBase(), "/") + "/mcp",
	}}}
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		return "", err
	}
	return path, nil
}
