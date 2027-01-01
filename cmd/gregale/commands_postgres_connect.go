package main

// `gregale postgres connect` (ADR-20261106105015 §3): open psql on a laptop
// against a managed database without exposing its credentials anywhere new.
//
// Managed credentials only exist sealed in a bound app's environment, so the
// command borrows that app: one task VM reads the binding's environment key,
// a second relays a local port to the database host through the existing
// port-forward built-in (ADR-1037). psql gets the original host for TLS
// verification and SNI and connects to the tunnel through PGHOSTADDR; the
// password travels in PGPASSWORD, never argv or the terminal.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const postgresConnectUsage = "usage: gregale postgres connect <database> [--app SLUG] [--env KEY] [--access read_write|migration|session|read_only] [--port N] [--address A] [--proxy] [--wait-timeout D] [-- psql-args...]"

// postgresConnectAccessOrder is the default binding preference. Ad-hoc
// schema work (indexes, migrations) needs write access; a session binding
// has read_write privileges on the direct endpoint; a read-only binding is
// used only when it is the one the database has.
var postgresConnectAccessOrder = []string{"read_write", "migration", "session", "read_only", "replica_only"}

// postgresConnectDSNLimit bounds what the env read may return.
const postgresConnectDSNLimit = 8 << 10

func cmdPostgresConnect(args []string) int {
	fs := newFlagSet("postgres-connect", flag.ContinueOnError)
	appSlug := fs.String("app", "", "bound app whose credentials to use")
	envKey := fs.String("env", "", "binding environment key (default: the chosen binding's)")
	access := fs.String("access", "", "binding access mode to use")
	port := fs.Int("port", 0, "local port (default: a free port)")
	address := fs.String("address", "127.0.0.1", "local address to listen on")
	proxy := fs.Bool("proxy", false, "keep the tunnel open without starting psql")
	waitTimeout := fs.Duration("wait-timeout", appExecInteractiveStartupWait, "maximum time to wait for each task VM to start")
	own, psqlArgs := splitPassthroughArgs(args)
	flags, positionals := splitArgsForFlags(own, "proxy")
	if err := fs.Parse(flags); err != nil || len(positionals) != 1 || *port < 0 || *port > 65535 {
		PrintUsage(osStderr, postgresConnectUsage, "postgres")
		return 1
	}
	if *access != "" && !slices.Contains(postgresConnectAccessOrder, *access) {
		return printErr("Invalid flags", fmt.Errorf("--access must be one of %s", strings.Join(postgresConnectAccessOrder, ", ")))
	}
	psqlPath := ""
	if !*proxy {
		path, err := exec.LookPath("psql")
		if err != nil {
			return printErr("psql not found", errors.New("install the PostgreSQL client, or use --proxy and connect with another tool"))
		}
		psqlPath = path
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	databaseID, err := postgresDatabaseID(ctx, client, positionals[0])
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	bindings, err := client.ListManagedPostgresBindings(ctx, databaseID)
	if err != nil {
		return printErr("Could not list PostgreSQL bindings", err)
	}
	apps, err := client.ListApps(ctx)
	if err != nil {
		return printErr("Could not list apps", err)
	}
	binding, slug, err := choosePostgresConnectBinding(bindings.Items, apps, *appSlug, *envKey, *access)
	if err != nil {
		return printErr("No usable binding", postgresBindingChoiceError(err, positionals[0]))
	}
	key := binding.EnvironmentKey
	PrintProgress(osStderr, "Using %s's %s binding (%s)", slug, key, binding.Access)

	dsn, err := readAppTaskEnv(ctx, client, slug, key, *waitTimeout)
	if err != nil {
		return printErr("Could not read the binding from "+slug, err)
	}
	target, err := parsePostgresConnectTarget(dsn)
	if err != nil {
		return printErr("Unusable binding value", err)
	}

	ln, err := net.Listen("tcp", net.JoinHostPort(*address, strconv.Itoa(*port)))
	if err != nil {
		return printErr("Could not listen locally", err)
	}
	defer func() { _ = ln.Close() }()
	session, closeSession, err := openAppTaskStreamSession(ctx, client, slug, []string{api.AppTaskPortForwardCommand, target.hostPort}, *waitTimeout)
	if err != nil {
		return printErr("Could not start the tunnel", err)
	}
	defer closeSession()
	forward := func(forwardCtx context.Context) error {
		return forwardAppTaskSession(forwardCtx, ln, session, session.stdout, closeSession)
	}
	hostAddr, localPort := tunnelEndpoint(ln.Addr())
	if *proxy {
		PrintOK(osStderr, "Tunnel to %s open on %s (Ctrl-C to stop)", target.host, ln.Addr())
		_, _ = fmt.Fprintf(osStderr, "Connect with host=%s hostaddr=%s port=%d dbname=%s user=%s sslmode=%s; the password is the one in %s on %s.\n",
			target.host, hostAddr, localPort, target.database, target.user, target.sslMode, key, slug)
		err := forward(ctx) // Ctrl-C cancels ctx and ends the tunnel
		_ = session.CloseStdin()
		if ctx.Err() == nil && err != nil {
			return printErr("Tunnel ended unexpectedly", err)
		}
		return 0
	}

	cmd := exec.CommandContext(context.Background(), psqlPath, psqlArgs...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, osStdout, osStderr
	cmd.Env = append(os.Environ(), target.libpqEnv(hostAddr, localPort)...)
	runErr := runOverTunnel(stop, forward, cmd.Run)
	_ = ln.Close()
	_ = session.CloseStdin()
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		return exitErr.ExitCode()
	}
	if runErr != nil {
		return printErr("psql failed", runErr)
	}
	return 0
}

// splitPassthroughArgs splits at the first bare "--".
func splitPassthroughArgs(args []string) ([]string, []string) {
	if i := slices.Index(args, "--"); i >= 0 {
		return args[:i], args[i+1:]
	}
	return args, nil
}

// runOverTunnel runs run while forward serves the tunnel. psql owns Ctrl-C
// (it cancels the running query), so the signal context stops first. Stopping
// a signal.NotifyContext also cancels its context, so the tunnel runs on its
// own context, cancelled only after run returns. Interrupts are caught in the
// meantime so this process outlives psql's Ctrl-C.
func runOverTunnel(stopSignals func(), forward func(context.Context) error, run func() error) error {
	stopSignals()
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	tunnelCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = forward(tunnelCtx) }()
	err := run()
	cancel()
	<-done
	return err
}

// tunnelEndpoint is the numeric address and port libpq dials. PGHOSTADDR must
// be an IP, so it comes from the bound socket (`--address localhost` binds
// 127.0.0.1); a wildcard bind dials loopback.
func tunnelEndpoint(addr net.Addr) (string, int) {
	tcp, ok := addr.(*net.TCPAddr)
	if !ok {
		return "127.0.0.1", 0
	}
	switch {
	case tcp.IP == nil || tcp.IP.Equal(net.IPv4zero):
		return "127.0.0.1", tcp.Port
	case tcp.IP.IsUnspecified():
		return "::1", tcp.Port
	}
	return tcp.IP.String(), tcp.Port
}

// choosePostgresConnectBinding picks one ready binding whose app the caller
// can see, honoring --app, --env and --access, else the first by
// postgresConnectAccessOrder.
func choosePostgresConnectBinding(bindings []api.ManagedPostgresBinding, apps []api.AppResponse, appSlug, envKey, access string) (api.ManagedPostgresBinding, string, error) {
	return choosePostgresBinding(bindings, apps, appSlug, envKey, access, postgresConnectAccessOrder)
}

// errPostgresBindingReleaseOnly is a migration binding asked for by name.
// Its credential reaches only the app's release task, never the task VM the
// tunnel reads the binding from, so reading it failed with an opaque
// command_failed.
var errPostgresBindingReleaseOnly = errors.New("migration credentials reach only the app's release command, not the task VM this command reads the binding from; " +
	"run schema changes from a release command (release.command in gregale.yaml, a Procfile release: process, or a Compose service the app waits for with " +
	"service_completed_successfully)")

// errPostgresBindingNotReady is a binding that exists but still provisions, or
// failed; attaching another would not help (prod hunt r159).
var errPostgresBindingNotReady = errors.New("the binding is not ready")

// choosePostgresBinding is choosePostgresConnectBinding with the access
// preference given: only bindings whose access is in order are considered.
// A migration binding is never chosen (errPostgresBindingReleaseOnly).
func choosePostgresBinding(bindings []api.ManagedPostgresBinding, apps []api.AppResponse, appSlug, envKey, access string, order []string) (api.ManagedPostgresBinding, string, error) {
	slugByID := make(map[string]string, len(apps))
	for _, app := range apps {
		slugByID[app.ID] = app.Slug
	}
	type candidate struct {
		binding api.ManagedPostgresBinding
		slug    string
	}
	var candidates []candidate
	releaseOnly := false
	pending := ""
	for _, binding := range bindings {
		slug := slugByID[binding.AppID]
		if slug == "" || !slices.Contains(order, binding.Access) {
			continue
		}
		if (appSlug != "" && slug != appSlug) || (envKey != "" && binding.EnvironmentKey != envKey) || (access != "" && binding.Access != access) {
			continue
		}
		if binding.Access == "migration" {
			releaseOnly = true
			continue
		}
		if binding.State != "ready" {
			pending = fmt.Sprintf("%s's %s binding is %s", slug, binding.EnvironmentKey, binding.State)
			continue
		}
		candidates = append(candidates, candidate{binding, slug})
	}
	if len(candidates) == 0 {
		if pending != "" {
			return api.ManagedPostgresBinding{}, "", fmt.Errorf("%w: %s; try again once `gregale postgres get` shows it ready", errPostgresBindingNotReady, pending)
		}
		if releaseOnly && (access == "migration" || envKey != "") {
			return api.ManagedPostgresBinding{}, "", errPostgresBindingReleaseOnly
		}
		return api.ManagedPostgresBinding{}, "", fmt.Errorf("no ready %s binding matches", strings.Join(withoutString(order, "migration"), ", "))
	}
	slices.SortStableFunc(candidates, func(a, b candidate) int {
		return slices.Index(order, a.binding.Access) - slices.Index(order, b.binding.Access)
	})
	return candidates[0].binding, candidates[0].slug, nil
}

// postgresBindingChoiceError adds the attach hint, except to a release-only
// refusal, which another binding of the same kind would not fix.
func postgresBindingChoiceError(err error, database string) error {
	if errors.Is(err, errPostgresBindingReleaseOnly) || errors.Is(err, errPostgresBindingNotReady) {
		return err
	}
	return fmt.Errorf("%w; attach one with `gregale postgres attach %s <app>`", err, database)
}

func withoutString(items []string, drop string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item != drop {
			out = append(out, item)
		}
	}
	return out
}

// readAppTaskEnv runs `printenv KEY` in a fresh task VM of slug. The value
// never reaches the terminal. The command runs with the runtime base's debug
// tools on PATH, after the image's own: the minimal bases source builds run on
// have no printenv (prod hunt r155). A deployment whose base predates those
// tools runs the image's own printenv.
func readAppTaskEnv(ctx context.Context, client *api.Client, slug, key string, waitTimeout time.Duration) (string, error) {
	value, noDebugTools, err := runAppTaskPrintenv(ctx, client, slug, key, []string{api.AppTaskDebugCommand, "printenv", key}, waitTimeout)
	if noDebugTools {
		value, _, err = runAppTaskPrintenv(ctx, client, slug, key, []string{"printenv", key}, waitTimeout)
	}
	return value, err
}

// runAppTaskPrintenv reads key with command. noDebugTools reports that the
// deployment's runtime base refused the debug command before running it.
func runAppTaskPrintenv(ctx context.Context, client *api.Client, slug, key string, command []string, waitTimeout time.Duration) (value string, noDebugTools bool, err error) {
	session, closeSession, err := openAppTaskStreamSession(ctx, client, slug, command, waitTimeout)
	if err != nil {
		return "", false, err
	}
	defer closeSession()
	_ = session.CloseStdin()
	out, readErr := io.ReadAll(io.LimitReader(session.stdout, postgresConnectDSNLimit+1))
	waitCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	terminal, waitErr := session.Wait(waitCtx)
	if waitErr != nil {
		return "", false, waitErr
	}
	if terminal.Failure != nil && terminal.Failure.Code == "debug_tools_unavailable" {
		return "", true, fmt.Errorf("%s (%s)", terminal.Failure.Message, terminal.Failure.Code)
	}
	// A command that exits non-zero also carries a failure, so the exit code
	// goes first: it says more.
	if terminal.ExitCode != nil && *terminal.ExitCode == 127 {
		return "", false, errors.New("the app's image has no printenv; redeploy the app to move it to a current runtime base, or deploy an image with coreutils or busybox")
	}
	if terminal.ExitCode != nil && *terminal.ExitCode == 1 {
		return "", false, fmt.Errorf("%s is not set in the app's environment; redeploy after attaching", key)
	}
	if terminal.Failure != nil {
		return "", false, fmt.Errorf("%s (%s)", terminal.Failure.Message, terminal.Failure.Code)
	}
	if terminal.ExitCode != nil && *terminal.ExitCode != 0 {
		return "", false, fmt.Errorf("reading %s exited with code %d", key, *terminal.ExitCode)
	}
	if readErr != nil && !errors.Is(readErr, io.ErrClosedPipe) {
		return "", false, readErr
	}
	if len(out) > postgresConnectDSNLimit {
		return "", false, errors.New("the value is larger than a connection string")
	}
	return strings.TrimRight(string(out), "\r\n"), false, nil
}

type postgresConnectTarget struct {
	host, hostPort, user, password, database, sslMode string
	params                                            url.Values
}

// parsePostgresConnectTarget accepts a postgres:// URL. Errors never quote
// the value: it carries a password.
func parsePostgresConnectTarget(dsn string) (postgresConnectTarget, error) {
	parsed, err := url.Parse(dsn)
	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") || parsed.Hostname() == "" {
		return postgresConnectTarget{}, errors.New("the binding is not a postgres:// URL")
	}
	port := parsed.Port()
	if port == "" {
		port = "5432"
	}
	target := postgresConnectTarget{
		host:     parsed.Hostname(),
		hostPort: net.JoinHostPort(parsed.Hostname(), port),
		user:     parsed.User.Username(),
		database: strings.TrimPrefix(parsed.Path, "/"),
		params:   parsed.Query(),
	}
	target.password, _ = parsed.User.Password()
	target.sslMode = target.params.Get("sslmode")
	if target.sslMode == "" {
		target.sslMode = "prefer"
	}
	if !api.ValidPortForwardTarget(target.hostPort) {
		return postgresConnectTarget{}, errors.New("the binding host is not a host:port")
	}
	return target, nil
}

// libpqEnv points libpq at the tunnel while keeping the original host for
// certificate verification and SNI (PGHOST + PGHOSTADDR).
func (t postgresConnectTarget) libpqEnv(hostAddr string, localPort int) []string {
	env := []string{
		"PGHOST=" + t.host,
		"PGHOSTADDR=" + hostAddr,
		"PGPORT=" + strconv.Itoa(localPort),
		"PGUSER=" + t.user,
		"PGPASSWORD=" + t.password,
		"PGDATABASE=" + t.database,
		"PGSSLMODE=" + t.sslMode,
		"PGAPPNAME=gregale-postgres-connect",
	}
	if options := t.params.Get("options"); options != "" {
		env = append(env, "PGOPTIONS="+options)
	}
	return env
}
