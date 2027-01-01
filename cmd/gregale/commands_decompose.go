package main

// commands_decompose.go — Phase 3 repo decomposition CLI surface.
//
// Two new dispatch entries (registered in main.go):
//
//	gregale scan     — dry-run; renders the plan as a table or --json
//	gregale deploy   — extends cmdDeployTarball with --yes, --json,
//	                   --project, --only, --project-slug for the one-key provision
//	                   flow on top of the existing --tarball/--image/
//	                   --template paths.
//
// Mutual exclusion: scan takes --tarball XOR --path XOR --repo (exactly
// one); the same flags are accepted on deploy with --yes/--json/--only
// to trigger the transactional apply.
//
// The CLI mirrors §4 acceptance verbatim: "gregale deploy on the fixture
// repo creates 3 apps + 1 cron on one keypress; over-quota creates
// nothing; --json output is byte-stable." Test coverage lives in
// commands_decompose_test.go (Phase 3 task #49).

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/capgrant"
	"gopkg.in/yaml.v3"
)

func validateProjectEnvironmentFlag(environment string) error {
	if environment == "" {
		return nil
	}
	if !api.ValidProjectEnvironmentSlug(environment) {
		return fmt.Errorf("must be a lowercase project environment slug; got %q", environment)
	}
	if problem := api.ValidateScope(environment); problem != nil {
		return &api.APIError{Problem: *problem}
	}
	return nil
}

// cmdScan is the dry-run entry point.
//
//	gregale scan [--tarball X | --path Y | --repo owner/name] \
//	             [--project-slug S] [--only a,b,c] [--ref REF] \
//	             [--repository owner/name] [--install-id N]
//
// Renders the plan as a table by default; --json emits the server's
// PlanResponse bytes verbatim. Never writes; can_apply=false on
// over-quota surfaces the limit problem from the same response.
func cmdScan(args []string) int {
	fs := newFlagSet("scan", flag.ContinueOnError)
	tarball := fs.String("tarball", "", "path to source .tar.gz")
	pathFlag := fs.String("path", "", "path to local repo dir (auto-packed)")
	repo := fs.String("repo", "", "github owner/name to fetch tarball for")
	bindingRepo := fs.String("repository", "", "GitHub owner/name to bind to the project (defaults to --repo)")
	ref := fs.String("ref", "main", "git ref for --repo")
	only := fs.String("only", "", "comma-separated workloads to apply; retain unselected project workloads")
	// ADR-124 inverse-allowlist. Mutex with --only (overlap rejected
	// server-side with code='exclude_only_overlap').
	exclude := fs.String("exclude", "", "comma-separated workload names to omit (ADR-124)")
	// ADR-124 two-section render toggle. Default keeps the legacy
	// single-section plan; operators running the new blast-radius
	// preview opt in explicitly so the default behaviour for scripts
	// and CI is unchanged.
	showAffected := fs.Bool("show-affected", false, "render the WillDeploy + Unaffected tables (ADR-124)")
	// Detector explainability is opt-in so the default table remains
	// byte-compatible for scripts and existing operators. JSON already
	// carries the structured detected_by field when the server supports it.
	explain := fs.Bool("explain", false, "show detector provenance and skipped/merged decisions")
	// ADR-124 follow-up #3 (PR-B commit 5): --persist-exclude on
	// `scan` is a no-op (scan never writes); accepted for symmetry
	// with `deploy` so a single flag set can be reused across the
	// scan + apply pair. The handler ignores it on the scan path.
	persistExclude := fs.Bool("persist-exclude", false, "record --exclude slugs into deployment_scope_exclusions (apply path only; ADR-124 follow-up #3)")
	environment := fs.String("environment", "", "registered project environment to scan")
	projectSlug := fs.String("project-slug", "", "kebab slug; default = repo dir basename")
	installID := fs.Int64("install-id", 0, "optional GitHub installation id; normally resolved from the connected account")
	prodBranch := fs.String("production-branch", "main", "production branch for the project")
	if err := fs.Parse(args); err != nil {
		PrintUsage(os.Stderr, "usage: gregale scan [--tarball P] [--path DIR] [--repo OWNER/NAME] [--repository OWNER/NAME --install-id N] [--production-branch BRANCH] [--show-affected] [--explain] [--exclude NAME,…]", "scan")
		return 1
	}
	// `scan ./my-app` answered only "unexpected positional argument" on
	// production-us rc.294 while `doctor ./my-app` takes the directory
	// positionally (Hunt 14 H14-64).
	if dir, ok := sourceDirPositional(fs); ok && *pathFlag == "" && *tarball == "" && *repo == "" {
		*pathFlag = dir
	} else if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	projectSlugExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "project-slug" {
			projectSlugExplicit = true
		}
	})
	resolvedEnvironment, resolveErr := resolveEnvironmentFlagOrContext(*environment)
	if resolveErr != nil {
		return printErr("Could not read local project context", resolveErr)
	}
	*environment = resolvedEnvironment

	// Exactly one of --tarball / --path / --repo. Default --path $PWD
	// when stdin is a TTY and no flag is set (issue #313 zero-config).
	if projectSlugExplicit && !api.ValidProjectSlug(*projectSlug) {
		return printErr("Invalid --project-slug", projectSlugValidationError(*projectSlug))
	}
	if err := validateProjectEnvironmentFlag(*environment); err != nil {
		return printErr("Invalid --environment", err)
	}
	if *repo != "" {
		return runConnectedRepoScan(connectedRepoScanOptions{
			tarball: *tarball, path: *pathFlag, repo: *repo, ref: *ref,
			projectSlug: *projectSlug, bindingRepo: *bindingRepo,
			productionBranch: *prodBranch, installID: *installID,
			only: *only, exclude: *exclude, environment: *environment, showAffected: *showAffected, explain: *explain,
		})
	}
	srcPath, sourceName, cleanup, err := resolveScanSource(*tarball, *pathFlag, *repo, *ref, *installID)
	if err != nil {
		return printErr("Could not resolve source", err)
	}
	defer cleanup()

	if *projectSlug == "" && *tarball == "" {
		// The names deploy uses: gregale.yaml, then the Compose project name
		// (prod hunt r189).
		dir := *pathFlag
		if dir == "" {
			dir = "."
		}
		if name := committedProjectName(dir); name != "" {
			*projectSlug = sanitizeProjectSlug(name)
		} else if name := composeProjectName(dir); name != "" {
			*projectSlug = sanitizeProjectSlug(name)
		}
	}
	if *projectSlug == "" {
		*projectSlug = defaultProjectSlug(sourceName)
	}
	if !api.ValidProjectSlug(*projectSlug) {
		return printErr("Invalid --project-slug", projectSlugValidationError(*projectSlug))
	}
	if *bindingRepo == "" {
		*bindingRepo = *repo
	}

	client, err := authedClientWithDeployTimeout(2 * time.Minute)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	onlyList := splitCSV(*only)
	excludeList := splitCSV(*exclude)
	// Client-side mirror of the server's mutex validation. The
	// server is still authoritative (returns 409 on overlap); this
	// avoids a needless round-trip when the operator typos both
	// flags. intersect(empty) short-circuits on either side.
	if ok, clash := intersect(onlyList, excludeList); ok {
		return printErr("Invalid flags", fmt.Errorf(
			"--only and --exclude share workload(s): %s",
			strings.Join(clash, ", ")))
	}
	// srcPath was either customer-supplied (--tarball / --path) or
	// resoled by the CLI (autoPackCwd tmp / curl repo tmp). Both pass
	// through openCustomerFile so the lint tripwire's symlink-follow
	// guarantee (commands5.go) covers the Phase 3 paths too.
	src, err := openCustomerFile(srcPath)
	if err != nil {
		return printErr("Could not open source", err)
	}
	defer func() { _ = src.Close() }()
	plan, err := client.ScanProjectWithBindingEnvironment(ctx, src, sourceName, *projectSlug, *bindingRepo, *prodBranch, *installID, onlyList, excludeList, *persistExclude, false, *environment)
	if err != nil {
		return printErr("Scan failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(withFeatureHints(plan)))
	}
	return printPlanTextWithExplain(osStdout, plan, excludeList, *showAffected, *explain)
}

type connectedRepoScanOptions struct {
	tarball, path, repo, ref, projectSlug, bindingRepo, productionBranch string
	only, exclude, environment                                           string
	installID                                                            int64
	showAffected, explain                                                bool
}

func runConnectedRepoScan(opts connectedRepoScanOptions) int {
	if opts.tarball != "" || opts.path != "" {
		return printErr("Could not resolve source", errors.New("--tarball, --path, and --repo are mutually exclusive"))
	}
	if err := validateRepoSlug(opts.repo); err != nil {
		return printErr("Could not resolve source", fmt.Errorf("invalid --repo: %w", err))
	}
	if err := validateGitHubRef(opts.ref); err != nil {
		return printErr("Could not resolve source", fmt.Errorf("invalid --ref: %w", err))
	}
	if opts.installID < 0 {
		return printErr("Invalid --install-id", errors.New("must be zero or a positive integer"))
	}
	if opts.projectSlug == "" {
		opts.projectSlug = defaultProjectSlug(filepath.Base(opts.repo) + ".tar.gz")
	}
	if !api.ValidProjectSlug(opts.projectSlug) {
		return printErr("Invalid --project-slug", projectSlugValidationError(opts.projectSlug))
	}
	if opts.bindingRepo == "" {
		opts.bindingRepo = opts.repo
	}
	if err := validateRepoSlug(opts.bindingRepo); err != nil {
		return printErr("Invalid --repository", err)
	}
	if opts.productionBranch == "" {
		opts.productionBranch = "main"
	}
	if err := validateGitHubRef(opts.productionBranch); err != nil {
		return printErr("Invalid --production-branch", err)
	}
	if err := validateProjectEnvironmentFlag(opts.environment); err != nil {
		return printErr("Invalid --environment", err)
	}
	return executeConnectedRepoScan(opts)
}

func executeConnectedRepoScan(opts connectedRepoScanOptions) int {
	onlyList, excludeList := splitCSV(opts.only), splitCSV(opts.exclude)
	if ok, clash := intersect(onlyList, excludeList); ok {
		return printErr("Invalid flags", fmt.Errorf("--only and --exclude share workload(s): %s", strings.Join(clash, ", ")))
	}
	client, err := authedClientWithDeployTimeout(2 * time.Minute)
	if err != nil {
		return printErr("Not logged in", err)
	}
	plan, err := client.ScanProjectSourceRef(context.Background(), api.ProjectSourceRefScanRequest{
		Repo: opts.repo, Ref: opts.ref, ProjectSlug: opts.projectSlug,
		RepoFullName: opts.bindingRepo, ProductionBranch: opts.productionBranch,
		InstallID: opts.installID, Only: onlyList, Exclude: excludeList,
		Environment: opts.environment,
	})
	if err != nil {
		return printErr("Scan failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(withFeatureHints(plan)))
	}
	return printPlanTextWithExplain(osStdout, plan, excludeList, opts.showAffected, opts.explain)
}

// executeConnectedRepoPreview is the read-only source-ref counterpart used by
// `gregale deploy --dry-run/--diff --repo ...`. Source-ref deploys do not have
// local bytes for the single-app diff engine, so the connected project scanner
// is the authoritative preview: it fetches the requested immutable ref and
// returns the same plan that a project apply would use, without creating an
// app, deployment, or binding.
func executeConnectedRepoPreview(ctx context.Context, opts connectedRepoScanOptions, emitJSON, strict, noTriggers bool) int {
	_, plan, _, excludeList, code := connectedRepoPlan(ctx, opts, noTriggers)
	if code != 0 {
		return code
	}
	if emitJSON {
		if code := jsonOut(writeJSON(withFeatureHints(plan))); code != 0 {
			return code
		}
		if strict && !plan.CanApply {
			return 1
		}
		return 0
	}
	code = printPlanTextWithExplain(osStdout, plan, excludeList, opts.showAffected, opts.explain)
	if code != 0 {
		return code
	}
	if strict && !plan.CanApply {
		return printErr("Project plan cannot be applied", planBlockedError(plan))
	}
	return 0
}

// connectedRepoPlan validates the connected-repository options and has the
// control plane scan the requested ref. A non-zero code means the failure was
// already reported.
func connectedRepoPlan(ctx context.Context, opts connectedRepoScanOptions, noTriggers bool) (*Client, api.PlanResponse, []string, []string, int) {
	fail := func(code int) (*Client, api.PlanResponse, []string, []string, int) {
		return nil, api.PlanResponse{}, nil, nil, code
	}
	if opts.tarball != "" || opts.path != "" {
		return fail(printErr("Could not resolve source", errors.New("--tarball, --path, and --repo are mutually exclusive")))
	}
	if err := validateRepoSlug(opts.repo); err != nil {
		return fail(printErr("Could not resolve source", fmt.Errorf("invalid --repo: %w", err)))
	}
	if err := validateGitHubRef(opts.ref); err != nil {
		return fail(printErr("Could not resolve source", fmt.Errorf("invalid --ref: %w", err)))
	}
	if !api.ValidProjectSlug(opts.projectSlug) {
		return fail(printErr("Invalid --project-slug", projectSlugValidationError(opts.projectSlug)))
	}
	if opts.bindingRepo == "" {
		opts.bindingRepo = opts.repo
	}
	if err := validateRepoSlug(opts.bindingRepo); err != nil {
		return fail(printErr("Invalid --repository", err))
	}
	if opts.productionBranch == "" {
		opts.productionBranch = "main"
	}
	if err := validateGitHubRef(opts.productionBranch); err != nil {
		return fail(printErr("Invalid --production-branch", err))
	}
	if opts.installID < 0 {
		return fail(printErr("Invalid --install-id", errors.New("must be zero or a positive integer")))
	}
	if err := validateProjectEnvironmentFlag(opts.environment); err != nil {
		return fail(printErr("Invalid --environment", err))
	}
	onlyList, excludeList := splitCSV(opts.only), splitCSV(opts.exclude)
	if ok, clash := intersect(onlyList, excludeList); ok {
		return fail(printErr("Invalid flags", fmt.Errorf("--only and --exclude share workload(s): %s", strings.Join(clash, ", "))))
	}
	client, err := authedClientWithDeployTimeout(2 * time.Minute)
	if err != nil {
		return fail(printErr("Not logged in", err))
	}
	plan, err := client.ScanProjectSourceRef(ctx, api.ProjectSourceRefScanRequest{
		Repo: opts.repo, Ref: opts.ref, ProjectSlug: opts.projectSlug,
		RepoFullName: opts.bindingRepo, ProductionBranch: opts.productionBranch,
		InstallID: opts.installID, Only: onlyList, Exclude: excludeList,
		Environment: opts.environment, NoTriggers: noTriggers, Adopt: api.ProjectAdoptFromContext(ctx),
	})
	if err != nil {
		return fail(printErr("Scan failed", err))
	}
	return client, plan, onlyList, excludeList, 0
}

// runProjectDeployPreviewWithMode is the read-only preview path for
// `gregale deploy --dry-run/--diff --project-slug ...` and the
// corresponding `--only` form. Project apply is planned by ScanProject,
// not by the single-app deploy-diff engine, so using the same endpoint here
// keeps preview and apply semantically identical (issue #1976).
//
// The response is rendered exactly like `gregale scan`: JSON emits the
// PlanResponse wire shape verbatim, while human output includes workloads,
// managed services, warnings, and the optional affected-set partition. The
// scan endpoint is read-only even when the apply-only `--persist-exclude` flag
// was present; this helper deliberately does not have access to that flag so a
// preview cannot accidentally persist state. Strict previews return a
// non-zero status when the plan cannot be applied; lenient previews retain the
// rendered plan and return zero.
func runProjectDeployPreviewWithMode(
	ctx context.Context,
	client *api.Client,
	tarball, projectSlug, bindingRepo, productionBranch, only, exclude string,
	installID int64,
	showAffected, emitJSON, strict, noTriggers bool, environment string,
	platformTenantRequired ...*bool,
) int {
	if tarball == "" {
		return printErr("One-key provision requires --tarball, --template, or a TTY cwd",
			errors.New("no source resolved"))
	}

	onlyList := splitCSV(only)
	excludeList := splitCSV(exclude)
	if ok, clash := intersect(onlyList, excludeList); ok {
		return printErr("Invalid flags", fmt.Errorf(
			"--only and --exclude share workload(s): %s",
			strings.Join(clash, ", "))) // keep preview parity with apply
	}

	src, err := openCustomerFile(tarball)
	if err != nil {
		return printErr("Could not open tarball", err)
	}
	defer func() { _ = src.Close() }()

	plan, err := client.ScanProjectWithBindingEnvironment(ctx, src, filepath.Base(tarball), projectSlug,
		bindingRepo, productionBranch, installID, onlyList, excludeList, false, noTriggers, environment, platformTenantRequired...)
	if err != nil {
		return printErr("Scan failed", err)
	}
	if images := previewLocalImages(ctx); len(images) > 0 {
		if err := localImagesPlanProblem(plan, images); err != nil {
			return printErr("Local images unavailable", err)
		}
	}
	if emitJSON {
		if code := jsonOut(writeJSON(withFeatureHints(plan))); code != 0 {
			return code
		}
		if strict && !plan.CanApply {
			return 1
		}
		return 0
	}
	printPlanText(osStdout, plan, excludeList, showAffected)
	if strict && !plan.CanApply {
		return 1
	}
	return 0
}

// resolveScanSource normalises local input (--tarball / --path) into a
// (path, sourceName, cleanup, err). Repository input is handled before this
// function by runConnectedRepoScan so installation credentials stay server-side.
func resolveScanSource(
	tarball, pathFlag, repo, ref string, installID int64,
) (string, string, func(), error) {
	chosen := 0
	if tarball != "" {
		chosen++
	}
	if pathFlag != "" {
		chosen++
	}
	if repo != "" {
		chosen++
	}
	if chosen > 1 {
		return "", "", func() {}, errors.New("--tarball, --path, and --repo are mutually exclusive")
	}
	if tarball != "" {
		return tarball, filepath.Base(tarball), func() {}, nil
	}
	if pathFlag != "" {
		// Secret-scan runs on the explicit path the same way it does for
		// the cwd path below — any source tree the customer packs goes
		// through the same pre-upload credential check. We use
		// modeSourceTree here because plan-time resolution walks the
		// whole tree (the per-file body scan is cheaper than re-walking
		// once for .env and once for everything else).
		overrides, scanFindings, scanErr := scanAndRedactEnvFiles(pathFlag, modeSourceTree)
		if scanErr != nil {
			return "", "", func() {}, fmt.Errorf("secret scan failed: %w", scanErr)
		}
		renderSecretScanWarnings(scanFindings, osStderr)
		path, _, n, err := autoPackCwd(pathFlag, defaultZeroConfigSourceCapMB, overrides)
		if err != nil {
			return "", "", func() {}, err
		}
		_ = n
		return path, sourceNameForPath(pathFlag) + ".tar.gz", func() { _ = os.Remove(path) }, nil
	}
	if repo != "" {
		return "", "", func() {}, errors.New("--repo must use the connected repository scan endpoint")
	}
	// zero-config: stdin is a TTY → pack $PWD (issue #313)
	if stdoutIsTTY() && stdinIsTTY() {
		cwd, err := os.Getwd()
		if err != nil {
			return "", "", func() {}, err
		}
		overrides, scanFindings, scanErr := scanAndRedactEnvFiles(cwd, modeSourceTree)
		if scanErr != nil {
			return "", "", func() {}, fmt.Errorf("secret scan failed: %w", scanErr)
		}
		renderSecretScanWarnings(scanFindings, osStderr)
		path, _, n, err := autoPackCwd(cwd, defaultZeroConfigSourceCapMB, overrides)
		if err != nil {
			return "", "", func() {}, err
		}
		_ = n
		return path, filepath.Base(cwd) + ".tar.gz", func() { _ = os.Remove(path) }, nil
	}
	return "", "", func() {}, errors.New("one of --tarball, --path, --repo, or a TTY cwd is required")
}

// defaultProjectSlug derives a kebab slug from the source path's
// final component, stripping archive-style suffixes (.tar.gz, .tgz).
// Returns "" when the path is empty so the apid server falls back
// to its project-<random> default. The two-step strip is intentional
// — a single filepath.Ext() call only drops ".gz" and leaves ".tar"
// in the slug, which customers typing "deploy fixture.tar.gz" would
// not expect.
// composeFileNames are the Compose files Gregale reads as a project, in
// Compose's own lookup order.
var composeFileNames = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

// composeFileIn returns the first Compose file at the root of dir, or "".
func composeFileIn(dir string) string {
	for _, file := range composeFileNames {
		if info, err := os.Stat(filepath.Join(dir, file)); err == nil && info.Mode().IsRegular() {
			return file
		}
	}
	return ""
}

// composeProjectName returns the top-level `name:` of the compose file in
// dir, or "" when there is none. Compose uses it as the project name, so
// it is the project slug a redeploy from a renamed directory must keep.
func composeProjectName(dir string) string {
	for _, file := range composeFileNames {
		raw, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			continue
		}
		var doc struct {
			Name string `yaml:"name"`
		}
		if yaml.Unmarshal(raw, &doc) != nil {
			return ""
		}
		return strings.TrimSpace(doc.Name)
	}
	return ""
}

func defaultProjectSlug(p string) string {
	if p == "" {
		return ""
	}
	base := filepath.Base(p)
	for _, suffix := range []string{".tar.gz", ".tgz", ".zip"} {
		if strings.HasSuffix(base, suffix) {
			base = strings.TrimSuffix(base, suffix)
			break
		}
	}
	base = strings.TrimSuffix(base, filepath.Ext(base))
	return sanitizeProjectSlug(base)
}

// sourceNameForPath returns the stable source identity used as the multipart
// filename and, by default, as the project slug. Resolving relative paths is
// important for the common `gregale scan --path .` form: filepath.Base(".")
// is ".", which sanitized to the generic "project" slug and disconnected
// the scan from the directory the user actually selected.
func sourceNameForPath(p string) string {
	clean := filepath.Clean(p)
	if absolute, err := filepath.Abs(clean); err == nil {
		clean = absolute
	}
	return filepath.Base(clean)
}

func sanitizeProjectSlug(value string) string {
	value = strings.ToLower(value)
	var out strings.Builder
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			out.WriteRune(r)
		case r == '-', r == '_', r == ' ', r == '.':
			out.WriteByte('-')
		}
	}
	slug := strings.Trim(out.String(), "-")
	if slug == "" {
		slug = "project"
	}
	if len(slug) > 63 {
		slug = strings.TrimRight(slug[:63], "-")
	}
	if slug == "" {
		return "project"
	}
	return slug
}

func projectSlugValidationError(slug string) error {
	return fmt.Errorf("%q must contain 1-63 lowercase letters, digits, or internal hyphens", slug)
}

// splitCSV returns the trimmed lowercase entries of s. Empty input → nil.
func splitCSV(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := parts[:0]
	for _, p := range parts {
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// intersect reports whether a and b share an element. Used by
// cmdScan / cmdDeployTarball to short-circuit --only ∩ --exclude
// overlaps before a server round-trip — server is still the
// authoritative gate (409 exclude_only_overlap), this is a UX
// guard. Returns (true, sorted-slice) on hit, (false, nil) on miss.
// Caller passes already-normalised (lowercased/trimmed) slices.
func intersect(a, b []string) (bool, []string) {
	if len(a) == 0 || len(b) == 0 {
		return false, nil
	}
	idx := make(map[string]struct{}, len(b))
	for _, s := range b {
		idx[s] = struct{}{}
	}
	var clash []string
	for _, s := range a {
		if _, ok := idx[s]; ok {
			clash = append(clash, s)
		}
	}
	if len(clash) == 0 {
		return false, nil
	}
	sort.Strings(clash)
	return true, clash
}

// printPlanText renders the plan as a human-readable table. Two
// sections: Workloads (sorted by name asc) and Managed (stateful
// services we won't provision). Cron rows appear under Workloads with
// a "(cron: <schedule>)" suffix.
//
// Fprintf at the tab stop is no different from a panic mid-row for the
// operator — both surface as malformed output and the CLI exits non-zero
// on the JSON-parse path below (mirrors commands_builds.go:166).
//
// excludeSet is the operator's CLI-side --exclude list. It only
// flows into printAffectedText (the --show-affected partition
// view), where it marks WillDeploy entries the operator wanted
// to exclude but the server didn't (a server bug surface —
// under normal operation the server's Skipped[] covers the
// same slugs). The single-section Workloads loop does not need
// it: plan.Workloads is the post-filter set, so excluded slugs
// never appear there.
// planCreatedSlugs reports the app slugs the plan creates.
func planCreatedSlugs(plan api.PlanResponse) map[string]bool {
	creates := make(map[string]bool, len(plan.WillDeploy))
	for _, affected := range plan.WillDeploy {
		creates[affected.Slug] = affected.Action == "create"
	}
	return creates
}

// printDefaultMemoryServices names the new services that start with the
// project default RAM because their Compose file declares no memory, which
// is easy to miss: a standalone app gets the plan's RAM, capped at
// api.StandaloneAppDefaultMaxRAMMB (Hunt 14 H14-36).
//
//nolint:errcheck // a failed write is handled like printPlanTextWithExplain's
func printDefaultMemoryServices(w io.Writer, plan api.PlanResponse) {
	creates := planCreatedSlugs(plan)
	var names []string
	for _, wl := range plan.Workloads {
		if strings.HasSuffix(planWorkloadMemorySuffix(wl, creates[wl.AppSlug]), "(default)") {
			names = append(names, wl.Name)
		}
	}
	if len(names) == 0 {
		return
	}
	sort.Strings(names)
	fmt.Fprintf(w, "\nStarts with the default %d MB (no memory in the Compose file):\n", api.ProjectWorkloadDefaultRAMMB)
	for _, name := range names {
		fmt.Fprintf(w, "  - %s\n", name)
	}
	fmt.Fprintln(w, "  Node and Python services often need more. Set deploy.resources.limits.memory (or mem_limit),")
	fmt.Fprintln(w, "  or run gregale app <slug> --ram <MB> after the deploy.")
}

// planWorkloadMemorySuffix names a workload's RAM in the plan: the Compose
// memory when declared, the project default for a service the plan creates
// (Hunt 14 H14-36), and nothing for an existing app, which keeps its RAM.
func planWorkloadMemorySuffix(wl api.PlanWorkload, created bool) string {
	switch {
	case wl.Resources != nil && wl.Resources.MemoryMB > 0:
		return fmt.Sprintf("  memory=%dMB", wl.Resources.MemoryMB)
	case created:
		return fmt.Sprintf("  memory=%dMB (default)", api.ProjectWorkloadDefaultRAMMB)
	}
	return ""
}

func printPlanText(w io.Writer, plan api.PlanResponse, excludeSet []string, showAffected bool) int {
	return printPlanTextWithExplain(w, plan, excludeSet, showAffected, false)
}

// printManagedServices lists the datastores the repository declares: the
// managed databases apply provides (ADR-20261025111824), then those it does
// not, with the variable services expect.
//
//nolint:errcheck // a failed write is handled like printPlanTextWithExplain's
func printManagedServices(w io.Writer, managed []api.PlanManaged) {
	var provided, caches, buckets, listed []api.PlanManaged
	for _, m := range managed {
		switch {
		case m.Provision != nil && m.Kind == "bucket":
			buckets = append(buckets, m)
		case m.Provision != nil && m.Kind == "redis":
			// A Compose redis service becomes a managed Redis cache
			// (ADR-20261116192126); it was listed under "Managed PostgreSQL"
			// (prod hunt r52).
			caches = append(caches, m)
		case m.Provision != nil:
			provided = append(provided, m)
		default:
			listed = append(listed, m)
		}
	}
	if len(buckets) > 0 {
		// gregale.yaml buckets (ADR-20261106105015 §1): Database is the
		// bucket and each binding's EnvKey the S3 settings prefix.
		fmt.Fprintln(w, "\nObject storage (from gregale.yaml):")
		for _, m := range buckets {
			verb := "creates"
			if m.Provision.Existing {
				verb = "binds"
			}
			for _, b := range m.Provision.Bindings {
				fmt.Fprintf(w, "  - %-20s %s bucket for %s as %s_*\n", m.Name, verb, b.Workload, b.EnvKey)
			}
		}
	}
	if len(provided) > 0 {
		fmt.Fprintln(w, "\nManaged PostgreSQL (provided by this deploy):")
		for _, m := range provided {
			verb := "creates"
			if m.Provision.Existing {
				verb = "reuses"
			}
			bindings := make([]string, 0, len(m.Provision.Bindings))
			for _, b := range m.Provision.Bindings {
				bindings = append(bindings, b.Workload+"."+b.EnvKey)
			}
			version := ""
			if m.Provision.PostgresMajor != 0 {
				version = fmt.Sprintf(" (PostgreSQL %d)", m.Provision.PostgresMajor)
			}
			fmt.Fprintf(w, "  - %-20s %s %s%s, bound to %s\n", m.Name, verb, m.Provision.Database, version, strings.Join(bindings, ", "))
		}
	}
	if len(caches) > 0 {
		fmt.Fprintln(w, "\nRedis-compatible caches (provided by this deploy):")
		for _, m := range caches {
			verb := "creates cache"
			if m.Provision.Existing {
				verb = "reuses cache"
			}
			bindings := make([]string, 0, len(m.Provision.Bindings))
			for _, b := range m.Provision.Bindings {
				bindings = append(bindings, b.Workload+"."+b.EnvKey)
			}
			fmt.Fprintf(w, "  - %-20s %s %s, bound to %s\n", m.Name, verb, m.Provision.Database, strings.Join(bindings, ", "))
		}
	}
	if len(listed) > 0 {
		fmt.Fprintln(w, "\nManaged (not provisioned):")
		for _, m := range listed {
			reason := ""
			if text := managedNotProvidedText[m.NotProvisionedReason]; text != "" {
				reason = "   (" + text + ")"
			}
			fmt.Fprintf(w, "  - %s [%s]   hint=%s   image=%s%s\n", m.Name, m.Kind, m.EnvHint, m.Image, reason)
			if len(m.Unbound) > 0 {
				if m.Kind != "postgres" {
					fmt.Fprintf(w, "      not run on Gregale and no managed equivalent; set to an external %s: %s\n", m.Kind, strings.Join(m.Unbound, ", "))
				} else {
					fmt.Fprintf(w, "      no value for: %s\n", strings.Join(m.Unbound, ", "))
				}
			}
		}
	}
}

// managedNotProvidedText renders the plan's not_provisioned_reason codes.
var managedNotProvidedText = map[string]string{
	"unavailable":    "managed PostgreSQL is not available to this account",
	"plan":           "the plan does not include a managed database",
	"quota":          "the plan's database limit is reached",
	"unsupported":    "not supported as a managed database, or its PostgreSQL version is not offered",
	"configured":     "every service already has its database configured",
	"not_referenced": "no service uses it",
	"permission":     "your organization role or key cannot create and bind databases (needs postgres:manage)",
}

// printPublicURLs names every workload the plan puts on the public edge, so
// a reviewer sees which services the internet can reach before applying.
//
//nolint:errcheck // a failed write is handled like printPlanTextWithExplain's
func printPublicURLs(w io.Writer, workloads []api.PlanWorkload) {
	ws := make([]api.PlanWorkload, 0, len(workloads))
	for _, wl := range workloads {
		if wl.PublicURL != "" && wl.Visibility != api.AppVisibilityInternal {
			ws = append(ws, wl)
		}
	}
	if len(ws) == 0 {
		return
	}
	sort.Slice(ws, func(i, j int) bool { return ws[i].Name < ws[j].Name })
	fmt.Fprintln(w, "\nPublic on the internet:")
	for _, wl := range ws {
		fmt.Fprintf(w, "  - %-20s %s%s\n", wl.Name, wl.PublicURL, publicAuthNote(wl.PublicAuthMode))
	}
}

// publicAuthNote says when a public URL refuses anonymous requests, so the
// list does not promise access the app's auth will refuse (Hunt 32 H32-30).
func publicAuthNote(mode string) string {
	switch mode {
	case "":
		return ""
	case api.AppPublicAuthModeBearer:
		return " (needs an API key)"
	case api.AppPublicAuthModeBasic:
		return " (needs HTTP basic auth)"
	default:
		return " (" + mode + " access only)"
	}
}

// printUnsetEnvKeys lists, per workload, the runtime keys that will have no
// value, so an app does not start without configuration it names.
//
//nolint:errcheck // a failed write is handled like printPlanTextWithExplain's
func printUnsetEnvKeys(w io.Writer, workloads []api.PlanWorkload) {
	ws := append([]api.PlanWorkload(nil), workloads...)
	sort.Slice(ws, func(i, j int) bool { return ws[i].Name < ws[j].Name })
	imported, unset, notOptedIn, notAnnotated := false, false, false, false
	for _, wl := range ws {
		imported = imported || len(wl.ImportedEnvKeys) > 0
		unset = unset || len(wl.UnsetEnvKeys) > 0
	}
	if imported {
		fmt.Fprintf(w, "\nImported from %s (values already set on an app are kept):\n", envImportSource(ws))
		for _, wl := range ws {
			if len(wl.ImportedEnvKeys) > 0 {
				fmt.Fprintf(w, "  - %-20s %s\n", wl.Name, strings.Join(wl.ImportedEnvKeys, ", "))
			}
		}
	}
	if !unset {
		return
	}
	fmt.Fprintln(w, "\nNeeds a value (set before the first request):")
	for _, wl := range ws {
		if len(wl.UnsetEnvKeys) == 0 {
			continue
		}
		keys := make([]string, 0, len(wl.UnsetEnvKeys))
		for _, key := range wl.UnsetEnvKeys {
			reason := wl.UnsetEnvKeyReasons[key]
			notOptedIn = notOptedIn || reason == "not_opted_in"
			notAnnotated = notAnnotated || reason == "not_annotated"
			if text := envImportReasonText[reason]; text != "" {
				key += " (" + text + ")"
			}
			keys = append(keys, key)
		}
		fmt.Fprintf(w, "  - %-20s %s\n", wl.Name, strings.Join(keys, ", "))
	}
	fmt.Fprintln(w, "  Set them with `gregale env set --app <app> KEY=VALUE`,")
	fmt.Fprintln(w, "  or pass them in a --secrets-file to gregale deploy.")
	if notOptedIn {
		fmt.Fprintln(w, "  To import plain Compose values, add `x-gregale-env-import: true` at the top of the Compose file.")
	}
	if notAnnotated {
		fmt.Fprintln(w, "  To import a Kubernetes Deployment's or CronJob's plain values, annotate it with `gregale.dev/env-import: \"true\"`.")
	}
}

// envImportSource names where the imported values come from: Compose, or
// Kubernetes manifests for workloads the k8s detector found. A plan from a
// server without detected_by reads as Compose, the only source it imported.
func envImportSource(workloads []api.PlanWorkload) string {
	compose, k8s := false, false
	for _, wl := range workloads {
		if len(wl.ImportedEnvKeys) == 0 {
			continue
		}
		if wl.DetectedBy != nil && wl.DetectedBy.Detector == "k8s" {
			k8s = true
		} else {
			compose = true
		}
	}
	switch {
	case k8s && compose:
		return "Compose and Kubernetes manifests"
	case k8s:
		return "Kubernetes manifests"
	}
	return "Compose"
}

// envImportReasonText renders the plan's unset_env_key_reasons codes.
var envImportReasonText = map[string]string{
	"not_opted_in":    "plain value in Compose",
	"not_annotated":   "plain value in a Kubernetes manifest",
	"secret_ref":      "from a Kubernetes Secret; never imported",
	"secret":          "looks like a secret",
	"service_address": "Docker address of a datastore or non-HTTP service",
	"local_address":   "local address",
	"interpolated":    "uses $ interpolation",
	"host_value":      "read from the host",
	"empty":           "empty in Compose",
	"invalid":         "not importable",
}

// withProvidedEnvKeys drops keys a --secrets-file supplies from each
// workload's unset and imported lists: the file's values go to the selected
// workloads that name them (owners), before any Compose value is imported.
func withProvidedEnvKeys(plan api.PlanResponse, pairs []secretsPair, owners projectSecretOwners) api.PlanResponse {
	if len(pairs) == 0 {
		return plan
	}
	workloads := append([]api.PlanWorkload(nil), plan.Workloads...)
	for i := range workloads {
		name := workloads[i].Name
		notProvided := func(keys []string) []string {
			var out []string
			for _, key := range keys {
				provided := false
				for _, pair := range pairs {
					if pair.Key == key && owners.targets(name, key) {
						provided = true
						break
					}
				}
				if !provided {
					out = append(out, key)
				}
			}
			return out
		}
		workloads[i].UnsetEnvKeys = notProvided(workloads[i].UnsetEnvKeys)
		workloads[i].ImportedEnvKeys = notProvided(workloads[i].ImportedEnvKeys)
	}
	plan.Workloads = workloads
	return plan
}

// printPlanTextWithExplain renders the plan and, when explain is true,
// appends a deterministic detector trace below each workload. Keeping the
// legacy printPlanText wrapper preserves the terse output used by deploy's
// confirmation prompt and existing callers.
// write is indistinguishable from a malformed terminal and is intentionally
// handled like the legacy renderer.
func printPlanTextWithExplain(w io.Writer, plan api.PlanResponse, excludeSet []string, showAffected, explain bool) int {
	return printPreparedPlanText(w, withFeatureHints(plan), excludeSet, showAffected, explain)
}

//nolint:errcheck // terminal output is best effort.
func printPreparedPlanText(w io.Writer, plan api.PlanResponse, excludeSet []string, showAffected, explain bool) int {
	fmt.Fprintf(w, "Project: %s\n", plan.ProjectSlug)
	if plan.Environment != "" {
		fmt.Fprintf(w, "Environment: %s\n", plan.Environment)
	}
	fmt.Fprintf(w, "Scan source: %s   tier: %s\n", plan.ScanSource, plan.Tier)
	fmt.Fprintf(w, "Quota: %d/%d apps   %d/%d crons\n",
		plan.ObservedApps, plan.LimitApps, plan.ObservedCrons, plan.LimitCrons)
	// ADR-124 ship-blocker #4 (PR-followup). When --exclude
	// produced a destructive subset (plan.Removed non-empty) AND
	// the operator didn't ask for the full partition view
	// (showAffected=false), surface a one-line warning so the
	// soft-delete isn't invisible. The full Removed list is
	// opt-in via --show-affected — the warning is the nudge, not
	// the data (per ADR-124 §3: warning + show-affected opt-in,
	// not auto-promote).
	if len(excludeSet) > 0 && len(plan.Removed) > 0 && !showAffected {
		PrintWarn(w, "Applying will soft-delete %d app(s); rerun with --show-affected to see the Removed partition",
			len(plan.Removed))
	}
	if plan.CronsNotAllowed {
		fmt.Fprintln(w, "(Crons unavailable on this plan — upgrade to Hobby or above.)")
	}
	// ADR-124 follow-up #1: when the gate was blocked pre-exclude
	// AND --exclude rescued it (server invariant: gateRescuedByExclude
	// => canApply=true), surface the rescue BEFORE the can_apply:true
	// line so the operator sees "your --exclude saved you". The wire
	// invariant means CanApply is true whenever GateRescuedByExclude is true.
	// The CanApplyReasons slice carries the pre-exclude blocker list
	// (what would have failed without --exclude); we render it as a
	// bulleted set so a single-problem case and a multi-problem case
	// look the same.
	if plan.CanApply && plan.GateRescuedByExclude {
		PrintWarn(w, "Gate rescued by --exclude (pre-exclude gate was blocked):")
		if len(plan.CanApplyReasons) == 0 {
			fmt.Fprintln(w, "    (no pre-exclude reasons reported)")
		} else {
			for _, r := range plan.CanApplyReasons {
				fmt.Fprintf(w, "    pre-exclude reason: %s\n", r)
			}
		}
	}
	if !plan.CanApply {
		fmt.Fprintln(w, "can_apply: false")
		for _, reason := range plan.CanApplyReasons {
			fmt.Fprintf(w, "  reason: %s\n", reason)
		}
	} else {
		fmt.Fprintln(w, "can_apply: true")
	}
	printAsyncRoutePlanText(w, plan.AsyncRoutes)
	excludeIdx := make(map[string]bool, len(excludeSet))
	for _, s := range excludeSet {
		excludeIdx[s] = true
	}
	if showAffected {
		printAffectedText(w, plan, excludeIdx)
		printPublicURLs(w, plan.Workloads)
		printUnsetEnvKeys(w, plan.Workloads)
		printDefaultMemoryServices(w, plan)
		printAdoptedApps(w, plan)
		printFeatureHints(w, plan.FeatureHints)
		if explain {
			printPlanDetectionTrace(w, plan.Workloads)
			printPlanDetectionWarnings(w, plan.DetectionWarnings)
		}
		return 0
	}
	if len(plan.Workloads) > 0 {
		fmt.Fprintln(w, "\nWorkloads:")
		// sort defensively even though reposcan already sorts — a
		// future server-side refactor must not change CLI output.
		ws := append([]api.PlanWorkload(nil), plan.Workloads...)
		sort.Slice(ws, func(i, j int) bool { return ws[i].Name < ws[j].Name })
		creates := planCreatedSlugs(plan)
		for _, wl := range ws {
			memorySuffix := planWorkloadMemorySuffix(wl, creates[wl.AppSlug])
			schedSuffix := ""
			if wl.Schedule != "" {
				schedSuffix = " (cron: " + wl.Schedule + ")"
			}
			classSuffix := ""
			if wl.Class != "" {
				classSuffix = "  class=" + wl.Class
			}
			servicePolicySuffix := ""
			if policy := wl.ServiceBindingPolicy.Effective(); policy != api.ServiceBindingPolicyAccount {
				servicePolicySuffix = "  service_policy=" + string(policy)
			}
			serviceTransportSuffix := ""
			if wl.ServiceBindingTransport == api.ServiceBindingTransportHTTPS {
				serviceTransportSuffix = "  service_transport=https"
			}
			previewPolicySuffix := ""
			if wl.PreviewServiceCallsPolicy.Effective() == api.PreviewServiceCallsDeny {
				previewPolicySuffix = "  preview_calls=deny"
			}
			tenantPolicySuffix := ""
			if wl.PlatformTenantRequired != nil {
				tenantPolicySuffix = fmt.Sprintf("  platform_tenant_required=%t", *wl.PlatformTenantRequired)
			}
			imageSuffix := ""
			if wl.ImageSource == api.PlanImageSourceLocalUpload {
				imageSuffix = "  image=from this machine (--local-images)"
			} else if wl.Image != "" {
				imageSuffix = "  image=" + wl.Image
			} else if wl.GoCommand != "" {
				imageSuffix = "  builds=cmd/" + wl.GoCommand
			}
			visibilitySuffix := ""
			if wl.Visibility == api.AppVisibilityInternal {
				visibilitySuffix = "  visibility=internal"
			}
			// plan.Workloads is the post-filter set: the scan
			// service drops --only/--exclude slugs before populating
			// it (scan_service.go:564-577). So no excluded row ever
			// appears in this loop, and no "(excluded)" tag is
			// needed here. The show-affected branch (printAffectedText)
			// renders the partition including Skipped.
			fmt.Fprintf(w, "  - %-20s root=%-20s%s%s%s%s%s%s%s%s%s%s\n", wl.Name, wl.RootDir, schedSuffix, classSuffix, memorySuffix, servicePolicySuffix, serviceTransportSuffix, previewPolicySuffix, tenantPolicySuffix, visibilitySuffix, planWorkloadProtocolSuffix(wl), imageSuffix)
			if wl.ReleaseCommand != "" {
				// Runs once before each release of this service goes live.
				source := ""
				if wl.ReleaseCommandSource != "" {
					source = "   (" + wl.ReleaseCommandSource + ")"
				}
				// A multi-line shell command (command: |) stays on one line.
				lines := strings.FieldsFunc(wl.ReleaseCommand, func(r rune) bool { return r == '\n' || r == '\r' })
				fmt.Fprintf(w, "      release: %s%s\n", strings.Join(lines, "; "), source)
			}
			if grants := planUsesSummary(wl.Uses); grants != "" {
				// Cross-app grants the service's workload token carries.
				fmt.Fprintf(w, "      uses: %s\n", grants)
			}
			if explain {
				printWorkloadDetectionTrace(w, wl)
			}
		}
	}
	printManagedServices(w, plan.Managed)
	printPublicURLs(w, plan.Workloads)
	printUnsetEnvKeys(w, plan.Workloads)
	printDefaultMemoryServices(w, plan)
	printAdoptedApps(w, plan)
	if len(plan.Warnings) > 0 {
		fmt.Fprintln(w, "\nWarnings:")
		for _, wn := range plan.Warnings {
			fmt.Fprintln(w, "  - "+wn)
		}
	}
	printFeatureHints(w, plan.FeatureHints)
	if explain && len(plan.Workloads) == 0 {
		printPlanDetectionTrace(w, nil)
	}
	if explain {
		printPlanDetectionWarnings(w, plan.DetectionWarnings)
	}
	return 0
}

// printAsyncRoutePlanText shows the manifest-owned route reconciliation
// alongside the workload plan, including when the caller requests the
// affected-app partition instead of the workload table.
//
//nolint:errcheck // best-effort terminal rendering mirrors printPlanText.
func printAsyncRoutePlanText(w io.Writer, routes []api.PlanAsyncRoute) {
	if len(routes) == 0 {
		return
	}
	rows := append([]api.PlanAsyncRoute(nil), routes...)
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].App != rows[j].App {
			return rows[i].App < rows[j].App
		}
		if rows[i].Name != rows[j].Name {
			return rows[i].Name < rows[j].Name
		}
		return rows[i].Action < rows[j].Action
	})
	fmt.Fprintln(w, "\nAsync routes:")
	for _, route := range rows {
		methods := strings.Join(route.MatchMethods, ",")
		if methods == "" {
			methods = "ANY"
		}
		fmt.Fprintf(w, "  - %s/%s [%s] %s %s%s priority=%d enabled=%t\n",
			route.App, route.Name, route.Action, methods, route.MatchHost, route.MatchPath,
			route.Priority, route.Enabled)
		if route.OnSuccess != "" || route.OnFailure != "" {
			fmt.Fprintf(w, "      success=%s failure=%s\n", route.OnSuccess, route.OnFailure)
		}
		if route.RetryPolicy != nil || route.MaxAgeSeconds > 0 {
			fmt.Fprint(w, "      execution:")
			if route.RetryPolicy != nil {
				fmt.Fprintf(w, " retries=%d base=%gs max=%gs jitter=%g",
					route.RetryPolicy.MaxAttempts, route.RetryPolicy.BaseSeconds,
					route.RetryPolicy.MaxSeconds, route.RetryPolicy.JitterSeconds)
			}
			if route.MaxAgeSeconds > 0 {
				fmt.Fprintf(w, " max_age=%ds", route.MaxAgeSeconds)
			}
			fmt.Fprintln(w)
		}
		if route.Reason != "" {
			fmt.Fprintf(w, "      reason: %s\n", route.Reason)
		}
	}
}

// printPlanDetectionTrace renders traces for plans that have no workload
// table (for example --show-affected or a blocked plan). Workloads are copied
// and sorted so a caller-constructed response cannot make --explain flaky.
//
//nolint:errcheck // best-effort terminal rendering mirrors printPlanText.
func printPlanDetectionTrace(w io.Writer, workloads []api.PlanWorkload) {
	if len(workloads) == 0 {
		fmt.Fprintln(w, "\nDetection trace: (no workloads)")
		return
	}
	fmt.Fprintln(w, "\nDetection trace:")
	ws := append([]api.PlanWorkload(nil), workloads...)
	sort.Slice(ws, func(i, j int) bool { return ws[i].Name < ws[j].Name })
	for _, wl := range ws {
		fmt.Fprintf(w, "  - %s\n", wl.Name)
		printWorkloadDetectionTrace(w, wl)
	}
}

// printWorkloadDetectionTrace emits the stable, human-readable form of the
// structured PlanWorkload.detected_by trace. Marker is the concrete detector
// source (for example "compose.yaml"); Source remains the full provenance
// string for context. A nil trace is called out explicitly so operators can
// distinguish an older server from an unexplained workload.
//
//nolint:errcheck // best-effort terminal rendering mirrors printPlanText.
func printWorkloadDetectionTrace(w io.Writer, wl api.PlanWorkload) {
	marker := ""
	if wl.DetectedBy != nil {
		marker = wl.DetectedBy.Marker
	}
	// Keep old servers readable while preferring the new structured marker.
	if marker == "" {
		marker = wl.Source
	}
	if marker == "" {
		marker = "(unavailable)"
	}
	if wl.DetectedBy == nil {
		fmt.Fprintf(w, "      detected_by: unavailable  marker=%s  priority=(unavailable)\n", marker)
		return
	}
	fmt.Fprintf(w, "      detected_by: %s  marker=%s  priority=%d\n",
		wl.DetectedBy.Detector, marker, wl.DetectedBy.Priority)
	if len(wl.DetectedBy.MergedFrom) > 0 {
		merged := append([]string(nil), wl.DetectedBy.MergedFrom...)
		sort.Strings(merged)
		// The API contract already deduplicates this list. Collapse
		// duplicates defensively so a hand-built/older response still
		// produces a concise, deterministic explanation.
		unique := merged[:0]
		for _, detector := range merged {
			if len(unique) == 0 || unique[len(unique)-1] != detector {
				unique = append(unique, detector)
			}
		}
		fmt.Fprintf(w, "      merged_from: %s\n", strings.Join(unique, ", "))
	}
}

// printPlanDetectionWarnings renders skipped and merged detector decisions
// returned by the server. These are only shown for --explain; the normal
// warning list remains unchanged for scripts and terse operator output.
//
//nolint:errcheck // best-effort terminal rendering mirrors printPlanText.
func printPlanDetectionWarnings(w io.Writer, warnings []api.PlanDetectionWarning) {
	if len(warnings) == 0 {
		return
	}
	items := append([]api.PlanDetectionWarning(nil), warnings...)
	sort.SliceStable(items, func(i, j int) bool {
		leftWorkload := strings.ToLower(items[i].Workload)
		rightWorkload := strings.ToLower(items[j].Workload)
		if leftWorkload < rightWorkload {
			return true
		}
		if leftWorkload > rightWorkload {
			return false
		}
		if items[i].Outcome != items[j].Outcome {
			return items[i].Outcome < items[j].Outcome
		}
		if items[i].Detector != items[j].Detector {
			return items[i].Detector < items[j].Detector
		}
		if items[i].Marker != items[j].Marker {
			return items[i].Marker < items[j].Marker
		}
		return items[i].Reason < items[j].Reason
	})
	fmt.Fprintln(w, "\nDetection decisions:")
	for _, item := range items {
		workload := item.Workload
		if workload == "" {
			workload = "(scan)"
		}
		fmt.Fprintf(w, "  - %s: %s %s  marker=%s  priority=%d",
			workload, item.Outcome, item.Detector, item.Marker, item.Priority)
		if item.Reason != "" {
			fmt.Fprintf(w, "  — %s", item.Reason)
		}
		fmt.Fprintln(w)
	}
}

// printAdoptedApps names the standalone apps `deploy --project --adopt`
// moves into the project (ADR-20261219113705 slice 3). A move cannot be
// undone yet, so the plan says so before the confirmation.
//
//nolint:errcheck // a failed write is handled like printPlanTextWithExplain's
func printAdoptedApps(w io.Writer, plan api.PlanResponse) {
	var slugs []string
	for _, affected := range plan.WillDeploy {
		if affected.Action == api.PlanAffectedActionAdopt {
			slugs = append(slugs, affected.Slug)
		}
	}
	if len(slugs) == 0 {
		return
	}
	sort.Strings(slugs)
	fmt.Fprintln(w, "\nMoves into the project (keeps its URL, domains, secrets and history):")
	for _, slug := range slugs {
		fmt.Fprintf(w, "  - %s\n", slug)
	}
	fmt.Fprintln(w, "  A moved app cannot leave the project yet.")
}

// maxUnaffectedPlanRows is how many untouched apps a text plan lists by name.
const maxUnaffectedPlanRows = 10

// printAffectedText renders the ADR-124 blast-radius view: WillDeploy
// + Skipped (operator-excluded) + Unaffected + Removed. Mirrors the
// dashboard's two-table render so a CLI operator sees the same
// partition the dashboard would.
//
// excludedSlugs is a normalised (lowercased) lookup the renderer
// uses to mark WillDeploy entries that would have been there but
// the operator excluded — the row gets a " [excluded locally]" tag
// so the reader can spot operator overrides without re-running the
// scan.
//
// Fprintln at the tab stop is no different from a panic mid-row for the
// operator — both surface as malformed output and the CLI exits non-zero
// on the JSON-parse path below (mirrors printPlanText above).
//
//nolint:errcheck // tabular printer writes to a typed io.Writer; a failed
func printAffectedText(w io.Writer, plan api.PlanResponse, excludedSlugs map[string]bool) {
	wds := append([]api.PlanAffectedApp(nil), plan.WillDeploy...)
	sort.Slice(wds, func(i, j int) bool { return wds[i].Slug < wds[j].Slug })
	una := append([]api.PlanAffectedApp(nil), plan.Unaffected...)
	sort.Slice(una, func(i, j int) bool { return una[i].Slug < una[j].Slug })
	skp := append([]api.PlanAffectedApp(nil), plan.Skipped...)
	sort.Slice(skp, func(i, j int) bool { return skp[i].Slug < skp[j].Slug })

	fmt.Fprintln(w, "\nWill deploy:")
	if len(wds) == 0 {
		fmt.Fprintln(w, "  (none)")
	} else {
		fmt.Fprintln(w, "  ACTION    SLUG                  APP ID                        ROOT_DIR")
		for _, r := range wds {
			mark := ""
			if excludedSlugs[strings.ToLower(r.Slug)] {
				mark = "  [excluded locally — will be skipped]"
			}
			fmt.Fprintf(w, "  %-9s %-20s %-30s %s%s\n", r.Action, r.Slug, r.ID, r.ExistingRootDir, mark)
		}
	}
	if len(skp) > 0 {
		fmt.Fprintln(w, "\nSkipped (excluded by operator):")
		fmt.Fprintln(w, "  ACTION    SLUG                  APP ID")
		for _, r := range skp {
			fmt.Fprintf(w, "  %-9s %-20s %s\n", r.Action, r.Slug, r.ID)
		}
	}
	fmt.Fprintln(w, "\nUnaffected (apps in your account not touched by this commit):")
	switch {
	case len(una) == 0:
		fmt.Fprintln(w, "  (none)")
	case len(una) > maxUnaffectedPlanRows:
		// A 3-service project in an account of 69 apps printed 66 noop rows
		// above the plan's own advice (prod hunt r26). The JSON plan keeps
		// every row.
		fmt.Fprintf(w, "  %d apps; none change. The JSON plan lists them: gregale --json deploy --dry-run\n", len(una))
	default:
		fmt.Fprintln(w, "  ACTION    SLUG                  APP ID")
		for _, r := range una {
			fmt.Fprintf(w, "  %-9s %-20s %s\n", r.Action, r.Slug, r.ID)
		}
	}
	if len(plan.Removed) > 0 {
		fmt.Fprintln(w, "\nRemoved (apps this deploy deletes):")
		rmv := append([]string(nil), plan.Removed...)
		sort.Strings(rmv)
		for _, s := range rmv {
			fmt.Fprintf(w, "  - %s\n", s)
		}
	}
}

// confirmPlan prints the plan and waits for a y/N confirmation. Reads
// from r (typically osStdin) so tests can stub it. Returns true on
// 'y' / 'yes' (case-insensitive); false on EOF, 'n', or any other
// input — git does the same.
//
// showAffected is threaded through to printPlanText so the operator
// who typed --show-affected at the apply prompt sees the same
// partition view as on the scan. The default (false) keeps the
// confirm-prompt terse; the destructive --exclude warning lives
// inside printPlanText and fires regardless of showAffected.
func confirmPlan(w io.Writer, r io.Reader, plan api.PlanResponse, excludeSet []string, showAffected bool) bool {
	// A destructive plan must always show its removal partition before the
	// operator is asked to approve it. Keep --show-affected opt-in for
	// ordinary previews, but promote it automatically at the mutation gate.
	if len(plan.Removed) > 0 {
		showAffected = true
	}
	printPlanText(w, plan, excludeSet, showAffected)
	//nolint:errcheck // same rationale as printPlanText; a failed Fprintln
	// at the prompt is no different from the read below failing.
	prompt := "\nApply this plan? [y/N] "
	if n := len(excludeSet); n > 0 {
		prompt = fmt.Sprintf("\nApply %d workload(s) (excluded: %s)? [y/N] ",
			len(plan.Workloads), strings.Join(excludeSet, ", "))
	} else if n := len(plan.Workloads); n > 0 {
		prompt = fmt.Sprintf("\nApply %d workload(s)? [y/N] ", n)
	}
	//nolint:errcheck // prompt write mirrors the Fprintln above; if the
	// prompt fails to flush the subsequent scanner.Scan() will also fail
	// (broken pipe surfaces as EOF) and the function returns false.
	fmt.Fprint(w, prompt)
	scanner := bufio.NewScanner(r)
	if !scanner.Scan() {
		return false
	}
	ans := strings.ToLower(strings.TrimSpace(scanner.Text()))
	return ans == "y" || ans == "yes"
}

// planProblem translates a non-applyable plan into the matching
// RFC 7807 problem shape the apid handler emits. Used by the --json
// path so a CLI consumer sees the same wire shape as a direct
// httptest call would produce.
//
// ADR-124 follow-up #1: a 4th branch handles the pre-exclude gate
// block. The wire invariant (scan_service.go:864) is
// `gateRescuedByExclude := !preCanApply && canApply`, so the
// over-quota exit (`!plan.CanApply`) means either:
//   - the gate was blocked pre-exclude AND post-exclude --exclude
//     did NOT rescue it; OR
//   - a wire bug (planProblem is defensive — uses !CanApplyPreExclude
//     rather than CanApplyPreExclude truth value as the discriminator).
//
// The first two branches (CronsNotAllowed + OverApps) keep their
// specific codes so dashboards can still surface the upsell-vs-quota
// copy they already render. The new branch carries the full
// can_apply_reasons list so the operator sees every blocker, not
// just the first — a deliberate "single problem + tail" ugly
// message is worse than the joined string in the rare multi-block
// case.
// planBlockedError names why a project plan cannot apply. A fixed
// "over-quota or unsupported configuration" line hid the real reasons,
// such as a workload slug owned by another project (H10-2).
func planBlockedError(plan api.PlanResponse) error {
	if len(plan.CanApplyReasons) == 0 {
		return errors.New("over-quota or unsupported configuration")
	}
	return errors.New(strings.Join(plan.CanApplyReasons, "; "))
}

func planProblem(plan api.PlanResponse) api.Problem {
	if plan.CronsNotAllowed {
		return api.Problem{
			Status: 402,
			Code:   api.CodePlanCronsNotAllowed,
			Title:  "Crons unavailable on this plan",
			Detail: "the Free plan does not include cron; upgrade to Hobby or above to schedule synthetic requests.",
		}
	}
	if plan.ObservedApps > plan.LimitApps {
		return api.Problem{
			Status: 403,
			Code:   api.CodePlanLimitApps,
			Title:  "App limit reached",
			Detail: fmt.Sprintf("plan caps apps at %d; you have %d.", plan.LimitApps, plan.ObservedApps),
		}
	}
	// Only an account over its cron cap keeps plan_cron_quota
	// (TestPlanProblem_Mapping/cron-limit). Every other block — a
	// pre-exclude gate, or an admission reason found after --only /
	// --exclude such as a dependency or slug-ownership problem — carries
	// its own reasons. Reporting those as "plan caps crons at 500; you
	// have 10" hid the real cause (ChronoLake finding 11).
	if plan.ObservedCrons <= plan.LimitCrons {
		return api.Problem{
			Status: 403,
			Code:   api.CodePlanGateBlocked,
			Title:  "Plan gate blocked",
			Detail: "project plan cannot be applied: " + planBlockedError(plan).Error(),
		}
	}
	return api.Problem{
		Status: 403,
		Code:   api.CodePlanCronQuota,
		Title:  "Cron limit reached",
		Detail: fmt.Sprintf("plan caps crons at %d; you have %d.", plan.LimitCrons, plan.ObservedCrons),
	}
}

// planWorkloadProtocolSuffix shows the Compose x-gregale-app-protocol,
// -streaming and -wake-ahead settings the deploy applies, so a dry run
// confirms the extensions took effect (microservices-demo feedback,
// 2026-11-16).
func planWorkloadProtocolSuffix(wl api.PlanWorkload) string {
	var out string
	if wl.AppProtocol != "" {
		out += "  protocol=" + wl.AppProtocol
	}
	if wl.Streaming != nil {
		out += fmt.Sprintf("  streaming=%t", *wl.Streaming)
	}
	if wl.WakeAhead != nil {
		out += fmt.Sprintf("  wake_ahead=%t", *wl.WakeAhead)
	}
	return out
}

// planUsesSummary renders a service's uses: grants on one plan line, or ""
// when it declares none.
func planUsesSummary(u *capgrant.Uses) string {
	if u == nil || u.IsZero() {
		return ""
	}
	n := u.Normalized()
	var parts []string
	for _, g := range n.Queues {
		parts = append(parts, "queue "+g.App+"/"+g.Queue)
	}
	for _, g := range n.Realtime {
		parts = append(parts, "realtime "+g.App+" "+g.Channels)
	}
	for _, app := range n.DelayedTasks {
		parts = append(parts, "delayed_tasks "+app)
	}
	for _, g := range n.Buckets {
		part := "bucket " + g.Bucket + " of " + g.App
		if g.Prefix != "" {
			part += " " + g.Prefix
		}
		parts = append(parts, part+" ("+g.Access+")")
	}
	return strings.Join(parts, "; ")
}
