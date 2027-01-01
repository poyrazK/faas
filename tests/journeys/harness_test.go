// Package journeys is the black-box customer journey suite: it drives a
// deployed Gregale only through the public API, the public app URLs and
// the released `gregale` CLI, the way a customer does. It never touches
// Postgres, KVM or a daemon, so it runs from a laptop, CI or an agent
// session in minutes. See tests/journeys/README.md and
// scripts/e2e-journeys.sh.
package journeys

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	tierSmoke = "smoke"
	tierFull  = "full"

	// slugPrefix marks every app the suite creates. The sweeper deletes
	// only slugs that parse as e2ej-<run>-<name>, so it can run against
	// an account that also holds hand-made apps.
	slugPrefix  = "e2ej-"
	maxSlugLen  = 32
	deployLimit = 20 * time.Minute
)

// target is the deployed Gregale the journeys run against.
type target struct {
	fastAPIRelease  *fastAPIReleaseFixture
	api             string
	appsDomain      string
	token           string
	useLogin        bool // no token: let the CLI use its own `gregale login`
	cli             string
	runID           string
	tier            string
	keep            bool
	home            string // isolated HOME and working directory for the CLI
	mcpHostedTools  bool   // select hosted source publication in the preview journey
	mcpPrivateTools bool   // opt-in credential-bound private invocation acceptance
	mcpTools        bool   // explicit opt-in to the preview published-tool lifecycle
	mcpURL          string // hosted bridge; defaults to the target API's /mcp
	sensitiveMu     sync.RWMutex
	sensitive       []string // synthetic journey credentials; never included in reports
	// session carries the signed-in dashboard session for owner-only steps.
	session string
	// otherToken is an API key of a second account (GREGALE_E2E_OTHER_TOKEN),
	// for journeys about names another owner holds.
	otherToken string
	// blockedName is an exact entry of the target's app_name_blocklist
	// (GREGALE_E2E_BLOCKED_NAME) that no other entry's pattern extends.
	blockedName string

	preflightOnce sync.Once
	preflightErr  error
	deploySlots   chan struct{} // bounds concurrent deploys (GREGALE_E2E_MAX_DEPLOYS)
	maxApps       int           // GREGALE_E2E_MAX_APPS; 0 sizes appSlots from account headroom
	appSlots      *appSlots     // bounds apps held at once; made by the preflight

	// firstBuild holds one sync.Once per probe version (see deployVersion).
	firstBuildMu sync.Mutex
	firstBuild   map[string]*sync.Once

	// The shared probe is one v1 probe app that read-only journeys share.
	sharedOnce     sync.Once
	sharedSlug     string
	sharedBase     string
	sharedDeployID string
	sharedErr      error
}

// tgt is nil when GREGALE_E2E_API is unset; every journey then skips, so
// `go test ./...` stays green on machines with no target.
var tgt *target

func TestMain(m *testing.M) {
	t, err := loadTarget(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "journeys:", err)
		os.Exit(2)
	}
	tgt = t
	if tgt != nil {
		home, err := os.MkdirTemp("", "gregale-journeys-home-")
		if err != nil {
			fmt.Fprintln(os.Stderr, "journeys:", err)
			os.Exit(2)
		}
		tgt.home = home
		fmt.Fprintf(os.Stderr, "journeys: target=%s apps=%s run=%s tier=%s cli=%s\n",
			tgt.api, tgt.appsDomain, tgt.runID, tgt.tier, tgt.cli)
		if hours := os.Getenv("GREGALE_E2E_SWEEP_HOURS"); hours != "" && tgt.hasAuth() {
			if err := tgt.sweep(hours); err != nil {
				fmt.Fprintln(os.Stderr, "journeys: sweep:", err)
			}
		}
	}
	code := m.Run()
	if tgt != nil {
		tgt.deleteShared()
		_ = os.RemoveAll(tgt.home)
	}
	os.Exit(code)
}

func loadTarget(getenv func(string) string) (*target, error) {
	api := strings.TrimRight(getenv("GREGALE_E2E_API"), "/")
	if api == "" {
		if getenv("GREGALE_E2E_FASTAPI_RELEASE_REPO") != "" {
			return nil, fmt.Errorf("the hosted FastAPI journey requires GREGALE_E2E_API")
		}
		if getenv("GREGALE_E2E_MCP_TOOL_LIFECYCLE") == "1" || getenv("GREGALE_E2E_MCP_HOSTED_TOOL_LIFECYCLE") == "1" || getenv("GREGALE_E2E_MCP_PRIVATE_TOOL_LIFECYCLE") == "1" {
			return nil, fmt.Errorf("the preview MCP tool journey requires an explicit GREGALE_E2E_API target")
		}
		return nil, nil
	}
	u, err := url.Parse(api)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("GREGALE_E2E_API %q is not an http(s) origin", api)
	}
	t := &target{
		api:         api,
		appsDomain:  getenv("GREGALE_E2E_APPS_DOMAIN"),
		token:       getenv("GREGALE_E2E_TOKEN"),
		useLogin:    getenv("GREGALE_E2E_AUTH") == "cli-login",
		session:     getenv("GREGALE_E2E_SESSION"),
		otherToken:  getenv("GREGALE_E2E_OTHER_TOKEN"),
		blockedName: getenv("GREGALE_E2E_BLOCKED_NAME"),
		cli:         getenv("GREGALE_E2E_CLI"),
		runID:       getenv("GREGALE_E2E_RUN_ID"),
		tier:        getenv("GREGALE_E2E_TIER"),
		keep:        getenv("GREGALE_E2E_KEEP") == "1",
	}
	if t.appsDomain == "" {
		t.appsDomain = strings.TrimPrefix(u.Hostname(), "api.")
	}
	if t.useLogin && t.token != "" {
		return nil, fmt.Errorf("GREGALE_E2E_AUTH=cli-login and GREGALE_E2E_TOKEN are mutually exclusive")
	}
	if t.otherToken != "" {
		if t.otherToken == t.token {
			return nil, fmt.Errorf("GREGALE_E2E_OTHER_TOKEN must belong to a second account, not repeat GREGALE_E2E_TOKEN")
		}
		t.sensitive = append(t.sensitive, t.otherToken)
	}
	if t.cli == "" {
		t.cli = "gregale"
	}
	if t.tier == "" {
		t.tier = tierSmoke
	}
	if t.tier != tierSmoke && t.tier != tierFull {
		return nil, fmt.Errorf("GREGALE_E2E_TIER %q: want %s or %s", t.tier, tierSmoke, tierFull)
	}
	if err := loadMCPToolJourney(t, getenv); err != nil {
		return nil, err
	}
	if err := loadFastAPIReleaseFixture(t, getenv); err != nil {
		return nil, err
	}
	if t.runID == "" {
		t.runID = newRunID(time.Now())
	}
	// Four at once: unchanged sources hit the build cache and skip the
	// builder VM, so the 20 GiB builder drive no longer bounds them.
	maxDeploys, err := positiveEnv(getenv, "GREGALE_E2E_MAX_DEPLOYS", 4)
	if err != nil {
		return nil, err
	}
	t.deploySlots = make(chan struct{}, maxDeploys)
	if t.maxApps, err = positiveEnv(getenv, "GREGALE_E2E_MAX_APPS", 0); err != nil {
		return nil, err
	}
	if _, ok := runTime(t.runID); !ok {
		return nil, fmt.Errorf("GREGALE_E2E_RUN_ID %q: want 5 base36 minute digits plus one random character", t.runID)
	}
	return t, nil
}

func positiveEnv(getenv func(string) string, key string, def int) (int, error) {
	v := getenv(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s %q: want a positive integer", key, v)
	}
	return n, nil
}

// newRunID encodes the start minute so the sweeper can age apps without a
// created_at field: five base36 digits of Unix minutes plus one random
// character to separate runs started in the same minute.
func newRunID(now time.Time) string {
	minutes := strconv.FormatInt(now.Unix()/60, 36)
	for len(minutes) < 5 {
		minutes = "0" + minutes
	}
	n, err := rand.Int(rand.Reader, big.NewInt(36))
	if err != nil {
		n = big.NewInt(0)
	}
	return minutes + strconv.FormatInt(n.Int64(), 36)
}

func runTime(runID string) (time.Time, bool) {
	if len(runID) != 6 || strings.ToLower(runID) != runID {
		return time.Time{}, false
	}
	minutes, err := strconv.ParseInt(runID[:5], 36, 64)
	if err != nil {
		return time.Time{}, false
	}
	if _, err := strconv.ParseInt(runID[5:], 36, 64); err != nil {
		return time.Time{}, false
	}
	return time.Unix(minutes*60, 0).UTC(), true
}

var journeySlugRe = regexp.MustCompile(`^e2ej-([0-9a-z]{6})-[a-z0-9]+(-[a-z0-9]+)*$`)

// slugRun returns the run id of a slug the suite created.
func slugRun(slug string) (string, bool) {
	m := journeySlugRe.FindStringSubmatch(slug)
	if m == nil {
		return "", false
	}
	if _, ok := runTime(m[1]); !ok {
		return "", false
	}
	return m[1], true
}

func (tg *target) slug(name string) string {
	s := slugPrefix + tg.runID + "-" + name
	if len(s) > maxSlugLen || !journeySlugRe.MatchString(s) {
		panic(fmt.Sprintf("journey app name %q makes invalid slug %q", name, s))
	}
	return s
}

// needs skips a journey the configured target cannot run.
func needs(t *testing.T, tier string, auth bool) *target {
	t.Helper()
	if tgt == nil {
		t.Skip("no target: set GREGALE_E2E_API (see tests/journeys/README.md)")
	}
	if tier == tierFull && tgt.tier != tierFull {
		t.Skip("full tier only: set GREGALE_E2E_TIER=full")
	}
	if auth && !tgt.hasAuth() {
		t.Skip("needs an account: set GREGALE_E2E_TOKEN or GREGALE_E2E_AUTH=cli-login")
	}
	return tgt
}

// --- CLI ---------------------------------------------------------------

type cliResult struct {
	args    []string
	stdout  []byte
	stderr  []byte
	exit    int
	elapsed time.Duration
}

// problem is the RFC 7807 body the CLI prints to stderr in JSON mode.
func (r cliResult) problem() string {
	var p struct {
		Title, Code, Detail string
	}
	if json.Unmarshal(bytes.TrimSpace(r.stderr), &p) == nil && (p.Code != "" || p.Detail != "") {
		return fmt.Sprintf("%s (%s): %s", p.Title, p.Code, p.Detail)
	}
	return tail(string(r.stderr), 2000)
}

func (tg *target) hasAuth() bool { return tg.token != "" || tg.useLogin }

// cliEnv isolates the CLI from the operator's machine: with an explicit
// token it gets a private HOME, so no local login, config or linked project
// leaks in. In cli-login mode with no explicit token it keeps the real HOME
// so the CLI finds its own stored login (the macOS keychain); the working
// directory is still a private one.
func (tg *target) cliEnv(token string) []string {
	ownLogin := tg.useLogin && token == ""
	env := make([]string, 0, len(os.Environ())+8)
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "FAAS_") || strings.HasPrefix(k, "GREGALE_") {
			continue
		}
		if !ownLogin && (k == "HOME" || k == "XDG_CONFIG_HOME") {
			continue
		}
		env = append(env, kv)
	}
	if !ownLogin {
		env = append(env,
			"HOME="+tg.home,
			"XDG_CONFIG_HOME="+filepath.Join(tg.home, ".config"),
			"FAAS_TOKEN="+token,
		)
	}
	return append(env,
		"FAAS_API="+tg.api,
		"FAAS_APPS_DOMAIN="+tg.appsDomain,
		"FAAS_JSON=1",
	)
}

// cliHome is the home directory the CLI has under cliEnv(token): with its own
// login it is this computer user's, where that login is.
func (tg *target) cliHome(token string) (string, error) {
	if tg.useLogin && token == "" {
		return os.UserHomeDir()
	}
	return tg.home, nil
}

// run executes the CLI with the target's token. It never fails the test;
// see ok for the asserting form. An idempotent command that fails before
// reaching the API (DNS, timeout: problem code transport_error) is retried
// twice and logged as a warning, so a laptop network blip is not reported
// as a platform failure while a slow API stays visible.
func (tg *target) run(t *testing.T, timeout time.Duration, args ...string) cliResult {
	t.Helper()
	res := tg.exec(t, tg.token, tg.home, timeout, args...)
	for attempt, backoff := range []time.Duration{5 * time.Second, 15 * time.Second} {
		if res.exit == 0 || res.problemCode() != "transport_error" || !idempotentCommand(args) {
			break
		}
		t.Logf("warning: gregale %s could not reach the API (%s); retry %d in %s",
			strings.Join(args, " "), res.problem(), attempt+1, backoff)
		time.Sleep(backoff)
		res = tg.exec(t, tg.token, tg.home, timeout, args...)
	}
	return res
}

// idempotentCommand reports whether repeating a CLI command cannot change
// the outcome: reads, deletes, and settings that set an absolute value.
// Deploys, rollbacks, key and cron creation and manual cron fires are not.
func idempotentCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	sub := ""
	if len(args) > 1 {
		sub = args[1]
	}
	switch args[0] {
	case "logs", "metric", "whoami", "audit", "status":
		return true
	case "app":
		return sub != "restore"
	case "release":
		return sub == "list" || sub == "get" || sub == "logs" || sub == "stages"
	case "feature":
		return sub == "list"
	case "billing":
		return sub == "usage" || sub == "invoices"
	case "env":
		// set, unset and push write absolute values; a repeat at most
		// restarts the app again.
		return sub == "list" || sub == "set" || sub == "unset" ||
			sub == "history" || sub == "diff" || sub == "pull" || sub == "push"
	case "cron":
		// label set and unset write absolute values (ADR-20261031100025).
		return sub == "delete" || sub == "runs" || sub == "list" || sub == "label"
	case "job":
		return sub == "delete" || sub == "info" || sub == "list" || sub == "label"
	case "domain":
		return sub == "list"
	case "key":
		return sub == "delete" || sub == "list"
	case "bucket":
		return sub == "list" || sub == "delete"
	case "add":
		// add bucket reuses the bucket and binding an attempt left behind.
		return sub == "bucket"
	case "postgres":
		return sub == "list" || sub == "get" || sub == "capabilities" || sub == "usage"
	case "event":
		// A publish with an explicit --id names one identity: repeating it
		// answers the original receipt.
		return sub == "get" || sub == "subscription" || (sub == "publish" && slices.Contains(args, "--id"))
	case "dlq":
		return sub == "list"
	}
	return false
}

func (r cliResult) problemCode() string {
	var p struct {
		Code string `json:"code"`
	}
	stderr := bytes.TrimSpace(r.stderr)
	if json.Unmarshal(stderr, &p) == nil {
		return p.Code
	}
	// A deploy prints progress lines before its problem document.
	if json.Unmarshal(stderr[bytes.LastIndexByte(stderr, '\n')+1:], &p) != nil {
		return ""
	}
	return p.Code
}

// runAs runs the CLI with another credential, e.g. a freshly minted key.
func (tg *target) runAs(t *testing.T, token string, timeout time.Duration, args ...string) cliResult {
	t.Helper()
	return tg.exec(t, token, tg.home, timeout, args...)
}

// exec runs the CLI in dir. Deploys get their own directory because the
// CLI scaffolds templates and writes link state relative to it.
func (tg *target) exec(t *testing.T, token, dir string, timeout time.Duration, args ...string) cliResult {
	t.Helper()
	return tg.execIn(t, token, dir, "", timeout, args...)
}

// execStdin runs the CLI with the target's token and stdin, for flags such
// as --password-stdin that keep a secret off the command line.
func (tg *target) execStdin(t *testing.T, stdin string, timeout time.Duration, args ...string) cliResult {
	t.Helper()
	return tg.execIn(t, tg.token, tg.home, stdin, timeout, args...)
}

// runWithEnv runs the CLI with the target's token and extra environment, for
// a journey that turns on a CLI surface still hidden by default (such as
// FAAS_ENVIRONMENT_BRANCHES_ENABLED). cliEnv drops the caller's FAAS_
// variables, so the journey names each one it needs.
func (tg *target) runWithEnv(t *testing.T, extra []string, timeout time.Duration, args ...string) cliResult {
	t.Helper()
	return tg.execInEnv(t, tg.token, tg.home, "", extra, timeout, args...)
}

func (tg *target) execIn(t *testing.T, token, dir, stdin string, timeout time.Duration, args ...string) cliResult {
	t.Helper()
	return tg.execInEnv(t, token, dir, stdin, nil, timeout, args...)
}

func (tg *target) execInEnv(t *testing.T, token, dir, stdin string, extra []string, timeout time.Duration, args ...string) cliResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, tg.cli, append([]string{"--non-interactive"}, args...)...)
	cmd.Env = append(tg.cliEnv(token), extra...)
	cmd.Dir = dir
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	start := time.Now()
	err := cmd.Run()
	res := cliResult{args: args, stdout: stdout.Bytes(), stderr: stderr.Bytes(), elapsed: time.Since(start)}
	var exitErr *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exitErr):
		res.exit = exitErr.ExitCode()
	default:
		res.exit = -1
		res.stderr = append(res.stderr, []byte("\n"+err.Error())...)
	}
	if ctx.Err() != nil {
		res.stderr = append(res.stderr, []byte(fmt.Sprintf("\nkilled after %s timeout", timeout))...)
	}
	t.Logf("$ gregale %s  -> exit %d in %s", strings.Join(args, " "), res.exit, res.elapsed.Round(time.Millisecond))
	return res
}

// ok runs the CLI and fails the test on a non-zero exit.
func (tg *target) ok(t *testing.T, timeout time.Duration, args ...string) cliResult {
	t.Helper()
	res := tg.run(t, timeout, args...)
	if res.exit != 0 {
		t.Fatalf("gregale %s failed (exit %d): %s\nstdout: %s", strings.Join(args, " "), res.exit,
			tg.redact(res.problem()), tg.redact(tail(string(res.stdout), 2000)))
	}
	return res
}

// runWithEnvOK is runWithEnv that fails the test on a non-zero exit.
func (tg *target) runWithEnvOK(t *testing.T, extra []string, timeout time.Duration, args ...string) cliResult {
	t.Helper()
	res := tg.runWithEnv(t, extra, timeout, args...)
	if res.exit != 0 {
		t.Fatalf("gregale %s failed (exit %d): %s\nstdout: %s", strings.Join(args, " "), res.exit,
			tg.redact(res.problem()), tg.redact(tail(string(res.stdout), 2000)))
	}
	return res
}

// objects decodes the CLI's JSON output: one document (scalars print
// indented JSON) or NDJSON (slices print one object per line).
func objects(t *testing.T, out []byte) []map[string]any {
	t.Helper()
	docs, err := decodeObjects(out)
	if err != nil {
		t.Fatalf("decode CLI JSON: %v\noutput: %s", err, tail(string(out), 2000))
	}
	return docs
}

func decodeObjects(out []byte) ([]map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	var docs []map[string]any
	for {
		var doc map[string]any
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return docs, nil
		}
		if err != nil {
			return nil, err
		}
		docs = append(docs, doc)
	}
}

func object(t *testing.T, out []byte) map[string]any {
	t.Helper()
	docs := objects(t, out)
	if len(docs) != 1 {
		t.Fatalf("want one JSON object, got %d\noutput: %s", len(docs), tail(string(out), 2000))
	}
	return docs[0]
}

// field reads a dotted path ("hosting_receipt.smoke.status", "items.0.id").
func field(v any, path string) any {
	for _, part := range strings.Split(path, ".") {
		switch node := v.(type) {
		case map[string]any:
			v = node[part]
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(node) {
				return nil
			}
			v = node[i]
		default:
			return nil
		}
	}
	return v
}

func str(v any, path string) string {
	switch s := field(v, path).(type) {
	case string:
		return s
	case json.Number:
		return s.String()
	case nil:
		return ""
	default:
		return fmt.Sprint(s)
	}
}

func num(v any, path string) float64 {
	switch n := field(v, path).(type) {
	case json.Number:
		f, _ := n.Float64()
		return f
	case float64:
		return n
	default:
		return 0
	}
}

// isZeroNum reports whether path holds the number 0. objects decodes with
// UseNumber, so comparing field() with float64(0) never matched a CLI value
// (journeys 2026-11-16: HostedMCP budget_key failed on monthly_cents 0).
func isZeroNum(v any, path string) bool {
	switch field(v, path).(type) {
	case json.Number, float64:
		return num(v, path) == 0
	}
	return false
}

func compact(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return tail(string(b), 1500)
}

// --- apps --------------------------------------------------------------

// app registers an app slug for deletion when the test ends. With
// GREGALE_E2E_KEEP=1 a failed journey keeps its app for debugging; the
// sweeper removes it later.
//
// Each app holds one of the account's free deployed-app slots until it is
// deleted; a journey waits here when the run already holds them all, so
// parallel journeys fit any account.
func (tg *target) app(t *testing.T, name string) string {
	t.Helper()
	tg.acquireAppSlot(t)
	slug := tg.slug(name)
	t.Cleanup(func() {
		defer tg.appSlots.release(t.Name())
		if tg.keep && t.Failed() {
			t.Logf("keeping %s for debugging (GREGALE_E2E_KEEP=1)", slug)
			return
		}
		res := tg.run(t, 2*time.Minute, "app", "delete", slug, "--yes")
		if res.exit != 0 && tg.deletePreviews(t, slug) {
			res = tg.run(t, 2*time.Minute, "app", "delete", slug, "--yes")
		}
		if res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
			t.Logf("warning: cleanup could not delete %s (%s); the next run's sweeper removes it", slug, res.problem())
		}
	})
	return slug
}

// deletePreviews deletes an app's previews, which keep it from being
// deleted, and reports whether it had any. Every pull request in the fixture
// repository makes one for each app linked to it, so an app also gets the
// previews of other journeys' pull requests.
func (tg *target) deletePreviews(t *testing.T, slug string) bool {
	t.Helper()
	res := tg.run(t, time.Minute, "preview", "list", "--app", slug)
	var previews []struct {
		Slug string `json:"slug"`
	}
	if res.exit != 0 || json.Unmarshal(res.stdout, &previews) != nil {
		return false
	}
	for _, preview := range previews {
		tg.run(t, 2*time.Minute, "preview", "delete", preview.Slug)
	}
	return len(previews) > 0
}

// requirePreflight sizes the app slots once per run and fails t when the
// account cannot hold a test app.
func (tg *target) requirePreflight(t *testing.T) {
	t.Helper()
	tg.preflightOnce.Do(func() {
		if os.Getenv("GREGALE_E2E_SKIP_PREFLIGHT") == "1" {
			tg.appSlots = newAppSlots(max(tg.maxApps, 8))
			return
		}
		tg.preflightErr = tg.preflight()
	})
	if tg.preflightErr != nil {
		t.Fatalf("preflight: %v", tg.preflightErr)
	}
}

func (tg *target) acquireAppSlot(t *testing.T) {
	t.Helper()
	tg.requirePreflight(t)
	start := time.Now()
	if err := tg.appSlots.acquire(t.Name()); err != nil {
		t.Fatal(err)
	}
	if waited := time.Since(start); waited > time.Second {
		t.Logf("waited %s for a free app slot", waited.Round(time.Second))
	}
}

// sharedProbe returns the run's shared v1 probe app, deploying it on first
// use. Journeys that use it may request it and read its logs, metrics and
// crons, but must not change its configuration, version or lifecycle. The
// one exception is variables in a non-production scope named for the run
// (tg.slug), which the journey removes in its cleanup (TestEnvExec):
// production configuration, and so every other journey's view, is unchanged.
func (tg *target) sharedProbe(t *testing.T) (slug, base string) {
	t.Helper()
	tg.requirePreflight(t)
	if err := tg.appSlots.acquireShared(t.Name()); err != nil {
		t.Fatalf("the shared probe app: %v", err)
	}
	tg.sharedOnce.Do(func() {
		// Set before deploying: a deploy failure exits this goroutine
		// (t.Fatal) and later callers must still see an error.
		tg.sharedErr = fmt.Errorf("the shared probe app failed to deploy in %s", t.Name())
		tg.sharedSlug = tg.slug("shared")
		receipt := tg.deployVersion(t, tg.sharedSlug, "v1")
		tg.sharedBase = strings.TrimRight(str(receipt, "app_url"), "/")
		if tg.sharedBase == "" {
			tg.sharedBase = tg.appURL(tg.sharedSlug)
		}
		tg.sharedDeployID = str(receipt, "id")
		tg.logDeployStages(t, tg.sharedDeployID)
		tg.sharedErr = nil
	})
	if tg.sharedErr != nil {
		t.Fatal(tg.sharedErr)
	}
	return tg.sharedSlug, tg.sharedBase
}

// deployVersion deploys probe version to slug. The first deploy of each
// version runs alone and the rest wait for it: parallel deploys of a source
// the build cache has not seen would each reserve a 20 GiB builder drive,
// while after one build they are all cache hits that skip the builder VM.
func (tg *target) deployVersion(t *testing.T, slug, version string, extra ...string) map[string]any {
	t.Helper()
	tg.firstBuildMu.Lock()
	if tg.firstBuild == nil {
		tg.firstBuild = map[string]*sync.Once{}
	}
	once := tg.firstBuild[version]
	if once == nil {
		once = &sync.Once{}
		tg.firstBuild[version] = once
	}
	tg.firstBuildMu.Unlock()
	args := append([]string{"--path", probeSource(t, version)}, extra...)
	var receipt map[string]any
	once.Do(func() { receipt = tg.deploy(t, slug, args...) })
	if receipt != nil {
		return receipt
	}
	return tg.deploy(t, slug, args...)
}

// logDeployStages reports how long each stage of a deployment took
// (source download, image build, security scan, snapshot, readiness) as
// metrics, so a slow stage shows in the report and in run-to-run history.
func (tg *target) logDeployStages(t *testing.T, id string) {
	t.Helper()
	res := tg.run(t, time.Minute, "release", "stages", id)
	if res.exit != 0 {
		t.Logf("deploy stages unavailable: %s", res.problem())
		return
	}
	docs, err := decodeObjects(res.stdout)
	if err != nil || len(docs) != 1 {
		return
	}
	history, _ := field(docs[0], "history").([]any)
	if history == nil {
		history, _ = field(docs[0], "stage_state.history").([]any)
	}
	for _, stage := range history {
		if name := str(stage, "name"); name != "" {
			t.Logf("metric deploy_stage_%s_s=%.1f", name, num(stage, "duration_ms")/1000)
		}
	}
}

// deleteShared removes the shared probe once every journey has finished.
func (tg *target) deleteShared() {
	if tg.sharedSlug == "" {
		return
	}
	cmd := exec.Command(tg.cli, "--non-interactive", "app", "delete", tg.sharedSlug, "--yes")
	cmd.Env = tg.cliEnv(tg.token)
	cmd.Dir = tg.home
	if out, err := cmd.CombinedOutput(); err != nil && !strings.Contains(string(out), "not_found") {
		fmt.Fprintf(os.Stderr, "journeys: delete shared probe %s: %v: %s\n", tg.sharedSlug, err, tail(string(out), 300))
	}
}

// deploy runs `gregale deploy --wait` and checks the receipt is live,
// rollout-complete and smoke-verified. An infrastructure-class failure is
// retried once, like deploy/scripts/production-release-acceptance.sh.
func (tg *target) deploy(t *testing.T, slug string, args ...string) map[string]any {
	t.Helper()
	return tg.deployWith(t, slug, true, args...)
}

// deployWith is deploy for workloads with no public HTTP smoke (workers,
// some crons): with smoke false it requires only a live, rollout-complete
// receipt.
func (tg *target) deployWith(t *testing.T, slug string, smoke bool, args ...string) map[string]any {
	t.Helper()
	full := append([]string{"deploy", "--name", slug, "--wait", "--timeout", deployLimit.String(),
		"--yes", "--no-require-authn", "--reason", "e2e-journeys run " + tg.runID}, args...)
	dir := t.TempDir()
	tg.deploySlots <- struct{}{}
	defer func() { <-tg.deploySlots }()
	submitted := time.Now().Add(-time.Minute)
	res := tg.exec(t, tg.token, dir, deployLimit+5*time.Minute, full...)
	if res.exit != 0 && res.problemCode() == "transport_error" {
		// The CLI lost the API mid-deploy; the server may have accepted the
		// deployment anyway. Follow it rather than deploying twice.
		res = tg.followSubmitted(t, slug, submitted, res)
	}
	if reason := retryableAbort(res); reason != "" {
		// Reported, not hidden: the report lists every warning line.
		t.Logf("warning: deploy %s aborted for capacity (%s); retrying once in 60s", slug, reason)
		time.Sleep(60 * time.Second)
		res = tg.exec(t, tg.token, dir, deployLimit+5*time.Minute, full...)
	}
	if res.exit != 0 {
		t.Fatalf("deploy %s failed (exit %d): %s\nreceipt: %s\nlog tail:\n%s", slug, res.exit, res.problem(),
			tail(string(res.stdout), 1500), tg.deployLogTail(t, slug, res.stdout))
	}
	receipt := object(t, res.stdout)
	if slices.Contains(args, "--no-traffic") {
		// A staged release goes live with no production traffic, so there is
		// no rollout to follow and the public URL still serves the old one.
		if str(receipt, "status") != "live" || num(receipt, "traffic_percent") != 0 {
			t.Fatalf("staged deploy %s is not live with 0%% traffic: %s", slug, compact(map[string]any{"id": field(receipt, "id"),
				"status": field(receipt, "status"), "traffic_percent": field(receipt, "traffic_percent")}))
		}
		t.Logf("staged %s as %s in %s", slug, str(receipt, "id"), res.elapsed.Round(time.Second))
		return receipt
	}
	// A redeploy's --wait returns once the candidate is live and verified,
	// while traffic is still shifting; follow the rollout like
	// production-release-acceptance.sh does. The default safe ladder
	// (adaptive: 1/10/50%, up to 2 min each) may hold each stage another
	// 5 min on a low-traffic app (ADR-1446), so allow ~21 min plus margin.
	if str(receipt, "status") == "live" && str(receipt, "rollout_state") == "rolling_out" {
		waited := tg.ok(t, 27*time.Minute, "release", "wait", str(receipt, "id"),
			"--rollout", "--timeout", "25m")
		final := object(t, waited.stdout)
		receipt["rollout_state"] = field(final, "rollout_state")
		receipt["status"] = field(final, "status")
	}
	if smoke && field(receipt, "hosting_receipt") == nil && str(receipt, "id") != "" {
		// deploy --wait reads the hosting receipt best-effort, within 3 s
		// (cmd/gregale deploymentWithReceipt), and prints the deployment
		// without it when that read is slow; read the durable row again.
		got := object(t, tg.ok(t, time.Minute, "release", "get", str(receipt, "id"), "--json").stdout)
		if hr := field(got, "hosting_receipt"); hr != nil {
			receipt["hosting_receipt"] = hr
		}
	}
	if str(receipt, "status") != "live" || str(receipt, "rollout_state") != "complete" ||
		(smoke && str(receipt, "hosting_receipt.smoke.status") != "verified") {
		t.Fatalf("deploy %s receipt is not live, rollout-complete and smoke-verified: %s", slug,
			compact(map[string]any{"id": field(receipt, "id"), "status": field(receipt, "status"),
				"rollout_state": field(receipt, "rollout_state"), "smoke": field(receipt, "hosting_receipt.smoke")}))
	}
	t.Logf("deployed %s as %s in %s", slug, str(receipt, "id"), res.elapsed.Round(time.Second))
	return receipt
}

// followSubmitted handles a deploy whose CLI call lost the API: if the app
// has a deployment created since the call started, it waits for that one
// (its receipt replaces the lost one); otherwise it reports the original
// failure so the caller fails clearly.
func (tg *target) followSubmitted(t *testing.T, slug string, since time.Time, lost cliResult) cliResult {
	t.Helper()
	t.Logf("warning: deploy %s lost the API (%s); looking for the submitted deployment", slug, lost.problem())
	list := tg.run(t, time.Minute, "release", "list", "--app", slug, "--limit", "1")
	if list.exit != 0 {
		return lost
	}
	docs, err := decodeObjects(list.stdout)
	if err != nil || len(docs) == 0 {
		return lost
	}
	latest := field(docs[0], "items.0")
	created, err := time.Parse(time.RFC3339, str(latest, "created_at"))
	if latest == nil || err != nil || created.Before(since) {
		return lost
	}
	id := str(latest, "id")
	t.Logf("following deployment %s submitted at %s", id, created.Format(time.RFC3339))
	return tg.run(t, deployLimit+5*time.Minute, "release", "wait", id, "--rollout", "--timeout", deployLimit.String())
}

// retryableAbort names a failed deploy's platform-capacity cause: an
// infrastructure-class failure, a node at its RAM admission ceiling, or a
// builder short of drive space. A broken app or release fails at once.
func retryableAbort(res cliResult) string {
	if res.exit == 0 {
		return ""
	}
	docs, err := decodeObjects(res.stdout)
	if err != nil || len(docs) == 0 {
		return ""
	}
	if str(docs[0], "failure_class") == "infra" {
		return "failure_class=infra"
	}
	reason := str(docs[0], "rollout_aborted_reason")
	for _, capacity := range []string{"capacity_unavailable", "insufficient host free space", "cold_boot_timeout"} {
		if strings.Contains(reason, capacity) {
			return reason
		}
	}
	return ""
}

func (tg *target) deployLogTail(t *testing.T, slug string, receipt []byte) string {
	t.Helper()
	docs, err := decodeObjects(receipt)
	if err != nil || len(docs) == 0 || str(docs[0], "id") == "" {
		return "(no deployment id in the receipt)"
	}
	// Build and deploy log; `logs --deployment` reads runtime logs only.
	res := tg.run(t, time.Minute, "release", "logs", str(docs[0], "id"), "--limit", "60")
	return tail(string(res.stdout)+string(res.stderr), 4000)
}

func (tg *target) appURL(slug string) string {
	return "https://" + slug + "." + tg.appsDomain
}

// probeSource copies the probe app into a fresh directory with version
// baked in, so `GET /` proves which revision is serving.
func probeSource(t *testing.T, version string) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join("testdata", "probe-node")
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatalf("read probe source: %v", err)
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatalf("read probe source: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, e.Name()), b, 0o644); err != nil {
			t.Fatalf("write probe source: %v", err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "version.txt"), []byte(version+"\n"), 0o644); err != nil {
		t.Fatalf("write probe version: %v", err)
	}
	return dir
}

// --- API-only capabilities -------------------------------------------

// scopedKey mints an API key for capabilities the CLI does not expose,
// labelled e2ej-<run>-<name> and revoked when the journey ends.
func (tg *target) scopedKey(t *testing.T, name string, scopes ...string) string {
	t.Helper()
	key, _ := tg.scopedKeyWithID(t, t, name, scopes...)
	return key
}

// scopedKeyWithID is scopedKey that also returns the key's id. The key is
// revoked when owner ends: a story step that mints a key later steps use
// passes the journey's top-level test.
func (tg *target) scopedKeyWithID(t, owner *testing.T, name string, scopes ...string) (key, id string) {
	t.Helper()
	args := []string{"keys", "add", tg.slug(name)}
	if len(scopes) > 0 {
		args = append(args, "--scopes", strings.Join(scopes, ","))
	}
	res := tg.ok(t, time.Minute, args...)
	key = apiKeyRe.FindString(string(res.stdout))
	id = str(object(t, res.stdout), "id")
	if key == "" || id == "" {
		t.Fatalf("key create printed no key or id")
	}
	owner.Cleanup(func() { tg.run(owner, time.Minute, "key", "delete", id) })
	return key, id
}

// apiCall sends one request to the public API with a bearer key.
func (tg *target) apiCall(method, path string, body any, key string) httpResult {
	return tg.apiCallWithHeaders(method, path, body, key, nil)
}

// apiCallWithHeaders is apiCall with more request headers.
func (tg *target) apiCallWithHeaders(method, path string, body any, key string, headers map[string]string) httpResult {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return httpResult{err: err}
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, tg.api+path, reader)
	if err != nil {
		return httpResult{err: err}
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("User-Agent", "gregale-e2e-journeys")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	start := time.Now()
	resp, err := httpClient.Do(req)
	if err != nil {
		return httpResult{err: err, elapsed: time.Since(start)}
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return httpResult{status: resp.StatusCode, header: resp.Header, body: b, elapsed: time.Since(start), err: err}
}

// --- source variants -------------------------------------------------

// probeVariant is probeSource plus extra files (a Dockerfile, a
// gregale.yaml), so a variant has its own fixed source digest.
func probeVariant(t *testing.T, version string, extra map[string]string) string {
	t.Helper()
	dir := probeSource(t, version)
	for name, content := range extra {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return dir
}

// tarball packs dir into a gzipped tar with fixed metadata, so the same
// files always give the same archive digest (and a build-cache hit).
func tarball(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	out := filepath.Join(t.TempDir(), "source.tar.gz")
	f, err := os.Create(out)
	if err != nil {
		t.Fatalf("create tarball: %v", err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, name := range names {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		hdr := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(b)), ModTime: time.Unix(0, 0), Format: tar.FormatPAX}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar header: %v", err)
		}
		if _, err := tw.Write(b); err != nil {
			t.Fatalf("tar write: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close tarball: %v", err)
	}
	return out
}

// --- HTTP --------------------------------------------------------------

type httpResult struct {
	status  int
	header  http.Header
	body    []byte
	elapsed time.Duration
	err     error
}

func (r httpResult) String() string {
	if r.err != nil {
		return "error: " + r.err.Error()
	}
	body := tail(string(r.body), 500)
	if strings.HasPrefix(r.header.Get("Content-Type"), "text/html") {
		body = "HTML page"
		if m := htmlTitleRe.FindSubmatch(r.body); m != nil {
			body += " titled " + strconv.Quote(strings.TrimSpace(string(m[1])))
		}
	}
	return fmt.Sprintf("HTTP %d in %s: %s", r.status, r.elapsed.Round(time.Millisecond), body)
}

var htmlTitleRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

var httpClient = &http.Client{
	Timeout: 60 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func fetch(method, rawURL string, header map[string]string) httpResult {
	return send(method, rawURL, header, nil)
}

// send is fetch with a request body; a nil body sends none.
func send(method, rawURL string, header map[string]string, body []byte) httpResult {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, rawURL, reader)
	if err != nil {
		return httpResult{err: err}
	}
	req.Header.Set("User-Agent", "gregale-e2e-journeys")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	start := time.Now()
	resp, err := httpClient.Do(req)
	if err != nil {
		return httpResult{err: err, elapsed: time.Since(start)}
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return httpResult{status: resp.StatusCode, header: resp.Header, body: got, elapsed: time.Since(start), err: err}
}

func get(rawURL string) httpResult { return fetch(http.MethodGet, rawURL, nil) }

// eventually polls check until it reports done or the timeout passes, and
// fails with the last observation.
func eventually(t *testing.T, what string, timeout, every time.Duration, check func() (bool, string)) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	start := time.Now()
	last := ""
	for {
		done, observed := check()
		if done {
			t.Logf("%s after %s", what, time.Since(start).Round(time.Millisecond))
			return
		}
		last = observed
		if time.Now().After(deadline) {
			t.Fatalf("%s: not reached within %s; last: %s", what, timeout, last)
		}
		time.Sleep(every)
	}
}

func jsonBody(t *testing.T, r httpResult) map[string]any {
	t.Helper()
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(r.body))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("decode response body: %v (%s)", err, r)
	}
	return doc
}

// --- stories -----------------------------------------------------------

// story runs ordered steps as subtests. After a blocking step fails, the
// rest are reported as skipped with the step that blocked them, so the
// report shows where a journey broke instead of a cascade of failures.
type story struct {
	t       *testing.T
	blocked string
}

func newStory(t *testing.T) *story { return &story{t: t} }

// step runs a step later steps depend on.
func (s *story) step(name string, fn func(t *testing.T)) bool {
	s.t.Helper()
	if s.blocked != "" {
		blocked := s.blocked
		s.t.Run(name, func(t *testing.T) { t.Skipf("blocked: step %q failed", blocked) })
		return false
	}
	if !s.t.Run(name, fn) {
		s.blocked = name
		return false
	}
	return true
}

// check runs a step whose failure does not block the rest.
func (s *story) check(name string, fn func(t *testing.T)) {
	s.t.Helper()
	if s.blocked != "" {
		blocked := s.blocked
		s.t.Run(name, func(t *testing.T) { t.Skipf("blocked: step %q failed", blocked) })
		return
	}
	s.t.Run(name, fn)
}

// --- preflight ---------------------------------------------------------

// preflight runs before the first app is created. It sizes appSlots to the
// account's free deployed-app slots (capped by GREGALE_E2E_MAX_APPS), so a
// run never hits the plan's app limit mid-way; with no free slot at all it
// fails the app journeys up front. Journeys that create no apps still run.
func (tg *target) preflight() error {
	who, err := tg.cliJSON("whoami")
	if err != nil {
		return fmt.Errorf("whoami: %w (is GREGALE_E2E_TOKEN valid for %s?)", err, tg.api)
	}
	if len(who) != 1 {
		return fmt.Errorf("whoami printed %d JSON documents", len(who))
	}
	apps, err := tg.cliJSON("app", "list")
	if err != nil {
		return fmt.Errorf("list apps: %w", err)
	}
	limit := int(num(who[0], "limits.deployed_apps"))
	// The list also shows apps the limit does not count, such as previews.
	used := len(apps)
	if field(who[0], "app_count") != nil {
		used = int(num(who[0], "app_count"))
	}
	slots := appSlotCount(limit, used, tg.maxApps)
	fmt.Fprintf(os.Stderr, "journeys: account %s plan=%s apps=%d/%d; running up to %d test apps at once\n",
		str(who[0], "email"), str(who[0], "plan"), used, limit, slots)
	if slots < 1 {
		return fmt.Errorf("account %s holds %d of %d deployed apps, leaving no slot for a test app; "+
			"use a dedicated test account or delete apps first (GREGALE_E2E_SKIP_PREFLIGHT=1 overrides)",
			str(who[0], "email"), used, limit)
	}
	tg.appSlots = newAppSlots(slots)
	return nil
}

// appSlotCount is how many test apps a run may hold at once: the account's
// free slots, capped by maxApps when set. An unknown limit (0) means 8.
func appSlotCount(limit, used, maxApps int) int {
	free := 8
	if limit > 0 {
		free = limit - used
	}
	if maxApps > 0 && maxApps < free {
		free = maxApps
	}
	return max(free, 0)
}

// cliJSON runs a read-only CLI command outside any test.
func (tg *target) cliJSON(args ...string) ([]map[string]any, error) {
	return tg.cliJSONAs(tg.token, args...)
}

// cliJSONAs is cliJSON with another account's token.
func (tg *target) cliJSONAs(token string, args ...string) ([]map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, tg.cli, append([]string{"--non-interactive"}, args...)...)
	cmd.Env = tg.cliEnv(token)
	cmd.Dir = tg.home
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, tg.redact(tail(stderr.String(), 500)))
	}
	return decodeObjects(out)
}

// --- sweeper -----------------------------------------------------------

// sweep deletes apps this suite created in earlier runs older than the
// given number of hours, so a crashed run cannot exhaust the account's
// deployed-app limit.
func (tg *target) sweep(hours string) error {
	h, err := strconv.ParseFloat(hours, 64)
	if err != nil || h <= 0 {
		return fmt.Errorf("GREGALE_E2E_SWEEP_HOURS %q: want a positive number", hours)
	}
	docs, err := tg.cliJSON("app", "list")
	if err != nil {
		return fmt.Errorf("list apps: %w", err)
	}
	cutoff := time.Now().Add(-time.Duration(h * float64(time.Hour)))
	// Previews first: an app with a live preview cannot be deleted.
	for _, preview := range stalePreviews(docs, cutoff, tg.runID) {
		destroy := exec.Command(tg.cli, "--non-interactive", "preview", "delete", preview)
		destroy.Env = tg.cliEnv(tg.token)
		destroy.Dir = tg.home
		if out, err := destroy.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "journeys: sweep preview %s: %v: %s\n", preview, err, tail(string(out), 300))
			continue
		}
		fmt.Fprintf(os.Stderr, "journeys: swept stale preview %s\n", preview)
	}
	tg.sweepApps(tg.token, staleSlugs(docs, cutoff, tg.runID))
	// The second account (GREGALE_E2E_OTHER_TOKEN) holds journey apps too.
	if tg.otherToken != "" {
		if others, err := tg.cliJSONAs(tg.otherToken, "app", "list"); err != nil {
			fmt.Fprintf(os.Stderr, "journeys: sweep: list the second account's apps: %v\n", err)
		} else {
			tg.sweepApps(tg.otherToken, staleSlugs(others, cutoff, tg.runID))
		}
	}
	tg.sweepDatabases(cutoff)
	tg.sweepJobDefinitions(cutoff)
	tg.sweepAgentContexts(cutoff)
	return nil
}

// sweepApps deletes stale journey apps of the account token belongs to.
func (tg *target) sweepApps(token string, stale []string) {
	for _, slug := range stale {
		rm := exec.Command(tg.cli, "--non-interactive", "app", "delete", slug, "--yes")
		rm.Env = tg.cliEnv(token)
		rm.Dir = tg.home
		if out, err := rm.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "journeys: sweep %s: %v: %s\n", slug, err, tg.redact(tail(string(out), 300)))
			continue
		}
		fmt.Fprintf(os.Stderr, "journeys: swept stale app %s\n", slug)
	}
}

// sweepDatabases purges managed databases journeys created in earlier runs,
// after the apps that held their bindings are gone. A database a crashed or
// refused cleanup left behind otherwise holds one of the account's database
// slots forever. Failures are logged; the next run retries.
func (tg *target) sweepDatabases(cutoff time.Time) {
	docs, err := tg.cliJSON("postgres", "list")
	if err != nil || len(docs) == 0 {
		return
	}
	items, _ := docs[0]["items"].([]any)
	var dbs []map[string]any
	for _, item := range items {
		if db, ok := item.(map[string]any); ok && str(db, "state") != "deleted" {
			dbs = append(dbs, map[string]any{"slug": str(db, "name")})
		}
	}
	for _, name := range staleSlugs(dbs, cutoff, tg.runID) {
		rm := exec.Command(tg.cli, "--non-interactive", "postgres", "delete", name, "--purge", "--yes")
		rm.Env = tg.cliEnv(tg.token)
		rm.Dir = tg.home
		if out, err := rm.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "journeys: sweep database %s: %v: %s\n", name, err, tail(string(out), 300))
			continue
		}
		fmt.Fprintf(os.Stderr, "journeys: swept stale database %s\n", name)
	}
}

// sweepJobDefinitions deletes saved sandbox jobs of earlier runs. The trigger
// goes first: a definition keeps it, and until then every pull request in the
// fixture repository runs the job. A CLI or plan without the commands has none.
func (tg *target) sweepJobDefinitions(cutoff time.Time) {
	docs, err := tg.cliJSON("sandbox", "job", "definition", "list")
	if err != nil || len(docs) == 0 {
		return
	}
	items, _ := docs[0]["items"].([]any)
	var saved []map[string]any
	for _, item := range items {
		if def, ok := item.(map[string]any); ok {
			saved = append(saved, map[string]any{"slug": str(def, "name")})
		}
	}
	for _, name := range staleSlugs(saved, cutoff, tg.runID) {
		for _, kind := range []string{"trigger", "definition"} {
			rm := exec.Command(tg.cli, "--non-interactive", "sandbox", "job", kind, "delete", name)
			rm.Env = tg.cliEnv(tg.token)
			rm.Dir = tg.home
			// Most definitions have no trigger, so only the second delete
			// reports a failure.
			if out, err := rm.CombinedOutput(); err != nil && kind == "definition" {
				fmt.Fprintf(os.Stderr, "journeys: sweep sandbox job %s: %v: %s\n", name, err, tg.redact(tail(string(out), 300)))
			} else if err == nil {
				fmt.Fprintf(os.Stderr, "journeys: swept stale sandbox job %s %s\n", kind, name)
			}
		}
	}
}

// sweepAgentContexts deletes agent context packages of earlier runs. An
// account without agent contexts has none.
func (tg *target) sweepAgentContexts(cutoff time.Time) {
	docs, err := tg.cliJSON("agent", "package", "list")
	if err != nil {
		return
	}
	var packages []map[string]any
	for _, doc := range docs {
		packages = append(packages, map[string]any{"slug": str(doc, "name")})
	}
	for _, name := range staleSlugs(packages, cutoff, tg.runID) {
		rm := exec.Command(tg.cli, "--non-interactive", "agent", "package", "delete", name)
		rm.Env = tg.cliEnv(tg.token)
		rm.Dir = tg.home
		if out, err := rm.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "journeys: sweep agent context %s: %v: %s\n", name, err, tg.redact(tail(string(out), 300)))
			continue
		}
		fmt.Fprintf(os.Stderr, "journeys: swept stale agent context %s\n", name)
	}
}

// previewSlugRe matches pull-request previews of journey apps:
// pr-<number>-e2ej-<run>-<name>.
var previewSlugRe = regexp.MustCompile(`^pr-[0-9]+-(e2ej-.+)$`)

// stalePreviews lists previews of journey apps from runs older than before.
func stalePreviews(apps []map[string]any, before time.Time, currentRun string) []string {
	var stale []string
	for _, app := range apps {
		m := previewSlugRe.FindStringSubmatch(str(app, "slug"))
		if m == nil {
			continue
		}
		run, ok := slugRun(m[1])
		if !ok || run == currentRun {
			continue
		}
		if started, _ := runTime(run); started.Before(before) {
			stale = append(stale, str(app, "slug"))
		}
	}
	sort.Strings(stale)
	return stale
}

func staleSlugs(apps []map[string]any, before time.Time, currentRun string) []string {
	var stale []string
	for _, app := range apps {
		slug := str(app, "slug")
		run, ok := slugRun(slug)
		if !ok || run == currentRun {
			continue
		}
		if started, _ := runTime(run); started.Before(before) {
			stale = append(stale, slug)
		}
	}
	sort.Strings(stale)
	return stale
}

// --- helpers -----------------------------------------------------------

// apiKeyRe matches Gregale API key plaintexts, which `keys add` prints.
var apiKeyRe = regexp.MustCompile(`fp_(live|test)_[A-Za-z0-9_]{16,}`)

// credentialRe matches every Gregale credential plaintext (API keys,
// per-app deploy tokens fp_deploy_…), for redaction.
var credentialRe = regexp.MustCompile(`fp_[a-z]+_[A-Za-z0-9_]{16,}`)

func (tg *target) redact(s string) string {
	if tg != nil && len(tg.token) >= 8 {
		s = strings.ReplaceAll(s, tg.token, "<token>")
	}
	if tg != nil {
		tg.sensitiveMu.RLock()
		for _, credential := range tg.sensitive {
			s = strings.ReplaceAll(s, credential, "<credential>")
		}
		tg.sensitiveMu.RUnlock()
	}
	return credentialRe.ReplaceAllString(s, "<credential>")
}

func (tg *target) addSensitive(value string) {
	tg.sensitiveMu.Lock()
	defer tg.sensitiveMu.Unlock()
	tg.sensitive = append(tg.sensitive, writtenForms(value)...)
}

// writtenForms are value as it is and as Go's JSON writes it, where &, < and
// > are escapes.
func writtenForms(value string) []string {
	forms := []string{value}
	if raw, err := json.Marshal(value); err == nil {
		if escaped := string(raw[1 : len(raw)-1]); escaped != value {
			forms = append(forms, escaped)
		}
	}
	return forms
}

// carriesAny reports whether raw, an answer's bytes, holds one of values.
func carriesAny(raw []byte, values ...string) bool {
	for _, value := range values {
		for _, form := range writtenForms(value) {
			if strings.Contains(string(raw), form) {
				return true
			}
		}
	}
	return false
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

func randomHex(t *testing.T, n int) string {
	t.Helper()
	const hexDigits = "0123456789abcdef"
	b := make([]byte, n)
	for i := range b {
		v, err := rand.Int(rand.Reader, big.NewInt(16))
		if err != nil {
			t.Fatalf("random: %v", err)
		}
		b[i] = hexDigits[v.Int64()]
	}
	return string(b)
}
