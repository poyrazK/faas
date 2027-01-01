// adr: 20261023115741 — the CLI hides the commands of a capability whose
// platform flag is off for the account.
package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/productcap"
)

// ungatedCommands are customer commands no capability owns, with the reason
// they stay visible for every account.
var ungatedCommands = map[string]string{
	"add":          "provisions resources; each verb is owned by its resource's capability",
	"menu":         "guided entry point",
	"web-agents":   "creates an ordinary app and names the plan it needs",
	"export":       "verifies saved list exports offline; any account's own files",
	"start":        "first-deploy guide",
	"capabilities": "reports what is released",
	"dashboard":    "opens the dashboard",
	"doctor":       "local source checks",
	"guide":        "offline task pages that name commands",
	"deploy":       "core deploy",
	"deploys":      "core deploy",
	"deployment":   "core deploy",
	"deployments":  "core deploy",
	"invoke":       "calls an app",
	"login":        "sign-in",
	"update":       "updates the local CLI binary",
	"logout":       "sign-in",
	"signup":       "sign-in",
	"whoami":       "sign-in",
	"link":         "local checkout state",
	"unlink":       "local checkout state",
	"profile":      "local connection profiles",
	"context":      "local configuration",
	"config":       "local configuration",
	"open":         "opens an app",
	"status":       "platform status",
	"version":      "local",
	"functions":    "writes local type files from gregale.yaml; no server call",
	"upload-cache": "local resumable uploads",
	"completion":   "local",
	"man":          "local",
	"previews":     "joins previews, so it must stay visible",
}

func TestEveryCustomerCommandHasACapability(t *testing.T) {
	paths := map[string]bool{}
	for _, command := range *main.CliCommands {
		paths[command.Name] = true
		for _, sub := range command.Subcommands {
			paths[command.Name+" "+sub.Name] = true
			for _, leaf := range sub.Subcommands {
				paths[command.Name+" "+sub.Name+" "+leaf.Name] = true
			}
		}
		if command.Audience != 0 {
			continue
		}
		_, ungated := ungatedCommands[command.Name]
		owned := main.CliPathCapability(command.Name) != ""
		switch {
		case !owned && !ungated:
			t.Errorf("customer command %q has no capability: add it to a capability's cli list in pkg/productcap/catalog.json, or to ungatedCommands with a reason", command.Name)
		case owned && ungated:
			t.Errorf("command %q is owned by %q and also listed as ungated", command.Name, main.CliPathCapability(command.Name))
		}
	}
	catalog, err := productcap.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, capability := range catalog.Capabilities {
		for _, path := range capability.CLI {
			if !paths[path] {
				t.Errorf("capability %q owns cli path %q, which is not a command or verb in the manifest", capability.ID, path)
			}
		}
	}
}

func TestCommandCapabilityPath(t *testing.T) {
	for _, tc := range []struct {
		args []string
		path string
		owns string
	}{
		{[]string{"realtime", "list"}, "realtime list", "realtime"},
		{[]string{"bucket", "lifecycle", "my-app"}, "bucket lifecycle", "object-lifecycle"},
		{[]string{"app", "my-app", "tcp", "list"}, "app tcp list", "tcp-listeners"},
		{[]string{"app", "my-app", "rename"}, "app rename", "apps"},
		{[]string{"crons", "--json"}, "crons", "crons"},
		// Hunt 14 H14-89: these routes belong to previews hidden on
		// production-us, so the commands must be owned by them too.
		{[]string{"debug", "requests", "list", "my-app"}, "debug requests list", "production-debugger"},
		{[]string{"debug", "compare", "my-app"}, "debug compare", "production-debugger"},
		{[]string{"debug", "bundle"}, "debug bundle", "app-health"},
		{[]string{"debug", "bundle", "my-app", "req"}, "debug bundle", "app-health"},
		{[]string{"debug", "start", "my-app"}, "debug start", "app-health"},
		{[]string{"debug", "coverage", "my-app"}, "debug coverage", "debug"},
		{[]string{"app", "my-app", "security"}, "app security", "signed-deploys"},
		{[]string{"app", "my-app", "routes"}, "app routes", "route-insights"},
		// Hunt 14 H14-100: the profile gate route belongs to the internal
		// traffic-profiles capability.
		{[]string{"canary", "gate", "dep"}, "canary gate", "traffic-profiles"},
		// rc.318 field report: these answered a bare "no such API route"
		// on production-us, where their preview capabilities are off.
		{[]string{"alerts", "actions", "--app", "my-app"}, "alerts actions", "alert-rollbacks"},
		{[]string{"app", "my-app", "exec", "--", "ls"}, "app exec", "app-tasks"},
		{[]string{"app", "my-app", "cp", "/tmp/x", "-"}, "app cp", "interactive-app-sessions"},
		{[]string{"app", "my-app", "port-forward", "5432:db:5432"}, "app port-forward", "interactive-app-sessions"},
		// ChronoLake report: `app network show` and `doctor` inspect any
		// app's network (docs/networking.md); only attaching a private
		// network is the private-networks preview.
		{[]string{"app", "my-app", "network", "show"}, "app network show", "apps"},
		{[]string{"app", "my-app", "network", "doctor"}, "app network doctor", "apps"},
		{[]string{"app", "my-app", "network", "attach", "net", "--region", "r", "--cidrs", "10.0.0.0/24"}, "app network attach", "private-networks"},
		{[]string{"app", "my-app", "network", "detach"}, "app network detach", "private-networks"},
		{[]string{"deploy"}, "deploy", ""},
	} {
		path := main.CommandCapabilityPath(tc.args)
		if path != tc.path || main.CliPathCapability(path) != tc.owns {
			t.Errorf("%q → path %q owned by %q, want %q owned by %q", tc.args, path, main.CliPathCapability(path), tc.path, tc.owns)
		}
	}
}

// clearCapabilityReleaseAll turns off the test binary's show-everything
// default so the test sees capability hiding. The last run's view stays
// memoized, so the cleanup forgets it: a later test that calls a command
// directly, without run, must not inherit a hidden capability.
func clearCapabilityReleaseAll(t *testing.T) {
	t.Helper()
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "")
	t.Cleanup(main.ResetCapabilityView)
}

// runCLI runs the CLI and returns its exit code, stdout and stderr.
func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	oldOut, oldErr := *main.OsStdout, *main.OsStderr
	*main.OsStdout, *main.OsStderr = &out, &errOut
	defer func() { *main.OsStdout, *main.OsStderr = oldOut, oldErr }()
	code := main.Run(args)
	return code, out.String(), errOut.String()
}

func listsCommand(help, name string) bool {
	return strings.Contains(help, "\n  "+name+" ")
}

func TestLoggedOutHelpShowsTierDefaults(t *testing.T) {
	clearCapabilityReleaseAll(t)
	t.Setenv("FAAS_TOKEN", "")
	t.Setenv("FAAS_COMPLETION_CACHE_PATH", filepath.Join(t.TempDir(), "cache.json"))

	// Realtime, the Data API and dead letters are beta, so the preview
	// command here is email.
	// Completion is checked by the command's own block, not the bare word.
	const emailBlock = `if [ "$cmd" = "email" ]`
	_, help, _ := runCLI(t, "help", "--all")
	if !listsCommand(help, "cron") || !listsCommand(help, "realtime") || !listsCommand(help, "dlq") || listsCommand(help, "email") {
		t.Fatalf("logged-out help must list GA cron, beta realtime and dlq, and hide preview email:\n%s", help)
	}
	if code, _, stderr := runCLI(t, "email", "--help"); code == 0 || !strings.Contains(stderr, `unknown command "email"`) {
		t.Fatalf("email --help = %d %q, want unknown command", code, stderr)
	}
	if _, script, _ := runCLI(t, "completion", "bash"); strings.Contains(script, emailBlock) {
		t.Fatal("bash completion offers the hidden email command")
	}
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
	if _, script, _ := runCLI(t, "completion", "bash"); !strings.Contains(script, emailBlock) {
		t.Fatal("bash completion must offer email once every capability is released")
	}
	clearCapabilityReleaseAll(t)
	// The public reference documents GA and beta commands only (CLI audit
	// 2026-11-04), whatever the account or the release-all switch shows.
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
	if _, reference, _ := runCLI(t, "man", "--markdown"); strings.Contains(reference, "\n## email\n") || !strings.Contains(reference, "\n## cron\n") || !strings.Contains(reference, "\n## realtime\n") {
		t.Fatal("the generated reference must document GA cron and beta realtime and leave out preview email")
	}
}

// capabilitiesAPI answers GET /v1/capabilities with hidden, and every other
// request with an empty list.
type capabilitiesAPI struct {
	mu     sync.Mutex
	hidden []string
	reads  atomic.Int32
}

func (a *capabilitiesAPI) setHidden(hidden ...string) {
	a.mu.Lock()
	a.hidden = hidden
	a.mu.Unlock()
}

func (a *capabilitiesAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path != "/v1/capabilities" {
		_, _ = w.Write([]byte("[]"))
		return
	}
	a.reads.Add(1)
	a.mu.Lock()
	hidden := a.hidden
	a.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"registry_version": 1, "plan": "pro", "capabilities": []any{}, "hidden_capabilities": hidden})
}

func TestAccountViewHidesCommandsAndRereadsBeforeRefusing(t *testing.T) {
	api := &capabilitiesAPI{}
	server := httptest.NewServer(api)
	defer server.Close()
	clearCapabilityReleaseAll(t)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("FAAS_COMPLETION_CACHE_PATH", filepath.Join(t.TempDir(), "cache.json"))
	api.setHidden("crons", "object-lifecycle")

	_, help, _ := runCLI(t, "help", "--all")
	if listsCommand(help, "cron") || !listsCommand(help, "realtime") {
		t.Fatalf("account help must follow the server, not tier defaults:\n%s", help)
	}
	if got := api.reads.Load(); got != 1 {
		t.Fatalf("capability reads = %d, want 1", got)
	}
	if _, _, _ = runCLI(t, "help", "--all"); api.reads.Load() != 1 {
		t.Fatal("a fresh cached view must not be read again")
	}
	if code, _, stderr := runCLI(t, "bucket", "lifecycle", "--help"); code == 0 || !strings.Contains(stderr, `unknown command "bucket lifecycle"`) {
		t.Fatalf("hidden verb help = %d %q, want unknown command", code, stderr)
	}

	code, _, stderr := runCLI(t, "crons", "list", "my-app")
	if code == 0 || !strings.Contains(stderr, `unknown command "crons list"`) {
		t.Fatalf("hidden command = %d %q, want unknown command", code, stderr)
	}
	if got := api.reads.Load(); got != 2 {
		t.Fatalf("capability reads = %d, want a fresh read before refusing", got)
	}

	api.setHidden()
	if _, _, stderr := runCLI(t, "crons", "list", "my-app"); strings.Contains(stderr, "unknown command") {
		t.Fatalf("a capability released since the cached view must run: %q", stderr)
	}
}

func TestLocalCommandsRunWhileTheirCapabilityIsHidden(t *testing.T) {
	api := &capabilitiesAPI{}
	server := httptest.NewServer(api)
	defer server.Close()
	clearCapabilityReleaseAll(t)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("FAAS_COMPLETION_CACHE_PATH", filepath.Join(t.TempDir(), "cache.json"))
	api.setHidden("data-api")
	if _, help, _ := runCLI(t, "help", "--all"); listsCommand(help, "data-api") {
		t.Fatal("a hidden capability stays out of help")
	}
	// The local development server never calls the platform.
	if _, _, stderr := runCLI(t, "data-api", "dev", "--no-such-flag"); strings.Contains(stderr, "unknown command") {
		t.Fatalf("data-api dev was refused: %q", stderr)
	}
	if code, _, stderr := runCLI(t, "data-api", "types", "notes"); code == 0 || !strings.Contains(stderr, `unknown command "data-api types"`) {
		t.Fatalf("a platform command of a hidden capability = %d %q, want unknown command", code, stderr)
	}
}

// The debugger preview still controls exact request commands. Status and
// scoped incident capture are discoverable with app health.
func TestHiddenDebuggerSubcommandsLeaveDebugUsage(t *testing.T) {
	api := &capabilitiesAPI{}
	server := httptest.NewServer(api)
	defer server.Close()
	clearCapabilityReleaseAll(t)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("FAAS_COMPLETION_CACHE_PATH", filepath.Join(t.TempDir(), "cache.json"))
	api.setHidden("production-debugger", "signed-deploys")

	usage := debugUsageOutput(t, "debug")
	if !strings.Contains(usage, "usage: gregale debug <status|start|incidents|coverage|dependencies|running|regressions|bundle|verify|continue|investigate|handoff|evidence>") {
		t.Fatalf("debug usage with the debugger hidden = %q", usage)
	}
	help := debugUsageOutput(t, "debug", "--help")
	if strings.Contains(help, "\n  requests ") || strings.Contains(help, "\n  compare ") ||
		!strings.Contains(help, "  coverage ") || !strings.Contains(help, "  investigate ") {
		t.Fatalf("debug --help with the debugger hidden:\n%s", help)
	}
	if code, _, stderr := runCLI(t, "debug", "requests", "list", "my-app"); code == 0 || !strings.Contains(stderr, `unknown command "debug requests list"`) {
		t.Fatalf("hidden debug requests = %d %q, want unknown command", code, stderr)
	}
	if code, _, stderr := runCLI(t, "debug", "bundle", "my-app", "sample"); code == 0 || !strings.Contains(stderr, `unknown command "debug bundle"`) {
		t.Fatalf("hidden exact-request bundle = %d %q, want unknown command", code, stderr)
	}
	if code, _, stderr := runCLI(t, "app", "my-app", "security"); code == 0 || !strings.Contains(stderr, `unknown command "app security"`) {
		t.Fatalf("hidden app security = %d %q, want unknown command", code, stderr)
	}
	if hint := debugUsageOutput(t, "invocations", "list", "--app", "my-app"); strings.Contains(hint, "debug requests") || !strings.Contains(hint, "gregale logs <slug> --source http") {
		t.Fatalf("invocations --app hint names a hidden command: %q", hint)
	}
	// Verb lists after a mistyped verb follow the same view.
	if choices := debugUsageOutput(t, "app", "my-app", "idle"); strings.Contains(choices, "security") || !strings.Contains(choices, "health") {
		t.Fatalf("app verb list names a hidden subcommand: %q", choices)
	}
	if typo := debugUsageOutput(t, "debug", "requsts"); strings.Contains(typo, `"requests"`) {
		t.Fatalf("a typo must not suggest a hidden subcommand: %q", typo)
	}

	api.setHidden()
	t.Setenv("FAAS_COMPLETION_CACHE_PATH", filepath.Join(t.TempDir(), "cache2.json"))
	if usage := debugUsageOutput(t, "debug"); !strings.Contains(usage, "usage: gregale debug <command>") ||
		!strings.Contains(usage, "All options: gregale debug --help") {
		t.Fatalf("debug usage with every capability shown = %q", usage)
	}
	help = debugUsageOutput(t, "debug", "--help")
	for _, exposed := range []string{"requests", "compare", "bundle", "evidence"} {
		if !strings.Contains(help, "\n  "+exposed+" ") {
			t.Fatalf("debug --help with every capability shown is missing %q:\n%s", exposed, help)
		}
	}
}

// metrics --services reaches the service map, an internal preview: with it
// hidden for the account, help leaves the flag out and the CLI answers it
// like an unknown flag instead of "no such API route".
func TestMetricsServicesFollowsServiceMapVisibility(t *testing.T) {
	api := &capabilitiesAPI{}
	server := httptest.NewServer(api)
	defer server.Close()
	clearCapabilityReleaseAll(t)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("FAAS_COMPLETION_CACHE_PATH", filepath.Join(t.TempDir(), "cache.json"))
	api.setHidden("service-map")
	_, _, _ = runCLI(t, "help", "--all") // caches the account view

	if _, help, _ := runCLI(t, "metrics", "--help"); strings.Contains(help, "--services") {
		t.Fatalf("metrics help lists --services with the service map hidden:\n%s", help)
	}
	if code, _, stderr := runCLI(t, "metrics", "--services"); code == 0 || !strings.Contains(stderr, "unknown flag --services") {
		t.Fatalf("metrics --services with the service map hidden = %d %q, want unknown flag", code, stderr)
	}
}

// debugUsageOutput runs the CLI with the process streams swapped, because
// cmdDebug prints its usage straight to os.Stderr.
func debugUsageOutput(t *testing.T, args ...string) string {
	t.Helper()
	stdout, stderr, restore := main.SwapIO(t)
	defer restore()
	main.Run(args)
	return stdout.String() + stderr()
}

// The deadline alerts of the delivery-health watch read delivery-control
// routes, which stay preview while event subscriptions are beta. Without the
// capability the evidence would stay unknown and the watch would never warn.
func TestDeliveryHealthDeadlineFlagsFollowDeliveryControls(t *testing.T) {
	clearCapabilityReleaseAll(t)
	api := &capabilitiesAPI{}
	server := httptest.NewServer(api)
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("FAAS_COMPLETION_CACHE_PATH", filepath.Join(t.TempDir(), "cache.json"))
	api.setHidden("event-delivery-controls")
	_, _, _ = runCLI(t, "help", "--all") // caches the account view

	args := []string{"events", "subscription-delivery-health"}
	code, _, stderr := runCLI(t, append(args, "demo", "11111111-1111-4111-8111-111111111111", "--watch", "--deadline-window", "10m", "--deadline-expired-threshold", "1")...)
	if code == 0 || !strings.Contains(stderr, "unknown flag --deadline-window") {
		t.Errorf("deadline watch with delivery controls hidden = %d %q, want unknown flag --deadline-window", code, stderr)
	}
	if _, help, _ := runCLI(t, append(args, "--help")...); strings.Contains(help, "--deadline-") || !strings.Contains(help, "--watch") {
		t.Errorf("help must keep --watch and leave out the deadline flags:\n%s", help)
	}
}

// Prod hunt r164: `release rollback status --operation` follows an ordinary
// rollback but was refused with the database switch form.
func TestRollbackStatusRunsWithoutDatabaseRollbacks(t *testing.T) {
	api := &capabilitiesAPI{}
	server := httptest.NewServer(api)
	defer server.Close()
	clearCapabilityReleaseAll(t)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("FAAS_COMPLETION_CACHE_PATH", filepath.Join(t.TempDir(), "cache.json"))
	api.setHidden("database-rollbacks")
	// A run is refused only on a cached account view; help reads it.
	runCLI(t, "help", "--all")
	const id = "6f1c2b0e-7d2a-4f7e-9a51-3c8d2f0b9e41"
	if _, _, stderr := runCLI(t, "release", "rollback", "status", "my-api", "--operation", id); strings.Contains(stderr, "unknown command") {
		t.Fatalf("--operation was refused: %q", stderr)
	}
	if code, _, stderr := runCLI(t, "release", "rollback", "status", "my-api", id); code == 0 || !strings.Contains(stderr, "unknown command") {
		t.Fatalf("switch form = %d %q, want unknown command", code, stderr)
	}
}

// Prod hunt r206: a bad download printed the usage of upload.
func TestBucketTransferUsageNamesItsOwnVerb(t *testing.T) {
	for verb, other := range map[string]string{"upload": "download", "download": "upload"} {
		if code, _, stderr := runCLI(t, "bucket", verb, "my-api"); code == 0 || !strings.Contains(stderr, "gregale bucket "+verb+" <app>") || strings.Contains(stderr, "gregale bucket "+other+" <app>") {
			t.Errorf("bucket %s = %d %q", verb, code, stderr)
		}
	}
}
