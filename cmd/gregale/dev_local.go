package main

// `gregale dev --local` (ADR-20261107210000): serve the project's functions
// on this machine through the production adapters and runner core, and
// reload a function when its source changes.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/guest/runners/local"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

const (
	devLocalUsage        = "usage: gregale dev --local [--from-preview SLUG --head SHA | --from-preview SLUG --deployment ID [--check | --check-fix] | --from-preview REVIEW_URL [--check | --check-fix]] [--path DIR] [--name PROJECT] [--port N] [--env-file PATH] [--watch-command CMD] [--no-remote | --offline [--postgres] [--bucket NAME]... [--reset]] [--no-reload]"
	devLocalDefaultPort  = 8787
	devLocalTokenHeader  = "X-Gregale-Local-Token"
	devLocalTriggerPath  = "/__gregale/trigger"
	devLocalPollInterval = 400 * time.Millisecond
	devLocalMaxScanFiles = 20000
)

// devLocalState lets `gregale dev trigger --local` find the running server.
type devLocalState struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
	PID   int    `json:"pid"`
}

// devLocalTrigger is one platform-style call the trigger command asks for.
type devLocalTrigger struct {
	Function string `json:"function"`
	Source   string `json:"source"` // cron or async_invoke
	Method   string `json:"method"`
	Path     string `json:"path"`
	Body     string `json:"body"`
	// Workflow starts a run of a workflow function with Body as its input;
	// with Event, it sends that event (Body as payload) to the function's
	// latest unfinished run instead.
	Workflow bool   `json:"workflow,omitempty"`
	Event    string `json:"event,omitempty"`
}

type devLocalTriggerResult struct {
	Status int    `json:"status"`
	Body   string `json:"body"`
}

// hasLocalFlag reports whether args ask for --local (and removes it).
func hasLocalFlag(args []string) ([]string, bool) {
	out := make([]string, 0, len(args))
	found := false
	for _, a := range args {
		if a == "--local" || a == "-local" {
			found = true
			continue
		}
		out = append(out, a)
	}
	return out, found
}

func cmdDevLocal(args []string) int {
	fs := newFlagSet("dev --local", flag.ContinueOnError)
	sourcePath := fs.String("path", "", "source directory (relative to the current directory)")
	fromPreview := fs.String("from-preview", "", "recorded GitHub PR preview slug or exact deployment review link")
	previewHead := fs.String("head", "", "full PR head SHA, or an optional commit assertion with an exact deployment or link")
	previewDeployment := fs.String("deployment", "", "exact PR preview deployment to reproduce")
	checkPreview := fs.Bool("check", false, "run the deployment's recorded HTTP check once and exit")
	checkFix := fs.Bool("check-fix", false, "run the failed deployment's HTTP check against the local working tree")
	name := fs.String("name", "", "developer-session project name whose database and buckets to use")
	port := fs.Int("port", devLocalDefaultPort, "local port")
	envFile := fs.String("env-file", "", "local KEY=VALUE file (default: dev.env_file); changes restart the app or functions")
	watchCommand := fs.String("watch-command", "", "local HTTP app command (default: detected development or start command)")
	noReload := fs.Bool("no-reload", false, "do not restart the local app or functions on source or env-file edits")
	noRemote := fs.Bool("no-remote", false, "do not connect to the developer session's database and buckets")
	offline := fs.Bool("offline", false, "run Postgres and buckets in Docker instead of using the developer session")
	postgres := fs.Bool("postgres", false, "with --offline, start Postgres and set DATABASE_URL")
	reset := fs.Bool("reset", false, "with --offline (or in a Compose project), wipe the local datastore data first")
	sleepScale := fs.Float64("workflow-sleep-scale", 0, "multiply workflow sleeps and event timeouts by this (0: sleeps finish at once, waits last until an event)")
	var buckets devBucketNames
	fs.Var(&buckets, "bucket", "with --offline, a local bucket; repeatable")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 0 {
		PrintUsage(osStderr, devLocalUsage, "dev")
		return 1
	}
	explicit := flagSetWasSet(fs)
	reproducing := explicit["from-preview"] || explicit["head"] || explicit["deployment"]
	reviewLink := strings.Contains(*fromPreview, "://")
	if reviewLink && explicit["deployment"] {
		return printErr("Invalid flags", errors.New("the review link supplies the deployment ID. Omit --deployment"))
	}
	if *checkPreview && *checkFix {
		return printErr("Invalid flags", errors.New("choose either --check or --check-fix"))
	}
	oneShot := *checkPreview || *checkFix
	if oneShot && (*fromPreview == "" || (!reviewLink && *previewDeployment == "")) {
		return printErr("Invalid flags", errors.New("--check and --check-fix require --from-preview with a review link or a slug and --deployment"))
	}
	if oneShot && !explicit["port"] {
		*port = 0
	}
	if reproducing && *name != "" {
		return printErr("Invalid flags", errors.New("--from-preview runs locally without a developer session; omit --name"))
	}
	if dir, err := devLocalDir(*sourcePath); !reproducing && err == nil && devComposeApplies(dir) {
		return cmdDevLocalCompose(fs, dir, devComposeFlags{sourcePath: *sourcePath, name: *name, port: *port,
			offline: *offline, reset: *reset, noRemote: *noRemote, noReload: *noReload}, *envFile)
	}
	if (*postgres || len(buckets) > 0 || *reset) && !*offline {
		return printErr("Invalid flags", errors.New("--postgres, --bucket and --reset go with --offline; without it the developer session's database and buckets are used"))
	}
	if *name != "" && (*offline || *noRemote) {
		return printErr("Invalid flags", errors.New("--name picks the developer session to connect to; it does nothing with --offline or --no-remote"))
	}
	if *offline && *noRemote {
		return printErr("Invalid flags", errors.New("--offline already skips the developer session; drop --no-remote"))
	}
	if *port < 0 || *port > 65535 {
		return printErr("Invalid port", errors.New("--port must be between 0 and 65535"))
	}
	// SIGHUP stops the app process group the same way as Ctrl-C.
	ctx, stop := signal.NotifyContext(context.Background(), testTerminationSignals()...)
	defer stop()
	var plan *api.PreviewReproductionPlan
	var releasePlan *previewrepro.DeploymentPlan
	var checkout, localHead string
	shellEnv := os.Environ()
	if reproducing {
		var err error
		if reviewLink || explicit["deployment"] {
			releasePlan, err = resolveDevLocalPreviewDeployment(ctx, *fromPreview, *previewDeployment, *previewHead)
			if err == nil {
				plan = &releasePlan.PreviewReproductionPlan
				if *checkFix {
					checkout, *sourcePath, localHead, err = devLocalPreviewCheckout(*sourcePath, *plan)
				} else {
					checkout, *sourcePath, err = matchDevLocalPreviewCheckout(*sourcePath, *plan)
				}
			}
		} else {
			plan, checkout, *sourcePath, err = resolveDevLocalPreview(ctx, *fromPreview, *previewHead, *sourcePath)
		}
		if err != nil {
			return printDevLocalPreviewError("Could not reproduce the preview", err, plan)
		}
		if *checkPreview && releasePlan.RecordedCheck == nil {
			return printErr("Could not check the preview", errors.New("this deployment has no recorded HTTP check with a path"))
		}
		if *checkFix && releasePlan.CheckFixCommand == "" {
			return printErr("Could not check the fix", errors.New("select a deployment with a recorded failed preview HTTP check and path"))
		}
		*noRemote = !*offline
		shellEnv = environWithout(shellEnv, tokenEnvVar, legacyTokenEnvVar)
	}
	projectDir, envPath, fileEnv, err := devLocalInputs(*sourcePath, *envFile, explicit["env-file"])
	if err != nil {
		return printDevLocalPreviewError("Could not start locally", err, plan)
	}
	var offlineOpts devOfflineOptions
	if *offline {
		offlineOpts, err = offlineOptionsFor(projectDir, *postgres, buckets, *reset)
		if err != nil {
			return printErr("Invalid flags", err)
		}
	}
	progressOut := osStdout
	if oneShot {
		progressOut = osStderr
	}
	var fix *devLocalPreviewFix
	if plan != nil {
		if *checkFix {
			fix, err = prepareDevLocalPreviewFix(*releasePlan, checkout, projectDir, localHead, devLocalEnv(shellEnv, nil, fileEnv))
			if err != nil {
				return printDevLocalPreviewError("Could not check the fix", err, plan)
			}
			if fix.result.Status != "" {
				return fix.printResult()
			}
		} else if err := requireCleanDevLocalPreviewCheckout(checkout, envPath); err != nil {
			return printDevLocalPreviewError("Could not reproduce the preview", err, plan)
		}
		if err := checkDevLocalPreviewInputs(*plan, checkout, projectDir, shellEnv, fileEnv, offlineOpts.Postgres); err != nil {
			return printDevLocalPreviewError("Could not load local preview inputs", err, plan)
		}
		if *checkFix {
			PrintProgress(progressOut, "Checking the local working tree for %s at %s from %s", plan.PreviewSlug, localHead, plan.SourceRoot)
		} else {
			PrintProgress(progressOut, "Reproducing %s at %s from %s", plan.PreviewSlug, plan.CommitSHA, plan.SourceRoot)
		}
	}
	fns, app, err := planDevLocalWorkload(projectDir, *watchCommand)
	if err != nil {
		return printDevLocalPreviewError("Could not start locally", err, plan)
	}
	if oneShot && app == nil {
		return printErr("Could not check the preview", errors.New("--check and --check-fix require a local HTTP app"))
	}
	if err := devLocalPreflight(ctx, projectDir, fns, app, devLocalEnv(shellEnv, nil, fileEnv)); err != nil {
		return printDevLocalPreviewError("Local preflight failed", err, plan)
	}
	cacheDir, err := localCacheDir(projectDir)
	if err != nil {
		return printErr("Could not start local functions", err)
	}
	remote := &devLocalRemote{Env: map[string]string{}}
	switch {
	case *offline:
		if remote, err = startDevLocalOffline(ctx, projectDir, offlineOpts, osStderr); err != nil {
			return printErr("Could not start local resources", err)
		}
	case !*noRemote:
		remote = attachDevLocalRemote(ctx, *sourcePath, *name, osStderr)
	}
	defer remote.close()
	envConfig := devLocalEnvConfig{path: envPath, base: devLocalEnv(shellEnv, remote.Env, nil)}
	baseEnv, err := envConfig.load()
	if err != nil {
		return printErr("Could not read local config", err)
	}
	if app != nil {
		printDevLocalRemote(progressOut, remote, baseEnv, nil)
		opts := devLocalAppOptions{
			root: projectDir, command: *watchCommand, plan: *app, env: baseEnv, envConfig: envConfig,
			port: *port, noReload: *noReload || oneShot, out: progressOut, errOut: osStderr,
		}
		if *checkPreview {
			checked, err := serveDevLocalPreviewCheck(ctx, opts, *releasePlan)
			if err != nil {
				return printErr("Local app stopped", err)
			}
			if checked.LocalHTTPStatus == 0 {
				return 130
			}
			if jsonOutput {
				if code := jsonOut(writeJSON(checked)); code != 0 {
					return code
				}
			} else {
				_, _ = fmt.Fprintf(osStdout, "GET %s · recorded HTTP %d · local HTTP %d\n", checked.Path, checked.RecordedHTTPStatus, checked.LocalHTTPStatus)
			}
			if !checked.Matched {
				return 1
			}
			return 0
		}
		if fix != nil {
			opts.check = fix.check
		}
		if err := serveDevLocalApp(ctx, opts); err != nil {
			return printErr("Local app stopped", err)
		}
		if fix != nil {
			if fix.result.LocalHTTPStatus == 0 {
				return 130
			}
			return fix.printResult()
		}
		return 0
	}
	// Listen first: a function's environment carries the URL its siblings are
	// called at, so the port must be known before any function is prepared.
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(*port))
	if err != nil {
		return printErr("Could not listen", fmt.Errorf("port %d: %w; pass --port", *port, err))
	}
	defer func() { _ = ln.Close() }()
	listenPort := ln.Addr().(*net.TCPAddr).Port
	refreshLocalFunctionTypes(projectDir, osStdout)
	for _, fn := range fns {
		fn.devPort = listenPort
		if err := fn.prepare(ctx, cacheDir, baseEnv); err != nil {
			return printErr("Could not start function "+fn.Name, err)
		}
	}
	srv, err := newDevLocalServer(fns, projectDir)
	if err != nil {
		return printErr("Could not start local functions", err)
	}
	srv.envConfig = envConfig
	srv.port = listenPort
	srv.sleepScale = max(*sleepScale, 0)
	statePath := filepath.Join(cacheDir, "state.json")
	if err := writeDevLocalState(statePath, devLocalState{Port: srv.port, Token: srv.token, PID: os.Getpid()}); err != nil {
		return printErr("Could not start local functions", err)
	}
	defer func() { _ = os.Remove(statePath) }()
	srv.printBanner(osStdout)
	printDevLocalRemote(osStdout, remote, baseEnv, fns)
	for _, fn := range fns {
		srv.prewarm(ctx, fn)
	}
	watchCtx, stopWatch := context.WithCancel(ctx)
	watchDone := make(chan struct{})
	if !*noReload {
		go func() { defer close(watchDone); srv.watch(watchCtx, cacheDir) }()
	} else {
		close(watchDone)
	}
	defer func() {
		stopWatch()
		<-watchDone
		for _, fn := range fns {
			local.Reload(fn.process())
		}
	}()
	httpSrv := &http.Server{Handler: srv, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
	}()
	if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return printErr("Local server stopped", err)
	}
	stopWatch()
	<-watchDone
	_, _ = fmt.Fprintln(osStdout, "\nStopped.")
	return 0
}

// cmdDevLocalCompose runs `dev --local` in a Compose project
// (ADR-20261202123558) with the flags it takes.
func cmdDevLocalCompose(fs *flag.FlagSet, dir string, flags devComposeFlags, envFile string) int {
	set := flagSetWasSet(fs)
	for _, name := range []string{"watch-command", "workflow-sleep-scale", "postgres", "bucket"} {
		if set[name] {
			return printErr("Invalid flags", fmt.Errorf("--%s is for a single app or functions; in a Compose project each service runs as it is declared (use --offline to run its datastores locally)", name))
		}
	}
	if flags.name != "" && (flags.offline || flags.noRemote) {
		return printErr("Invalid flags", errors.New("--name picks the developer session to connect to; it does nothing with --offline or --no-remote"))
	}
	if flags.offline && flags.noRemote {
		return printErr("Invalid flags", errors.New("--offline already skips the developer session; drop --no-remote"))
	}
	if flags.port < 0 || flags.port > 65535 {
		return printErr("Invalid port", errors.New("--port must be between 0 and 65535"))
	}
	_, envPath, _, err := devLocalInputs(flags.sourcePath, envFile, set["env-file"])
	if err != nil {
		return printErr("Could not start locally", err)
	}
	flags.dir, flags.envPath, flags.out, flags.errOut = dir, envPath, osStdout, osStderr
	ctx, stop := signal.NotifyContext(context.Background(), testTerminationSignals()...)
	defer stop()
	if err := cmdDevCompose(ctx, flags); err != nil {
		return printErr("Could not run the Compose project", err)
	}
	return 0
}

// devLocalDir is the absolute project directory of --path.
func devLocalDir(sourcePath string) (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	dir := sourcePath
	if dir == "" {
		dir = cwd
	} else if !filepath.IsAbs(dir) {
		dir = filepath.Join(cwd, dir)
	}
	return filepath.Abs(dir)
}

// devLocalInputs resolves the project directory and reads the --env-file
// entries as KEY=VALUE strings.
func devLocalInputs(sourcePath, envFile string, explicitEnvFile bool) (string, string, []string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", "", nil, err
	}
	projectDir := cwd
	if sourcePath != "" {
		projectDir = filepath.Join(cwd, sourcePath)
		if filepath.IsAbs(sourcePath) {
			projectDir = sourcePath
		}
	}
	if projectDir, err = filepath.Abs(projectDir); err != nil {
		return "", "", nil, err
	}
	path, err := resolveDevLocalEnvFile(cwd, projectDir, envFile, explicitEnvFile)
	if err != nil {
		return "", "", nil, err
	}
	env, err := (devLocalEnvConfig{path: path}).load()
	return projectDir, path, env, err
}

// devLocalEnv layers the base environment: the shell, then the developer
// session's resources, then the --env-file. A function's env: in
// gregale.yaml is applied on top when it starts. Later entries win.
func devLocalEnv(shell []string, remote map[string]string, file []string) []string {
	env := append([]string(nil), shell...)
	keys := make([]string, 0, len(remote))
	for k := range remote {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+remote[k])
	}
	return append(env, file...)
}

// printDevLocalRemote reports what came from the developer session and
// which of its secret names nothing local supplies.
func printDevLocalRemote(w io.Writer, remote *devLocalRemote, baseEnv []string, fns []*localFunction) {
	for _, n := range remote.notes {
		_, _ = fmt.Fprintln(w, n)
	}
	have := map[string]bool{}
	for _, kv := range baseEnv {
		if k, _, ok := strings.Cut(kv, "="); ok {
			have[k] = true
		}
	}
	for _, fn := range fns {
		for k := range fn.Env {
			have[k] = true
		}
	}
	if missing := remote.missingSecrets(func(k string) bool { return have[k] }); len(missing) > 0 {
		_, _ = fmt.Fprintf(w, "Secrets stay on Gregale. %s has these keys that nothing here sets: %s. Add them to an --env-file.\n",
			remote.App, strings.Join(missing, ", "))
	}
	if len(remote.notes) > 0 {
		_, _ = fmt.Fprintln(w)
	}
}

func writeDevLocalState(path string, st devLocalState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

func readDevLocalState(projectDir string) (devLocalState, error) {
	var st devLocalState
	cacheDir, err := localCacheDir(projectDir)
	if err != nil {
		return st, err
	}
	b, err := os.ReadFile(filepath.Join(cacheDir, "state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return st, errors.New("no local functions are running for this directory; start them with gregale dev --local")
	}
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(b, &st)
}

type devLocalServer struct {
	fns        []*localFunction
	byName     map[string]*localFunction
	entry      *localFunction
	projectDir string
	envConfig  devLocalEnvConfig
	token      string
	port       int
	out        io.Writer
	mu         sync.Mutex // serializes reload output and Go rebuilds
	// invocations holds local sends for wait() and status().
	invocations devLocalInvocations
	// workflows holds local workflow runs (ADR-20261113120824 §4);
	// sleepScale multiplies their sleeps (0 finishes them at once).
	workflows  devLocalWorkflows
	sleepScale float64
}

func newDevLocalServer(fns []*localFunction, projectDir string) (*devLocalServer, error) {
	token := make([]byte, 16)
	if _, err := rand.Read(token); err != nil {
		return nil, err
	}
	s := &devLocalServer{fns: fns, byName: map[string]*localFunction{}, projectDir: projectDir, token: hex.EncodeToString(token), out: osStdout}
	for _, fn := range fns {
		s.byName[fn.Name] = fn
		if fn.Entry {
			s.entry = fn
		}
	}
	return s, nil
}

func (s *devLocalServer) printBanner(w io.Writer) {
	_, _ = fmt.Fprintf(w, "Serving %d function(s) on this machine (ctrl-c to stop):\n", len(s.fns))
	for _, fn := range s.fns {
		rel, _ := filepath.Rel(s.projectDir, fn.Root)
		extra := ""
		if len(fn.Crons) > 0 {
			extra = "  cron " + strings.Join(fn.Crons, ", ")
		}
		_, _ = fmt.Fprintf(w, "  %-16s http://%s.localhost:%d  %-6s %s%s\n", fn.Name, fn.Name, s.port, fn.Family, filepath.ToSlash(rel), extra)
	}
	switch {
	case len(s.fns) == 1:
		_, _ = fmt.Fprintf(w, "  also at http://localhost:%d\n", s.port)
	case s.entry != nil:
		_, _ = fmt.Fprintf(w, "  http://localhost:%d routes like the entry address (entry: %s)\n", s.port, s.entry.Name)
	}
	_, _ = fmt.Fprintln(w, "\nSame adapters and runner as production, but no memory cap, pause or snapshot; check those with gregale dev.")
	for _, fn := range s.fns {
		if len(fn.Crons) > 0 {
			_, _ = fmt.Fprintf(w, "Run a cron now: gregale dev trigger --local cron %s\n", fn.Name)
			break
		}
	}
	_, _ = fmt.Fprintln(w)
}

func (s *devLocalServer) prewarm(ctx context.Context, fn *localFunction) {
	warm, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := local.Prewarm(warm, fn.process()); err != nil {
		_, _ = fmt.Fprintf(s.out, "! %s did not start: %v (fix it and save; it reloads)\n", fn.Name, err)
	}
}

func (s *devLocalServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == devLocalTriggerPath {
		s.serveTrigger(w, r)
		return
	}
	if s.serveFunctionCall(w, r) {
		return
	}
	fn := s.route(r.Host, r.URL.Path)
	if fn == nil {
		s.serveIndex(w)
		return
	}
	s.invoke(w, r, fn, "")
}

// invoke runs one request with the platform headers a gateway would set.
func (s *devLocalServer) invoke(w http.ResponseWriter, r *http.Request, fn *localFunction, source string) {
	s.invokeWith(w, r, fn, source, nil)
}

// invokeWith is invoke with platform headers (x-faas-*) the dev server sets
// itself, such as a workflow call's; request headers of that prefix are
// always dropped first.
func (s *devLocalServer) invokeWith(w http.ResponseWriter, r *http.Request, fn *localFunction, source string, platform http.Header) {
	for name := range r.Header {
		if strings.HasPrefix(strings.ToLower(name), "x-faas-") || strings.EqualFold(name, devLocalTokenHeader) {
			r.Header.Del(name)
		}
	}
	for name, values := range platform {
		r.Header[name] = values
	}
	timeout := time.Duration(fn.TimeoutS) * time.Second
	if timeout <= 0 {
		timeout = api.RequestBudgetDefault
	}
	r.Header.Set(api.InvocationIDHeader, uuid.NewString())
	r.Header.Set(api.DeadlineHeader, strconv.FormatInt(timeout.Milliseconds(), 10))
	if source != "" {
		r.Header.Set(api.InvocationSourceHeader, source)
		r.Header.Set(api.InvocationAttemptHeader, "1")
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	started := time.Now()
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	proc := fn.process()
	defer func() {
		if fn.process().HandlerPath != proc.HandlerPath {
			local.Reload(proc) // retire an old environment after its request drains
		}
	}()
	local.Handler(proc).ServeHTTP(rec, r.WithContext(ctx))
	_, _ = fmt.Fprintf(s.out, "%s %-6s %s → %d (%s)\n", fn.Name, r.Method, r.URL.RequestURI(), rec.status, time.Since(started).Round(time.Millisecond))
}

func (s *devLocalServer) serveIndex(w http.ResponseWriter) {
	names := make([]string, 0, len(s.fns))
	for _, fn := range s.fns {
		names = append(names, fmt.Sprintf("http://%s.localhost:%d", fn.Name, s.port))
	}
	sort.Strings(names)
	w.Header().Set("content-type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": "no function at this address", "functions": names})
}

func (s *devLocalServer) serveTrigger(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.Header.Get(devLocalTokenHeader) != s.token {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var t devLocalTrigger
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(&t); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	fn := s.byName[t.Function]
	if fn == nil {
		http.Error(w, fmt.Sprintf("no function %q", t.Function), http.StatusNotFound)
		return
	}
	if t.Workflow {
		s.serveWorkflowTrigger(w, fn, t)
		return
	}
	if t.Method == "" {
		t.Method = http.MethodPost
	}
	if t.Path == "" {
		t.Path = "/"
	}
	req := httptest.NewRequest(t.Method, t.Path, strings.NewReader(t.Body))
	req = req.WithContext(r.Context())
	if t.Body != "" && json.Valid([]byte(t.Body)) {
		req.Header.Set("content-type", "application/json")
	}
	rec := httptest.NewRecorder()
	s.invoke(rec, req, fn, t.Source)
	w.Header().Set("content-type", "application/json")
	_ = json.NewEncoder(w).Encode(devLocalTriggerResult{Status: rec.Code, Body: rec.Body.String()})
}

// route picks the function for a request, as the platform's hosts would.
func (s *devLocalServer) route(host, path string) *localFunction {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if name, ok := strings.CutSuffix(strings.ToLower(host), ".localhost"); ok {
		return s.byName[name]
	}
	if len(s.fns) == 1 {
		return s.fns[0]
	}
	if s.entry == nil {
		return nil
	}
	best, bestLen := s.entry, -1
	for _, fn := range s.fns {
		for _, pattern := range fn.Routes {
			if n, ok := matchFunctionRoute(pattern, path); ok && n > bestLen {
				best, bestLen = fn, n
			}
		}
	}
	return best
}

// matchFunctionRoute matches a functions: route glob and returns its
// specificity (the literal prefix length). "/users/*" matches everything
// below /users/; "/users/**" also matches /users itself.
func matchFunctionRoute(pattern, path string) (int, bool) {
	switch {
	case strings.HasSuffix(pattern, "/**"):
		base := strings.TrimSuffix(pattern, "/**")
		return len(base), path == base || strings.HasPrefix(path, base+"/")
	case strings.HasSuffix(pattern, "/*"):
		base := strings.TrimSuffix(pattern, "*")
		return len(base), strings.HasPrefix(path, base) && len(path) > len(base)
	}
	return len(pattern), path == pattern
}

// watch settles source and selected env-file edits together. Configuration is
// validated before any worker is recycled, so bad edits leave current workers.
func (s *devLocalServer) watch(ctx context.Context, cacheDir string) {
	scan := func() (map[string]string, string) {
		env := s.envConfig.fingerprint()
		sigs := map[string]string{}
		var combined strings.Builder
		for _, fn := range s.fns {
			sig := fmt.Sprintf("%s\x00%x", treeSignature(fn.Root, cacheDir), env)
			sigs[fn.Name] = sig
			_, _ = fmt.Fprintf(&combined, "%d:%s", len(sig), sig)
		}
		return sigs, combined.String()
	}
	applied, previous := scan()
	candidate := previous
	var changedAt time.Time
	ticker := time.NewTicker(devLocalPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		sigs, current := scan()
		if current != candidate {
			candidate, changedAt = current, time.Now()
		}
		if candidate == previous || changedAt.IsZero() || time.Since(changedAt) < devWatchSettleInterval {
			continue
		}
		previous = candidate
		env, err := s.envConfig.load()
		if err != nil {
			_, _ = fmt.Fprintf(s.out, "Could not reload local config: %v; fix the env file and save again.\n", err)
			continue
		}
		for _, fn := range s.fns {
			if sigs[fn.Name] == applied[fn.Name] {
				continue
			}
			if s.reload(ctx, fn, cacheDir, env) {
				applied[fn.Name] = sigs[fn.Name]
			}
		}
	}
}

func (s *devLocalServer) reload(ctx context.Context, fn *localFunction, cacheDir string, env []string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	started := time.Now()
	old := fn.process()
	if err := fn.prepare(ctx, cacheDir, env); err != nil {
		_, _ = fmt.Fprintf(s.out, "! %s: %v\n", fn.Name, err)
		return false
	}
	local.Reload(old)
	s.prewarm(ctx, fn)
	_, _ = fmt.Fprintf(s.out, "↻ reloaded %s (%s)\n", fn.Name, time.Since(started).Round(time.Millisecond))
	return true
}

// treeSignature summarizes the files under root: names, sizes and mtimes,
// skipping dependency and cache directories.
func treeSignature(root, cacheDir string) string {
	var b strings.Builder
	count := 0
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			// A file removed mid-scan, or an unreadable directory, is
			// skipped; the next scan sees the settled tree.
			return skipUnreadable(d)
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "__pycache__" || name == "venv" || path == cacheDir) {
				return filepath.SkipDir
			}
			return nil
		}
		count++
		if count > devLocalMaxScanFiles {
			return filepath.SkipAll
		}
		if info, infoErr := d.Info(); infoErr == nil {
			fmt.Fprintf(&b, "%s:%d:%d;", path, info.Size(), info.ModTime().UnixNano())
		}
		return nil
	})
	return b.String()
}

// skipUnreadable keeps a scan going past an entry it cannot read.
func skipUnreadable(d os.DirEntry) error {
	if d != nil && d.IsDir() {
		return filepath.SkipDir
	}
	return nil
}

// statusRecorder notes the status while passing writes and flushes through,
// so streamed responses still stream.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
