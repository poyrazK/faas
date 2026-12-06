package main

// `gregale redis connect` (ADR-20261116192126 amendment 6): an interactive
// Redis client on a laptop against a managed cache, which has no public
// address. apid admits an interactive task of an app bound to the cache that
// runs the port-forward built-in (ADR-1037) to the cache's service address;
// this command relays a local port over it and runs valkey-cli or redis-cli
// against that port, or its own prompt when neither is installed. The
// service proxy authorizes the task VM, so there is no password to handle;
// a read-only session is enforced there too.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const redisConnectUsage = "usage: gregale redis connect NAME [--app APP] [--environment ENV] [--read-only] [--port N] [--address A] [--proxy] [--wait-timeout D] [-- client-args...]"

// redisConnectClients are the local clients tried in order.
var redisConnectClients = []string{"valkey-cli", "redis-cli"}

type redisConnectArgs struct {
	cache, app, environment, address string
	readOnly, proxy                  bool
	port                             int
	waitTimeout                      time.Duration
	clientArgs                       []string
}

func parseRedisConnectArgs(args []string) (redisConnectArgs, error) {
	out := redisConnectArgs{}
	fs := newFlagSet("redis-connect", flag.ContinueOnError)
	fs.StringVar(&out.app, "app", "", "bound app that carries the session")
	fs.StringVar(&out.environment, "environment", "", "environment whose binding to use (default production)")
	fs.BoolVar(&out.readOnly, "read-only", false, "allow read commands only")
	fs.IntVar(&out.port, "port", 0, "local port (default: a free port)")
	fs.StringVar(&out.address, "address", "127.0.0.1", "local address to listen on")
	fs.BoolVar(&out.proxy, "proxy", false, "keep the tunnel open without starting a client")
	fs.DurationVar(&out.waitTimeout, "wait-timeout", appExecInteractiveStartupWait, "maximum time to wait for the session VM to start")
	own, clientArgs := splitPassthroughArgs(args)
	flags, positionals := splitArgsForFlags(own, "read-only", "proxy")
	if err := fs.Parse(flags); err != nil {
		return out, err
	}
	if len(positionals) != 1 || out.port < 0 || out.port > 65535 {
		return out, errors.New(redisConnectUsage)
	}
	out.cache, out.clientArgs = positionals[0], clientArgs
	return out, nil
}

func cmdRedisConnect(args []string) int {
	parsed, err := parseRedisConnectArgs(args)
	if err != nil {
		PrintUsage(osStderr, redisConnectUsage, "redis")
		return 1
	}
	clientPath := ""
	if !parsed.proxy {
		clientPath = localRedisClient()
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	ln, err := net.Listen("tcp", net.JoinHostPort(parsed.address, strconv.Itoa(parsed.port)))
	if err != nil {
		return printErr("Could not listen locally", err)
	}
	defer func() { _ = ln.Close() }()
	created, err := client.CreateRedisSession(ctx, parsed.cache, api.CreateRedisSessionRequest{
		App: parsed.app, Environment: parsed.environment, ReadOnly: parsed.readOnly,
	})
	if err != nil {
		return printErr("Could not open a Redis session", err)
	}
	PrintProgress(osStderr, "Connecting to %s through %s%s", created.Cache, created.App, redisSessionLabel(created))
	session, closeSession, err := attachAppTaskStreamSession(ctx, client, created.App, created.Task, parsed.waitTimeout, func() {
		cancelRedisSession(ctx, client, created)
	})
	if err != nil {
		return printErr("Could not start the tunnel", err)
	}
	defer closeSession()
	forward := func(forwardCtx context.Context) error {
		return forwardAppTaskSession(forwardCtx, ln, session, session.stdout, closeSession)
	}
	host, port := tunnelEndpoint(ln.Addr())
	if parsed.proxy {
		PrintOK(osStderr, "Tunnel to %s open on %s (Ctrl-C to stop)", created.Cache, ln.Addr())
		_, _ = fmt.Fprintf(osStderr, "Connect with redis-cli -h %s -p %d; no password is needed.\n", host, port)
		err := forward(ctx)
		_ = session.CloseStdin()
		if ctx.Err() == nil && err != nil {
			return printErr("Tunnel ended unexpectedly", err)
		}
		return 0
	}
	code := 0
	run := func() error {
		if clientPath == "" {
			code = runRedisPrompt(net.JoinHostPort(host, strconv.Itoa(port)), created, parsed.clientArgs)
			return nil
		}
		cmd := exec.CommandContext(context.Background(), clientPath, append([]string{"-h", host, "-p", strconv.Itoa(port)}, parsed.clientArgs...)...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, osStdout, osStderr
		return cmd.Run()
	}
	runErr := runOverTunnel(stop, forward, run)
	_ = ln.Close()
	_ = session.CloseStdin()
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		return exitErr.ExitCode()
	}
	if runErr != nil {
		return printErr("The Redis client failed", runErr)
	}
	return code
}

// localRedisClient is the first installed client, or "" for the prompt.
func localRedisClient() string {
	for _, name := range redisConnectClients {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return ""
}

// cancelRedisSession ends a session whose attach failed, so its task VM does
// not run on unattached. It uses the session route, which a key that may open
// only read-only sessions may also call.
func cancelRedisSession(ctx context.Context, client *api.Client, session api.RedisSessionResponse) {
	cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := client.CancelRedisSession(cancelCtx, session.Cache, session.App, session.Task.ID); err != nil {
		PrintWarn(osStderr, "could not end the session task %s: %v", session.Task.ID, err)
	}
}

func redisSessionLabel(session api.RedisSessionResponse) string {
	label := ""
	if session.Environment != "" {
		label += " in " + session.Environment
	}
	if session.ReadOnly {
		label += " (read-only)"
	}
	return label
}
