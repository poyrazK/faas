// Customer `gregale doctor` — source-side preflight for the
// error-explanations cluster failure modes. Scans the local cwd for
// bind-address, env-var, arch, and dependency-install signals that
// the platform's runtime detectors (commit 7-13) would otherwise
// only catch post-deploy.
//
// Sister to the operator `gregale doctor` (issue #952 / PR #921).
// This one is for the customer-developer pre-deploy loop: runs
// without auth, scans local source, prints one line per finding,
// exits non-zero if any check is "error", or "warn" under --strict.
//
// Each check returns one of: ok | warn | error | skipped with the same
// shape as the operator doctor (commands_inspect.go:99-103).
// The whycopy.Decorate path is reused so the hint/why/fix prose
// is identical to what the runtime would surface after a failed
// wake — single source of truth, single tripwire.
//
// 8 checks (one per non-already-shipped code). Four checks are local
// source checks; four require deployed-app telemetry and are marked
// skipped rather than reported as false positives:
//
//   1. port-bind         warns on likely fixed source ports; live verification
//                        still requires a deployed listener probe
//   2. loopback-bind     scans for listeners bound to 127.0.0.1/localhost/::1
//   3. arch              detects target/host arch mismatch
//   4. env-required      scans source for env-var references; flags undeclared
//   5. runtime-oom       reads latest metered RAM; flags if approaching cap
//   6. dep-install       dry-runs the build's lockfile resolution
//   7. startup-timeout   inspects the cold-boot readiness probe window
//   8. stateless-only    scans tarball shape for persistence signals
//
// `app_healthz_unauthorized` is a runtime-only check (the
// liveness probe has to fail 3 consecutive times) — preflight
// can't catch it because it depends on the live healthz path.
// Customers are pointed at the docs URL in the cluster's catalog.

package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/statelessshape"
	"github.com/onebox-faas/faas/pkg/whycopy"
)

// readFileHeader returns up to n leading bytes of a customer file, or nil
// when it cannot be read; callers treat nil as "no signature".
func readFileHeader(path string, n int) []byte {
	f, err := openCustomerFile(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, n)
	read, _ := io.ReadFull(f, buf)
	return buf[:read]
}

// doctorCheck is the result of one customer-doctor check. The
// shape mirrors commands_inspect.go's per-leaf Finding so a future
// dashboard panel can lift the same JSON for the cluster's
// dedicated surface (commit 20, separate PR).
type doctorCheck struct {
	Name    string   `json:"name"`             // e.g. "port-bind"
	Status  string   `json:"status"`           // "ok" | "warn" | "error" | "skipped"
	Code    string   `json:"code,omitempty"`   // stable doctor finding code; RFC 7807 code when applicable
	Reason  string   `json:"reason,omitempty"` // why a check was skipped
	Hint    string   `json:"hint,omitempty"`
	Why     string   `json:"why,omitempty"`
	Fix     string   `json:"fix,omitempty"`
	Sources []string `json:"sources,omitempty"` // file:line that triggered
	// Detail replaces "ok" on a passed check's line (boot checks: "GET / → 200").
	Detail string `json:"detail,omitempty"`
	// Output is the tail of a booted container's output (doctor --boot).
	Output string `json:"output,omitempty"`
}

// doctorReport is the top-level JSON shape. Always emits a
// "checks" array even when empty so script consumers can grep on
// `length(checks) == 0` as the "all green" signal.
type doctorReport struct {
	Path    string                    `json:"path,omitempty"`
	Image   *doctorImage              `json:"image,omitempty"`
	Profile *frameworkprofile.Profile `json:"profile,omitempty"`
	Checks  []doctorCheck             `json:"checks"`
}

// HasErrors reports whether any check returned status="error".
// Cluster A wires this into `gregale deploy --doctor-strict` so a
// pre-upload gate can exit 1 on findings the server would have
// 422'd on (e.g. stateless_only_violation). Mirrors the
// standalone cmdDoctor exit semantics — warnings remain warn-only
// even under --doctor-strict.
func (r doctorReport) HasErrors() bool {
	for _, c := range r.Checks {
		if c.Status == "error" {
			return true
		}
	}
	return false
}

// HasWarnings reports whether any check returned status="warn",
// regardless of whether any "error" is also present. The deploy
// path calls HasErrors first and short-circuits on error, so this
// helper is only consulted when no error was found — but the
// implementation does not assume that ordering. Standalone
// cmdDoctor (line 138 below) uses this to render warn findings on
// a clean run; --strict promotes warn → exit 1.
func (r doctorReport) HasWarnings() bool {
	for _, c := range r.Checks {
		if c.Status == "warn" {
			return true
		}
	}
	return false
}

// HasProfileWarnings reports advisory inference warnings separately from the
// check rows. Profile warnings remain nested in the versioned profile JSON so
// existing consumers keep the eight-check contract unchanged.
func (r doctorReport) HasProfileWarnings() bool {
	return r.Profile != nil && len(r.Profile.Warnings) > 0
}

// actionableProfileWarnings are the profile warnings doctor reports as
// findings: the source is broken as written. A malformed package.json
// (package_json_invalid, missing_start_command) passed --strict and read "No
// local findings" while its profile already named the problem (CLI journey
// 2026-11-05, #6640). The other codes stay advisory, in the JSON profile
// only: container_command_deferred is every Dockerfile app,
// loopback_bind_possible matches any "localhost" (the loopback-bind check is
// the precise one), and an undetected framework may still build.
var actionableProfileWarnings = map[string]bool{
	"package_json_invalid":  true,
	"missing_start_command": true,
	// A raw TCP server built from source fails readiness every time.
	"non_http_service": true,
	// hosting.health: / hides the home page behind the edge's health answer.
	"health_path_root": true,
}

// ActionableProfileWarnings lists the profile warnings doctor reports.
func (r doctorReport) ActionableProfileWarnings() []frameworkprofile.Warning {
	if r.Profile == nil {
		return nil
	}
	return filterActionableProfileWarnings(r.Profile.Warnings)
}

func filterActionableProfileWarnings(warnings []frameworkprofile.Warning) []frameworkprofile.Warning {
	var out []frameworkprofile.Warning
	for _, warning := range warnings {
		if actionableProfileWarnings[warning.Code] {
			out = append(out, warning)
		}
	}
	return out
}

// HasStrictWarnings is what `doctor --strict` and `deploy check --strict`
// fail on: warn checks and actionable profile warnings.
func (r doctorReport) HasStrictWarnings() bool {
	return r.HasWarnings() || len(r.ActionableProfileWarnings()) > 0
}

func renderDoctorDeployPreflight(rep doctorReport, jsonMode bool) {
	if jsonMode {
		_ = json.NewEncoder(osStderr).Encode(struct {
			Doctor doctorReport `json:"doctor"`
			Exit   int          `json:"exit"`
		}{Doctor: rep, Exit: 0})
		return
	}
	if rep.HasErrors() || rep.HasStrictWarnings() {
		renderDoctorDeploy(osStderr, rep, false)
	}
	if rep.HasProfileWarnings() {
		var advisory []frameworkprofile.Warning
		for _, warning := range rep.Profile.Warnings {
			if !actionableProfileWarnings[warning.Code] { // the report above shows those
				advisory = append(advisory, warning)
			}
		}
		if len(advisory) > 0 {
			_, _ = fmt.Fprintln(osStderr, "gregale deploy — profile warnings")
		}
		for _, warning := range advisory {
			_, _ = fmt.Fprintf(osStderr, "  ! %s — %s\n", warning.Code, warning.Message)
			if len(warning.Sources) > 0 {
				_, _ = fmt.Fprintf(osStderr, "    sources: %s\n", strings.Join(warning.Sources, ", "))
			}
		}
		_, _ = fmt.Fprintln(osStderr, "  Profile warnings are advisory; --doctor-strict blocks error-class checks only.")
	}
}

// cmdDoctor implements `gregale doctor [path]` — the customer
// preflight. Flags:
//
//	--strict         exit 1 on warn (default: exit 0 on warn, 1 on error)
//	--json           machine output (default: human prose)
//
// Auth is NOT required — the customer-developer is scanning their
// own cwd before they even login. When logged in and an app is known
// (--app or the linked project), its env and secret names count as
// declared for the env-required check.
//
// Exit codes:
//
//	0  all checks ok, OR all warnings under --strict=false
//	1  invalid input, any check error, OR any check warn under --strict=true
func cmdDoctor(args []string) int {
	return cmdDoctorWithImageInspector(args, oci.NewRegistryClient(oci.WithHTTPClient(oci.NewEgressHTTPClient())))
}

func cmdDoctorWithImageInspector(args []string, inspector doctorImageInspector) int {
	fs := newFlagSet("doctor", flag.ContinueOnError)
	setFlagOutput(fs, osStderr)
	strict := fs.Bool("strict", false, "exit 1 on warn (default: exit 0 on warn)")
	jsonOut := fs.Bool("json", false, "machine output (default: human prose)")
	// deploy and scan take --path; doctor answered "unknown flag --path"
	// (Hunt 14 H14-25). A positional directory still works.
	pathFlag := fs.String("path", "", "source directory (default: current directory)")
	appFlag := fs.String("app", "", "app whose env and secret names count as declared (defaults to linked context)")
	// The checks must inspect the file set the upload will contain. auto
	// mirrors deploy's default: committed HEAD when the directory is in a
	// repository with an origin remote, the working tree otherwise.
	sourceFlag := fs.String("source", string(deploySourceAuto), "packaging mode to match: auto, head, or worktree")
	imageFlags := registerDoctorImageFlags(fs)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if err := imageFlags.validate(fs); err != nil {
		PrintUsage(osStderr, err.Error()+"\n"+doctorUsage, "doctor")
		return 1
	}
	if imageFlags.image != "" {
		imageFlags.app = *appFlag
		return runDoctorImageCommand(imageFlags, inspector, *strict, *jsonOut || jsonOutput)
	}
	path := "."
	switch {
	case *pathFlag != "" && fs.NArg() > 0 && fs.Arg(0) != *pathFlag:
		PrintUsage(osStderr, "pass the directory once: --path and the positional DIR name different directories\n"+doctorUsage, "doctor")
		return 1
	case *pathFlag != "":
		path = *pathFlag
	case fs.NArg() > 0:
		path = fs.Arg(0)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return printErr("Bad path", err)
	}
	if _, err := os.ReadDir(abs); err != nil {
		return printErr("Could not read source directory", err)
	}
	mode, err := resolveDeploySourceMode(*sourceFlag, *sourceFlag != "", false, false, false)
	if err != nil {
		PrintUsage(osStderr, err.Error()+"\n"+doctorUsage, "doctor")
		return 1
	}
	scope, err := doctorPackagingScope(abs, mode)
	if err != nil {
		return printErr("Invalid source mode", err)
	}
	var report doctorReport
	if hasDeployableSource(abs) {
		appEnv := loadDoctorAppEnv(context.Background(), *appFlag, abs)
		report = runDoctorChecksForAppScoped(abs, detectShape(abs), &appEnv, scope)
		replaceDoctorCheck(&report, doctorRuntimeOOMForApp(context.Background(), appEnv.App))
	} else {
		report = noSourceDoctorReport(abs)
	}
	if check, found := doctorCheckCapabilities(context.Background(), abs); found {
		report.Checks = append([]doctorCheck{check}, report.Checks...)
	}
	// Honour --strict: a warn under strict promotes to exit 1.
	// Use the doctorReport helpers so the standalone cmdDoctor
	// exit semantics stay in sync with `gregale deploy --doctor-strict`
	// (commands2.go:1097). A future check that adds a new status
	// value (e.g. "skipped") only needs to extend the helpers,
	// not three parallel iteration sites.
	exit := 0
	if report.HasErrors() || (*strict && report.HasStrictWarnings()) {
		exit = 1
	}
	if *jsonOut || jsonOutput {
		_ = writeJSON(report)
		return exit
	}
	renderDoctorHumanExit(osStdout, report, exit != 0)
	return exit
}

// runDoctorChecks executes the 8 checks against path. The order
// is stable so the JSON output is deterministic for snapshot
// tests. Errors during a check (e.g. permission denied on a file)
// become a "warn" with the why= field populated — a hard error
// here would block the deploy on infrastructure noise.
func runDoctorChecks(path string) doctorReport {
	return runDoctorChecksForShape(path, detectShape(path))
}

func runDoctorChecksForShape(path string, deploymentShape shape) doctorReport {
	return runDoctorChecksForApp(path, deploymentShape, nil)
}

// runDoctorChecksForApp is runDoctorChecksForShape with the app's env and
// secret names for the env-required check; nil means they were not read.
//
// It scans everything under path. deploy's own preflight uses it because the
// deploy pipeline materializes the payload first (HEAD archive in Git mode,
// the working tree in worktree mode), so path is already the exact file set
// packaging will upload.
func runDoctorChecksForApp(path string, deploymentShape shape, appEnv *doctorAppEnv) doctorReport {
	return runDoctorChecksForAppScoped(path, deploymentShape, appEnv, nil)
}

// runDoctorChecksForAppScoped is runDoctorChecksForApp with an optional scope
// excluding the paths packaging leaves out (doctorPackagingScope). scope is
// nil wherever path is already the uploaded payload.
func runDoctorChecksForAppScoped(path string, deploymentShape shape, appEnv *doctorAppEnv, scope *doctorScanScope) doctorReport {
	rep := doctorReport{Path: path}
	// Framework profiles describe app-shaped deployments. A single
	// handler.* tree is a valid zero-config function and should not be
	// reported as an "unknown framework" during its automatic preflight.
	if deploymentShape != shapeFunction {
		if profile, err := frameworkprofile.AnalyzeDir(path); err == nil {
			rep.Profile = filterDoctorProfileWarnings(profile, scope)
		}
	}
	rep.Checks = append(rep.Checks, doctorCheckPortBind(path, scope))
	rep.Checks = append(rep.Checks, doctorCheckLoopbackBind(path, scope))
	rep.Checks = append(rep.Checks, doctorCheckArch(path, scope))
	rep.Checks = append(rep.Checks, doctorCheckEnvRequiredForApp(path, appEnv, scope))
	rep.Checks = append(rep.Checks, doctorCheckStatelessOnly(path, scope))
	if check, present := doctorCheckDurableEntities(path); present {
		rep.Checks = append(rep.Checks, check)
	}
	// The remaining checks need the server (listener probe, metered
	// RAM reading, build dry-run, and cold-boot probe). Preserve their
	// names in the stable JSON shape, but report them as skipped: an
	// unconditional "ok" is a false positive because no observation
	// was made locally.
	rep.Checks = append(rep.Checks, doctorCheckRuntimeOOM())
	rep.Checks = append(rep.Checks, doctorCheckDepInstall())
	rep.Checks = append(rep.Checks, doctorCheckStartupTimeout())
	return rep
}

// filterDoctorProfileWarnings drops profile sources the selected packer
// leaves out. #2669's first symptom was loopback_bind_possible for an ignored
// fixture: frameworkprofile walks the tree on its own, so it needs the same
// scope as the checks. A warning whose sources are all excluded disappears;
// one with no sources (framework_not_detected, ...) is kept.
func filterDoctorProfileWarnings(profile frameworkprofile.Profile, scope *doctorScanScope) *frameworkprofile.Profile {
	if scope == nil {
		return &profile
	}
	warnings := make([]frameworkprofile.Warning, 0, len(profile.Warnings))
	for _, warning := range profile.Warnings {
		if len(warning.Sources) > 0 {
			sources := make([]string, 0, len(warning.Sources))
			for _, source := range warning.Sources {
				if scope.allows(filepath.ToSlash(source), false) {
					sources = append(sources, source)
				}
			}
			warning.Sources = sources
			if len(warning.Sources) == 0 {
				continue
			}
		}
		warnings = append(warnings, warning)
	}
	profile.Warnings = warnings
	return &profile
}

// hasDeployableSource reports whether deploy would accept dir: an app marker,
// a function handler, or a Compose root (which deploys with --project).
// Deploy preflights check their own shape.
func hasDeployableSource(dir string) bool {
	return detectShape(dir) != shapeUnknown || composeFileIn(dir) != ""
}

// noSourceDoctorReport is standalone doctor on a directory deploy would
// refuse. The source scans are skipped rather than run: they walk the whole
// tree, and doctor run from a home directory walked every file under it and
// stalled on macOS-protected folders in ~/Library.
func noSourceDoctorReport(dir string) doctorReport {
	const reason = "no deployable source to scan"
	rep := doctorReport{Path: dir, Checks: []doctorCheck{doctorCheckNoSource()}}
	for _, name := range []string{"port-bind", "loopback-bind", "arch", "env-required", "stateless-only"} {
		rep.Checks = append(rep.Checks, doctorCheck{Name: name, Status: "skipped", Reason: reason})
	}
	rep.Checks = append(rep.Checks, doctorCheckRuntimeOOM(), doctorCheckDepInstall(), doctorCheckStartupTimeout())
	return rep
}

// doctorCheckNoSource reports a directory deploy would refuse: no app marker
// and no function handler. doctor used to pass every local check there and
// end with "No local findings" (Hunt 14 H14-61).
func doctorCheckNoSource() doctorCheck {
	return doctorCheck{
		Name:   "source",
		Status: "error",
		Code:   "no_deployable_source",
		Hint:   "No app or function source was found in this directory, so gregale deploy would refuse it.",
		Fix:    "add package.json, requirements.txt / pyproject.toml / Pipfile / setup.py, go.mod or a Dockerfile at the root for an app, or a single handler.{js,ts,py,go} for a function; or point doctor at the source with --path",
	}
}

// hardCodedPortBindRegex covers common Node, Go, and Python listener forms.
// It deliberately does not match expressions that begin with a PORT lookup,
// even when they include a local fallback (for example process.env.PORT ||
// 3000). This is an advisory heuristic, not proof of the effective listener.
var hardCodedPortBindRegex = regexp.MustCompile(`(?:\b(?:app|application|server|httpServer|httpsServer)\s*\.\s*listen\s*\(\s*[0-9]{1,5}\s*(?:[,)]|$)|\)\s*\.\s*listen\s*\(\s*[0-9]{1,5}\s*(?:[,)]|$)|\bhttp\.ListenAndServe\s*\(\s*["']:[0-9]{1,5}["']|\b(?:app|application|uvicorn)\s*\.\s*run\s*\([^\n)]*\bport\s*=\s*[0-9]{1,5}\b|\bnet\.Listen\s*\(\s*["']tcp["']\s*,\s*["']:[0-9]{1,5}["'])`)

// doctorCheckPortBind surfaces likely fixed listener ports before upload, but
// cannot verify the effective listener without a deployed app. If static
// source inspection finds nothing, retain the explicit skipped result instead
// of implying that runtime port binding was checked.
func doctorCheckPortBind(path string, scope *doctorScanScope) doctorCheck {
	sources := scanSourceExtensions(path, hardCodedPortBindRegex, 5, scope, ".js", ".ts", ".py", ".go")
	if len(sources) > 0 {
		return doctorCheck{
			Name:    "port-bind",
			Status:  "warn",
			Code:    "hard_coded_port",
			Hint:    "Static source inspection found a numeric listener port; runtime binding is unverified and the literal may drift from the deployment profile.",
			Fix:     "Read PORT when starting the server, keeping a local fallback if needed, or set hosting.port in gregale.yaml to match the listener.",
			Sources: sources,
		}
	}
	return doctorCheck{
		Name:   "port-bind",
		Status: "skipped",
		Reason: "requires a deployed app listener probe",
	}
}

// loopbackBindRegex matches a listener call whose host argument is a
// loopback literal: `<any>.listen(..., '127.0.0.1')` (Express, Node's
// http.Server, Fastify's `{host: ...}`), `bind('127.0.0.1', ...)` (Python
// socket), `.run(host='127.0.0.1')` (Flask, uvicorn), and Go's
// `ListenAndServe("localhost:8080")` / `net.Listen("tcp", "127.0.0.1:0")`.
// The match allows other arguments between the open-paren and the host so
// `app.listen(8080, '127.0.0.1')` and `app.listen('127.0.0.1', 8080)` both
// trip. Wider matches would catch string literals in comments; we anchor on
// the call-site shape with the host as an exact string literal. Hunt #9:
// matching only the `app` receiver and 127.0.0.1 passed Node's own
// `server.listen(port, '127.0.0.1')` example and every 'localhost' bind.
var loopbackBindRegex = regexp.MustCompile(
	`(?:\.listen|bind)\s*\([^)]*?['"](?:127\.0\.0\.1|localhost|::1)['"]` +
		`|\.run\s*\([^)]*?\bhost\s*=\s*['"](?:127\.0\.0\.1|localhost|::1)['"]` +
		`|\b(?:ListenAndServe(?:TLS)?|Listen)\s*\([^)]*?"(?:127\.0\.0\.1|localhost|\[::1\]):`)

// doctorCheckLoopbackBind scans the source tree for listeners
// bound to 127.0.0.1. The per-VM bridge forwards to 10.0.0.2,
// so loopback-only binds never receive gateway traffic even
// though the readiness probe passes. Detected here → customer
// gets the fix BEFORE the failed wake.
func doctorCheckLoopbackBind(path string, scope *doctorScanScope) doctorCheck {
	sources := scanLoopbackBindsScoped(path, 5, scope)
	if len(sources) == 0 {
		return doctorCheck{Name: "loopback-bind", Status: "ok"}
	}
	p := whycopy.Decorate(&api.Problem{}, api.CodeAppLoopbackBound, nil)
	return doctorCheck{
		Name:    "loopback-bind",
		Status:  "error",
		Code:    api.CodeAppLoopbackBound,
		Hint:    p.Hint,
		Why:     p.Why,
		Fix:     p.Fix,
		Sources: sources,
	}
}

// doctorCheckArch inspects executable headers rather than matching prose.
// Gregale's current function microVM ABI is Linux/amd64: ELF x86-64 is valid;
// Mach-O, PE, and ELF for another e_machine are local build artifacts that
// cannot execute in the guest.
func doctorCheckArch(path string, scope *doctorScanScope) doctorCheck {
	sources := scanArchitectureScoped(path, 5, scope)
	if len(sources) == 0 {
		return doctorCheck{Name: "arch", Status: "ok"}
	}
	p := whycopy.Decorate(&api.Problem{}, api.CodeAppArchMismatch, nil)
	return doctorCheck{
		Name:    "arch",
		Status:  "error",
		Code:    api.CodeAppArchMismatch,
		Hint:    p.Hint,
		Why:     p.Why,
		Fix:     p.Fix,
		Sources: sources,
	}
}

// envVarRefRegex matches the common static environment access forms used by
// Node, Python, and Go. Keep one capture group for scanEnvRefs so all forms
// feed the same de-duplicated result:
//   - process.env.API_TOKEN / process.env["API_TOKEN"]
//   - os.environ["API_TOKEN"] / os.environ.get("API_TOKEN")
//   - os.Getenv("API_TOKEN")
//
// The name is intentionally bounded to the conventional uppercase env-key
// shape. Dynamic lookups (for example process.env[key]) cannot be reported
// without executing or parsing the customer's program.
var envVarRefRegex = regexp.MustCompile(`(?i)(?:process\.env\s*\.\s*|process\.env\s*\[\s*["']|os\.environ\s*\[\s*["']|os\.environ\s*\.\s*(?:get|setdefault)\s*\(\s*["']|os\.Getenv\s*\(\s*["'])([A-Z_][A-Z0-9_]{2,})`)

// platformInjectedEnvVars are supplied by the runtime rather than by the
// customer's app configuration. Referencing one must not turn a clean
// generated template into an env-required finding (issue #2014).
var platformInjectedEnvVars = map[string]struct{}{
	"FAAS_APP":               {},
	"FAAS_DEPLOY":            {},
	"FAAS_PERSISTENT_WORKER": {},
	"FAAS_RUNTIME":           {},
	"HOME":                   {},
	"LANG":                   {},
	"PATH":                   {},
	"PORT":                   {},
	"PYTHONUNBUFFERED":       {},
	"PYTHON_VERSION":         {},
}

// platformProvidedEnvVar reports a variable the platform supplies, so a
// source reference to it is never missing configuration. It follows apid's
// rule (projectsetup.PlatformProvidedEnvKey): PORT, the GREGALE_ and FAAS_
// namespaces and the identity keys, plus the runtime basics above. FAAS_ is
// stamped by guest-init over customer values (Hunt 14 H14-52); GREGALE_
// carries platform settings such as GREGALE_SERVICE_CA_BUNDLE and service
// URLs (CLI audit 2026-10-31).
func platformProvidedEnvVar(name string) bool {
	if _, ok := platformInjectedEnvVars[name]; ok {
		return true
	}
	return name == "PORT" || strings.HasPrefix(name, "GREGALE_") || strings.HasPrefix(name, "FAAS_") || api.IsPlatformIdentityEnvKey(name)
}

// doctorCheckEnvRequiredForApp scans source for env-var references and flags
// any not declared in `.env`, `.gregale/env.json` or, when app was read, the
// app's env and secret names. Without the app (nil or unchecked) the local
// files may be incomplete, so a finding is a warning. A reference still missing after that comparison is an error; one
// missing only from the local files is a warning, because values set with
// `env set` or `secrets set` never appear there (CLI audit 2026-10-31).
func doctorCheckEnvRequiredForApp(path string, app *doctorAppEnv, scope *doctorScanScope) doctorCheck {
	refs := scanEnvRefsScoped(path, envVarRefRegex, scope)
	if len(refs) == 0 {
		return doctorCheck{Name: "env-required", Status: "ok"}
	}
	declared := loadDeclaredEnv(path)
	for name := range manifestBindingEnv(path) {
		declared[name] = true
	}
	if app.checked() {
		for name := range app.Names {
			declared[name] = true
		}
	}
	optional := loadOptionalEnv(path)
	for _, r := range scanOptionalEnvRefsScoped(path, envVarRefRegex, scope) {
		optional[r] = true
	}
	missing := []string{}
	for _, r := range refs {
		if platformProvidedEnvVar(r) {
			continue
		}
		if _, ok := declared[r]; !ok {
			if optional[r] {
				continue
			}
			missing = append(missing, r)
		}
	}
	if len(missing) == 0 {
		return doctorCheck{Name: "env-required", Status: "ok"}
	}
	p := whycopy.Decorate(&api.Problem{}, api.CodeEnvVarMissing, missing[0])
	check := doctorCheck{
		Name:    "env-required",
		Status:  "error",
		Code:    api.CodeEnvVarMissing,
		Hint:    p.Hint,
		Why:     p.Why,
		Fix:     p.Fix,
		Sources: missing,
	}
	if !app.checked() {
		check.Status = "warn"
		check.Hint = "your code references env vars missing from .env and .gregale/env.json; " + app.uncheckedReason()
		check.Why = strings.TrimSpace(check.Why + " Only the local .env and .gregale/env.json were read, so values set with `gregale env set` or `gregale secrets set` are not counted.")
	}
	return check
}

// doctorCheckStatelessOnly mirrors the G13 stateless-only platform
// gate. Detects Dockerfile VOLUME directives, top-level data/
// db/ directories, and a curated list of stateful base images
// (postgres, redis, mongo, mysql). The runtime path is the same;
// preflight surfaces the finding before the build eats the
// customer's 10-minute slot.
func doctorCheckStatelessOnly(path string, scope *doctorScanScope) doctorCheck {
	matched := scanStatelessShapeScoped(path, scope)
	if len(matched) == 0 {
		return doctorCheck{Name: "stateless-only", Status: "ok"}
	}
	p := whycopy.Decorate(&api.Problem{}, api.CodeStatelessOnlyViolation, nil)
	return doctorCheck{
		Name:    "stateless-only",
		Status:  "error",
		Code:    api.CodeStatelessOnlyViolation,
		Hint:    p.Hint,
		Why:     p.Why,
		Fix:     p.Fix,
		Sources: matched,
	}
}

// doctorCheckRuntimeOOM is a server-side check. Runtime RAM telemetry
// lives in meterd, so a local preflight cannot evaluate it.
func doctorCheckRuntimeOOM() doctorCheck {
	return doctorCheck{Name: "runtime-oom", Status: "skipped", Reason: "requires deployed-app RAM telemetry"}
}

// doctorCheckDepInstall is a build-time check. The actual resolver
// runs in the platform build environment, not in this source scan.
func doctorCheckDepInstall() doctorCheck {
	return doctorCheck{Name: "dep-install", Status: "skipped", Reason: "requires the platform build environment"}
}

// doctorCheckStartupTimeout is a runtime check. The cold-boot probe
// window is evaluated only after the app is deployed.
func doctorCheckStartupTimeout() doctorCheck {
	return doctorCheck{Name: "startup-timeout", Status: "skipped", Reason: "requires a deployed-app cold-boot probe"}
}

// scanSource walks path looking for files matching re. The match
// is per-line and capped at maxHits results to keep the report
// readable on large repos. Returns "file:line" strings (line is
// always 1 today; line-by-line grep would require bufio.Scanner
// per file, which adds 30 LoC for marginal value).
func scanSource(root string, re *regexp.Regexp, maxHits int) []string {
	return scanSourceFiltered(root, re, maxHits, nil)
}

func scanSourceExtensions(root string, re *regexp.Regexp, maxHits int, scope *doctorScanScope, extensions ...string) []string {
	allowed := make(map[string]struct{}, len(extensions))
	for _, extension := range extensions {
		allowed[strings.ToLower(extension)] = struct{}{}
	}
	return scanSourceSkipping(root, re, maxHits, allowed, "", scope)
}

// localOnlyMarker on a listener line declares it deliberately local, such as
// the data-api template's development server in dev.mjs, which `doctor`
// reported as app_loopback_bound although the deployed server.mjs binds
// 0.0.0.0 (Hunt 14 H14-92). Only the loopback scan honours it.
const localOnlyMarker = "gregale:local-only"

// scanLoopbackBinds is scanSource for loopbackBindRegex, skipping lines that
// carry localOnlyMarker. It scans every file; the doctor walk uses
// scanLoopbackBindsScoped to apply the packaging scope.
func scanLoopbackBinds(root string, maxHits int) []string {
	return scanLoopbackBindsScoped(root, maxHits, nil)
}

func scanLoopbackBindsScoped(root string, maxHits int, scope *doctorScanScope) []string {
	return scanSourceSkipping(root, loopbackBindRegex, maxHits, nil, localOnlyMarker, scope)
}

func scanSourceFiltered(root string, re *regexp.Regexp, maxHits int, extensions map[string]struct{}) []string {
	return scanSourceSkipping(root, re, maxHits, extensions, "", nil)
}

// scanSourceSkipping is scanSourceFiltered that also ignores lines containing
// skip, when skip is not empty, and paths the selected packer leaves out.
func scanSourceSkipping(root string, re *regexp.Regexp, maxHits int, extensions map[string]struct{}, skip string, scope *doctorScanScope) []string {
	out := []string{}
	patterns := loadGregaleignore(root)
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		// filepath.Walk delivers (path, nil, err) when it can't even
		// stat the entry (permission-denied, broken symlink, mid-walk
		// delete). Skip without reading info when it's nil — the
		// regular path-resumption logic still calls us on the next
		// entry, so the scan continues past the unreadable node.
		if info == nil {
			return nil
		}
		if err != nil || info.IsDir() {
			if info.IsDir() && doctorPathExcluded(root, p, info, patterns, scope) {
				return filepath.SkipDir
			}
			// (err != nil with info != nil is rare — it means the
			// entry exists but a child walk failed. Returning nil
			// matches the original behaviour: a per-entry error
			// doesn't abort the scan, the walk continues past the
			// unreadable node.)
			return nil
		}
		if doctorPathExcluded(root, p, info, patterns, scope) {
			return nil
		}
		if extensions != nil {
			if _, ok := extensions[strings.ToLower(filepath.Ext(p))]; !ok {
				return nil
			}
		}
		if len(out) >= maxHits {
			return filepath.SkipAll
		}
		if info.Size() > 1<<20 { // skip files > 1 MB
			return nil
		}
		//nolint:forbidigo // filepath.Walk has already resolved p (the walked root is the customer input, not p itself); the regex is read-only line-by-line and we never execute any path. Same security discipline as openCustomerFile: no follow on symlinks, no exec.
		f, err := os.Open(p)
		if err != nil {
			return err // propagate to filepath.Walk so the scan continues past unreadable files (nilerr: we don't mask the error)
		}
		defer func() { _ = f.Close() }() //nolint:errcheck // read-only scan; close is best-effort
		scanner := bufio.NewScanner(f)
		lineNumber := 0
		for scanner.Scan() {
			lineNumber++
			line := scanner.Text()
			if !envRefCommentOnlyLine(line) && re.MatchString(line) && (skip == "" || !strings.Contains(line, skip)) {
				out = append(out, fmt.Sprintf("%s:%d", p, lineNumber))
				break
			}
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// scanEnvRefs walks source-like files collecting every distinct env-var name
// referenced. Documentation and comment-only lines are ignored so examples
// in READMEs do not become runtime findings. The regex has a capture group;
// we deduplicate by name and return sorted. Multiple references on one source
// line are all considered so a compact config expression cannot hide a key.
func scanEnvRefs(root string, re *regexp.Regexp) []string {
	return scanEnvRefsMatching(root, re, nil, nil)
}

func scanEnvRefsScoped(root string, re *regexp.Regexp, scope *doctorScanScope) []string {
	return scanEnvRefsMatching(root, re, nil, scope)
}

// scanOptionalEnvRefs returns references that have an obvious source-level
// fallback: JavaScript's ||/?? operators or Python's os.environ.get(...,
// default). These variables are optional by construction and should not be
// reported as missing when the project has not supplied a value.
func scanOptionalEnvRefs(root string, re *regexp.Regexp) []string {
	return scanOptionalEnvRefsScoped(root, re, nil)
}

func scanOptionalEnvRefsScoped(root string, re *regexp.Regexp, scope *doctorScanScope) []string {
	return scanEnvRefsMatching(root, re, func(line string, match []int) bool {
		return envRefHasFallback(line, match)
	}, scope)
}

func scanEnvRefsMatching(root string, re *regexp.Regexp, accept func(string, []int) bool, scope *doctorScanScope) []string {
	seen := map[string]bool{}
	patterns := loadGregaleignore(root)
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		// Mirror scanSource's nil-info guard: filepath.Walk delivers
		// (path, nil, err) for unreadable nodes (permission-denied,
		// broken symlink, mid-walk delete). Skip without reading
		// info so the scan continues past the unreadable entry.
		if info == nil {
			return nil
		}
		if err != nil || info.IsDir() {
			if info.IsDir() && doctorPathExcluded(root, p, info, patterns, scope) {
				return filepath.SkipDir
			}
			return nil
		}
		if doctorPathExcluded(root, p, info, patterns, scope) {
			return nil
		}
		if envRefDocumentationFile(p) {
			return nil
		}
		if info.Size() > 1<<20 {
			return nil
		}
		//nolint:forbidigo // filepath.Walk has already resolved p (the walked root is the customer input, not p itself); the regex is read-only line-by-line and we never execute any path. Same security discipline as openCustomerFile: no follow on symlinks, no exec.
		f, err := os.Open(p)
		if err != nil {
			return err // propagate to filepath.Walk so the scan continues past unreadable files (nilerr: we don't mask the error)
		}
		defer func() { _ = f.Close() }() //nolint:errcheck // read-only scan; close is best-effort
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			line := scanner.Text()
			if envRefCommentOnlyLine(line) {
				continue
			}
			for _, match := range re.FindAllStringSubmatchIndex(line, -1) {
				if len(match) < 4 || (accept != nil && !accept(line, match)) {
					continue
				}
				seen[strings.ToUpper(line[match[2]:match[3]])] = true
			}
		}
		return nil
	})
	out := []string{}
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var doctorNoiseDirs = map[string]bool{
	"test": true, "tests": true, "fixture": true, "fixtures": true,
	"testdata": true, "docs": true, "documentation": true, "generated": true,
	"__generated__": true, ".github": true,
}

// doctorPathExcluded applies the archive's real exclusions plus source-only
// paths that do not describe production behavior. The explicit path argument
// remains the workload-root mechanism for monorepos.
func doctorPathExcluded(root, path string, info os.FileInfo, patterns []gregaleignorePattern, scope *doctorScanScope) bool {
	if info == nil || path == root {
		return false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return true
	}
	rel = filepath.ToSlash(rel)
	if !scope.allows(rel, info.IsDir()) {
		return true
	}
	if shouldExclude(rel, info.IsDir(), patterns) {
		return true
	}
	base := strings.ToLower(info.Name())
	if info.IsDir() {
		return doctorNoiseDirs[base]
	}
	if envRefDocumentationFile(path) || strings.HasSuffix(base, ".map") || strings.Contains(base, ".generated.") {
		return true
	}
	ext := strings.ToLower(filepath.Ext(base))
	stem := strings.TrimSuffix(base, ext)
	// Python's pytest/unittest convention names tests test_*.py and keeps
	// fixtures in conftest.py.
	if ext == ".py" && (strings.HasPrefix(stem, "test_") || stem == "conftest") {
		return true
	}
	return strings.HasSuffix(stem, "_test") || strings.HasSuffix(stem, ".test") || strings.HasSuffix(stem, ".spec")
}

func scanArchitecture(root string, maxHits int) []string {
	return scanArchitectureScoped(root, maxHits, nil)
}

func scanArchitectureScoped(root string, maxHits int, scope *doctorScanScope) []string {
	patterns := loadGregaleignore(root)
	out := make([]string, 0, maxHits)
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if info == nil {
			return nil //nolint:nilerr // unreadable entries are skipped by this best-effort advisory scan.
		}
		if info.IsDir() {
			if doctorPathExcluded(root, path, info, patterns, scope) {
				return filepath.SkipDir
			}
			return nil
		}
		if err != nil || doctorPathExcluded(root, path, info, patterns, scope) || !info.Mode().IsRegular() {
			return nil //nolint:nilerr // unreadable files are skipped by this best-effort advisory scan.
		}
		if len(out) >= maxHits {
			return filepath.SkipAll
		}
		f, openErr := os.Open(path) //nolint:forbidigo // read-only header inspection of a walked customer path.
		if openErr != nil {
			return nil //nolint:nilerr // unreadable files are skipped by this best-effort advisory scan.
		}
		var header [64]byte
		n, _ := io.ReadFull(f, header[:])
		_ = f.Close()
		if executableHeaderMismatch(header[:n]) {
			out = append(out, path+":1")
		}
		return nil
	})
	sort.Strings(out)
	return out
}

func executableHeaderMismatch(header []byte) bool {
	if len(header) >= 20 && string(header[:4]) == "\x7fELF" {
		var order binary.ByteOrder = binary.LittleEndian
		if header[5] == 2 {
			order = binary.BigEndian
		} else if header[5] != 1 {
			return true
		}
		return order.Uint16(header[18:20]) != 62 // ELF EM_X86_64
	}
	if len(header) < 4 {
		return false
	}
	magic := binary.BigEndian.Uint32(header[:4])
	switch magic {
	case 0xfeedface, 0xfeedfacf, 0xcefaedfe, 0xcffaedfe, 0xcafebabe, 0xbebafeca:
		return true // Mach-O thin/fat
	}
	return len(header) >= 2 && header[0] == 'M' && header[1] == 'Z' // PE/COFF
}

// envRefHasFallback recognizes the suffix after the captured key in the
// source line. The regex intentionally stops at the key, so bracket/quote
// delimiters are stripped before checking for the fallback operator or the
// comma that introduces Python's default argument.
func envRefHasFallback(line string, match []int) bool {
	if len(match) < 2 || match[1] < 0 || match[1] > len(line) {
		return false
	}
	matched := strings.ToLower(line[match[0]:match[1]])
	isPythonGetter := strings.Contains(matched, "os.environ.") &&
		(strings.Contains(matched, ".get") || strings.Contains(matched, ".setdefault"))
	suffix := strings.TrimSpace(line[match[1]:])
	for len(suffix) > 0 {
		switch suffix[0] {
		case '"', '\'', ']', ')':
			suffix = strings.TrimSpace(suffix[1:])
		default:
			goto delimitersStripped
		}
	}

delimitersStripped:
	return strings.HasPrefix(suffix, "||") ||
		strings.HasPrefix(suffix, "??") ||
		(isPythonGetter && strings.HasPrefix(suffix, ",")) ||
		(strings.HasPrefix(suffix, "or") && (len(suffix) == 2 || suffix[2] == ' ' || suffix[2] == '\t'))
}

func envRefCommentOnlyLine(line string) bool {
	line = strings.TrimSpace(line)
	return line == "" ||
		strings.HasPrefix(line, "//") ||
		strings.HasPrefix(line, "#") ||
		strings.HasPrefix(line, "/*") ||
		strings.HasPrefix(line, "<!--")
}

func envRefDocumentationFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".mdx", ".rst", ".adoc":
		return true
	default:
		return false
	}
}

// loadDeclaredEnv reads the local `.env` file (the shape `gregale
// env push` consumes) and returns the set of declared env-var
// names. The customer maintains `.env` by hand and pipes it into
// `gregale env push`; the doctor runs the same read so an
// undeclared `process.env.STRIPE_KEY` in the source shows up as
// missing from the customer-authored file.
//
// The parser is intentionally minimal: KEY=VALUE lines, leading
// whitespace tolerated, `export ` prefix tolerated, full-line
// comments (`#`) and blank lines skipped. Quote characters on the
// value are not stripped (the doctor only needs the key set, not
// the value). Lines that don't match the [A-Z_][A-Z0-9_]* key
// shape are skipped — those are usually a stray literal at the
// top of the file (e.g. "# Stripe dev keys" before the first
// assignment).
//
// The legacy `.gregale/env.json` path is read as a fallback for
// projects that pre-date the `env push` flow (the apid persistence
// shape). Both paths union into the returned set.
// manifestBindingEnv returns the variables gregale.yaml's database bindings
// supply: a deploy binds each one, so code that reads DATABASE_URL (or a
// binding's own `env:` key) is configured even though no .env names it. An
// unreadable or invalid manifest adds nothing; deploy reports it separately.
func manifestBindingEnv(path string) map[string]bool {
	names := map[string]bool{}
	m, ok, err := gregalemanifest.Load(path)
	if err != nil || !ok || m == nil {
		return names
	}
	for _, d := range m.Databases {
		names[d.EffectiveEnvironmentKey()] = true
	}
	return names
}

func loadDeclaredEnv(path string) map[string]bool {
	declared := map[string]bool{}
	// 1. Modern path: `.env` (the customer-authored file).
	// Route through openCustomerFile (cmd/gregale/commands5.go:493)
	// so the pre-open + post-open Lstat discipline fires — a
	// customer could `ln -sf` the .env to /etc/passwd between our
	// scan and the read, and openCustomerFile is the boundary
	// that catches it. The bare os.Open in the legacy fallback
	// below is on the apid-persistence path and is the documented
	// exception (commands_doctor.go is in the lint-tripwire
	// exceptions list alongside commands_doctor.go's own
	// filepath.Walk callbacks).
	envPath := filepath.Join(path, ".env")
	if f, err := openCustomerFile(envPath); err == nil {
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			line = strings.TrimPrefix(line, "export ")
			eq := strings.IndexByte(line, '=')
			if eq <= 0 {
				continue
			}
			key := strings.TrimSpace(line[:eq])
			if !isDeclaredEnvKey(key) {
				continue
			}
			declared[strings.ToUpper(key)] = true
		}
		_ = f.Close()
	}
	// 2. Legacy path: `.gregale/env.json` (apid persistence shape).
	cfgPath := filepath.Join(path, ".gregale", "env.json")
	if data, err := os.ReadFile(cfgPath); err == nil {
		var parsed map[string]any
		if err := json.Unmarshal(data, &parsed); err == nil {
			for k := range parsed {
				if strings.EqualFold(k, "optional") {
					continue
				}
				if !isDeclaredEnvKey(k) {
					continue
				}
				declared[strings.ToUpper(k)] = true
			}
		}
	}
	// 3. A Compose file that opts in to env import (x-gregale-env-import)
	// supplies its services' plain `environment:` values on deploy. Doctor
	// warned that DATABASE_URL was missing although Compose set it (prod
	// 2026-11-19). An entry without a value comes from the host, so it
	// still counts as missing.
	if compose, err := reposcan.ReadComposeEnv(os.DirFS(path)); err == nil {
		for service, entries := range compose.Services {
			if !compose.OptedIn(service) {
				continue
			}
			for key, value := range entries {
				if value != nil && isDeclaredEnvKey(key) {
					declared[strings.ToUpper(key)] = true
				}
			}
		}
	}
	return declared
}

// loadOptionalEnv reads the optional-key declaration from the legacy
// `.gregale/env.json` metadata shape. The ordinary flat key/value shape stays
// backwards compatible; projects may add `"optional": ["KEY"]` to mark
// values that are intentionally absent in some environments.
func loadOptionalEnv(path string) map[string]bool {
	optional := map[string]bool{}
	data, err := os.ReadFile(filepath.Join(path, ".gregale", "env.json"))
	if err != nil {
		return optional
	}
	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		return optional
	}
	values, ok := parsed["optional"]
	if !ok {
		return optional
	}
	switch values := values.(type) {
	case []any:
		for _, value := range values {
			if key, ok := value.(string); ok && isDeclaredEnvKey(key) {
				optional[strings.ToUpper(key)] = true
			}
		}
	case map[string]any:
		for key := range values {
			if isDeclaredEnvKey(key) {
				optional[strings.ToUpper(key)] = true
			}
		}
	}
	return optional
}

// isDeclaredEnvKey accepts the canonical env-var name shape
// (uppercase letters, digits, underscores; starts with a letter
// or underscore, ≥2 chars). Mirrors the envVarRefRegex capture
// group so the set is comparable to the refs scan.
func isDeclaredEnvKey(k string) bool {
	if len(k) < 2 {
		return false
	}
	for i, r := range k {
		if r == '_' {
			continue
		}
		if i == 0 && (r >= 'a' && r <= 'z') {
			// tolerate lowercase first char; we upper-case
			// before the map lookup
			continue
		}
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

// scanStatelessShape scans for Dockerfile VOLUME lines and for database
// files under a top-level data/ or db/ directory, the same rule apid
// applies at accept time (pkg/statelessshape). Migrations and other
// source in those directories are fine.
func scanStatelessShape(path string) []string {
	return scanStatelessShapeScoped(path, nil)
}

func scanStatelessShapeScoped(path string, scope *doctorScanScope) []string {
	out := []string{}
	_ = filepath.Walk(path, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			// Propagate the walk error so unreadable subtrees don't
			// silently produce false negatives. nilerr-flagged if
			// we return nil here.
			return err
		}
		if info.IsDir() {
			if rel, relErr := filepath.Rel(path, p); relErr == nil && !scope.allows(filepath.ToSlash(rel), true) {
				return filepath.SkipDir
			}
			return nil
		}
		if rel, relErr := filepath.Rel(path, p); relErr == nil && info.Mode().IsRegular() {
			rel = filepath.ToSlash(rel)
			if !scope.allows(rel, false) {
				return nil
			}
			if statelessshape.StateDirOf(rel) != "" && statelessshape.DatabaseFile(rel, readFileHeader(p, statelessshape.HeaderBytes)) {
				out = append(out, p)
				return nil
			}
		}
		if filepath.Base(p) == "Dockerfile" {
			//nolint:forbidigo // filepath.Walk has already resolved p; Dockerfile contents are read-only line-by-line to detect VOLUME directives. Same security discipline as openCustomerFile: no follow on symlinks, no exec.
			f, err := os.Open(p)
			if err != nil {
				return err // propagate to filepath.Walk so the scan continues past unreadable files (nilerr: we don't mask the error)
			}
			defer func() { _ = f.Close() }() //nolint:errcheck // read-only scan; close is best-effort
			scanner := bufio.NewScanner(f)
			for scanner.Scan() {
				if len(statelessshape.StatefulVolume(scanner.Text())) > 0 {
					out = append(out, p)
					break
				}
			}
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// renderDoctorHuman emits the human-readable report. One line
// per check: ok ✓, warn !, error ✗, or skipped. When a check is
// warn/error the whycopy hint follows on the next line (indented,
// no glyph). Skipped checks carry their reason so the summary never
// implies that an unperformed check passed.
func renderDoctorHuman(w io.Writer, rep doctorReport) {
	renderDoctorHumanExit(w, rep, rep.HasErrors())
}

// renderDoctorHumanExit renders the report; failing says the command exits 1
// on it, so the footer does not suggest --strict to make it fail.
func renderDoctorHumanExit(w io.Writer, rep doctorReport, failing bool) {
	renderDoctorReport(w, rep, failing, false, false)
}

// renderDoctorDeploy is the report as deploy prints it: findings only, with
// the passed and skipped checks counted on one line. `gregale doctor` lists
// every check; deploy output is read by people and agents alike, and the
// 2026-11-23 agent eval saw agents cut it with tail on most deploys.
// doctorStrict says the deploy already runs with --doctor-strict, which
// blocks on errors only, so the footer does not suggest --strict.
func renderDoctorDeploy(w io.Writer, rep doctorReport, doctorStrict bool) {
	renderDoctorReport(w, rep, rep.HasErrors(), true, doctorStrict)
}

func renderDoctorReport(w io.Writer, rep doctorReport, failing, compact, doctorStrict bool) {
	renderDoctorReadiness(w, rep)
	if rep.Image != nil {
		renderDoctorImage(w, rep.Image)
	} else {
		_, _ = fmt.Fprintf(w, "gregale doctor — %s\n", rep.Path)
		if rep.Profile != nil {
			_, _ = fmt.Fprintf(w, "  profile: %s", rep.Profile.Framework)
			if rep.Profile.FrameworkVer != "" {
				_, _ = fmt.Fprintf(w, " %s", rep.Profile.FrameworkVer)
			}
			if rep.Profile.StartCommand != "" {
				_, _ = fmt.Fprintf(w, " · start=%s", rep.Profile.StartCommand)
			}
			// A worker: manifest has no listener; the framework's default
			// port and health path described it as HTTP (Hunt 14 H14-42).
			if manifestDeployExecutionMode(rep.Path) == api.ExecutionModeWorker {
				_, _ = fmt.Fprintln(w, " · worker (no HTTP listener)")
			} else if rep.Profile.HealthDefaulted {
				// No health route found: ready once the port accepts
				// connections (ADR-079 amendment 2), not a /healthz probe.
				_, _ = fmt.Fprintf(w, " · port=%d · health=none (ready once the port accepts connections)\n", rep.Profile.Port)
			} else {
				_, _ = fmt.Fprintf(w, " · port=%d · health=%s\n", rep.Profile.Port, rep.Profile.HealthPath)
			}
		}
	}
	_, _ = fmt.Fprintln(w, strings.Repeat("─", 60))
	hasFinding := false
	hasSkipped := false
	passed, skipped := 0, 0
	for _, c := range rep.Checks {
		switch c.Status {
		case "ok":
			passed++
			if compact {
				continue
			}
			result := "ok"
			if c.Detail != "" {
				result = c.Detail
			}
			if Enabled() {
				_, _ = fmt.Fprintf(w, "  ✓ %s — %s\n", c.Name, result)
			} else {
				_, _ = fmt.Fprintf(w, "  %s — %s\n", c.Name, result)
			}
		case "warn":
			hasFinding = true
			if Enabled() {
				_, _ = fmt.Fprintf(w, "  ! %s — warn\n", c.Name)
			} else {
				_, _ = fmt.Fprintf(w, "  %s — warn\n", c.Name)
			}
			if c.Hint != "" {
				RenderHintRow(w, c.Hint)
			}
			if c.Fix != "" {
				RenderFixRow(w, c.Fix)
			}
			if len(c.Sources) > 0 {
				_, _ = fmt.Fprintf(w, "    sources: %s\n", strings.Join(c.Sources, ", "))
			}
		case "error":
			hasFinding = true
			if Enabled() {
				_, _ = fmt.Fprintf(w, "  ✗ %s — %s\n", c.Name, c.Code)
			} else {
				_, _ = fmt.Fprintf(w, "  %s — %s\n", c.Name, c.Code)
			}
			if c.Hint != "" {
				RenderHintRow(w, c.Hint)
			}
			if c.Fix != "" {
				RenderFixRow(w, c.Fix)
			}
			if len(c.Sources) > 0 {
				_, _ = fmt.Fprintf(w, "    sources: %s\n", strings.Join(c.Sources, ", "))
			}
			renderDoctorCheckOutput(w, c.Output)
		case "skipped":
			hasSkipped = true
			skipped++
			if compact {
				continue
			}
			_, _ = fmt.Fprintf(w, "  %s — skipped\n", c.Name)
			if c.Reason != "" {
				_, _ = fmt.Fprintf(w, "    reason: %s\n", c.Reason)
			}
		}
	}
	// Actionable profile warnings are findings too: a malformed package.json
	// read "No local findings" (#6640).
	for _, warning := range rep.ActionableProfileWarnings() {
		hasFinding = true
		if Enabled() {
			_, _ = fmt.Fprintf(w, "  ! profile %s — warn\n", warning.Code)
		} else {
			_, _ = fmt.Fprintf(w, "  profile %s — warn\n", warning.Code)
		}
		RenderHintRow(w, warning.Message)
		if len(warning.Sources) > 0 {
			_, _ = fmt.Fprintf(w, "    sources: %s\n", strings.Join(warning.Sources, ", "))
		}
	}
	if compact && passed+skipped > 0 {
		// "other" only when findings are listed above; a skipped check has
		// its own reason, which `gregale doctor` prints.
		var parts []string
		if passed > 0 {
			other := ""
			if hasFinding {
				other = "other "
			}
			parts = append(parts, fmt.Sprintf("%d %scheck(s) passed", passed, other))
		}
		if skipped > 0 {
			parts = append(parts, fmt.Sprintf("%d skipped", skipped))
		}
		_, _ = fmt.Fprintf(w, "  %s; `gregale doctor` lists every check\n", strings.Join(parts, ", "))
	}
	if !hasFinding {
		_, _ = fmt.Fprintln(w)
		if hasSkipped {
			_, _ = fmt.Fprintln(w, "No local findings. Some checks require a deployed app and were skipped.")
		} else {
			_, _ = fmt.Fprintln(w, "All checks passed. Run `gregale deploy` to ship.")
		}
	} else if failing {
		_, _ = fmt.Fprintln(w)
		_, _ = fmt.Fprintln(w, "Fix the above findings before deploy.")
	} else {
		_, _ = fmt.Fprintln(w)
		// Only warnings: deploy goes ahead, and `deploy --dry-run` follows
		// this with "No blocking findings" (prod hunt 2026-11-21).
		if doctorStrict {
			_, _ = fmt.Fprintln(w, "The warnings above do not block a deploy: --doctor-strict blocks error-class checks only. Run `gregale doctor --strict` to fail on them in CI.")
		} else {
			_, _ = fmt.Fprintln(w, "The warnings above do not block a deploy; review them, or run with --strict to fail on them in CI.")
		}
	}
}

// renderDoctorCheckOutput prints a booted container's last output, indented.
func renderDoctorCheckOutput(w io.Writer, output string) {
	if output == "" {
		return
	}
	_, _ = fmt.Fprintln(w, "    container output (last lines):")
	for _, line := range strings.Split(output, "\n") {
		_, _ = fmt.Fprintf(w, "      %s\n", line)
	}
}
