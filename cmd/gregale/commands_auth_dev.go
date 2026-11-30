package main

// adr: 20261129091127 — `gregale auth dev` runs a local Auth app emulator
// (pkg/authdev) with the Auth app's own hosted pages.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale/templates"
	"github.com/onebox-faas/faas/pkg/authdev"
)

const (
	authDevUsage       = "usage: gregale auth dev [--port N] [--dir DIR] [--site-url URL] [--redirect-url URL]... [--state FILE] [--reset] [--test-code CODE] [--org-claims on|off] [--authz FILE] [--app-name NAME]"
	authDevDefaultPort = 9999
	// authDevTestCode is the default code test addresses receive.
	authDevTestCode = "424242"
)

type authDevOptions struct {
	port                                      int
	dir, siteURL, state, testCode, authz, app string
	orgClaims                                 string
	reset                                     bool
	redirects                                 stringList
}

func parseAuthDevFlags(args []string) (authDevOptions, bool) {
	var opts authDevOptions
	fs := newFlagSet("auth dev", flag.ContinueOnError)
	fs.IntVar(&opts.port, "port", authDevDefaultPort, "port on localhost")
	fs.StringVar(&opts.dir, "dir", ".", "project directory: the site URL default and the state file are relative to it")
	fs.StringVar(&opts.siteURL, "site-url", "", "application URL sign-ins return to (default: the project framework's local dev URL)")
	fs.Var(&opts.redirects, "redirect-url", "another URL sign-ins may return to (repeatable)")
	fs.StringVar(&opts.state, "state", "", "state file (default DIR/.gregale/auth-dev/state.json, kept out of git)")
	fs.BoolVar(&opts.reset, "reset", false, "start with no users, sessions or organizations")
	fs.StringVar(&opts.testCode, "test-code", authDevTestCode, "code test addresses (*.test, +1 555 555 0100-0199) receive")
	fs.StringVar(&opts.orgClaims, "org-claims", "on", "put the active organization in tokens: on or off")
	fs.StringVar(&opts.authz, "authz", "", "roles and policies file, as for gregale auth create --authz")
	fs.StringVar(&opts.app, "app-name", "", "application name on the sign-in pages (default: the directory name)")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() > 0 || opts.port < 1 || opts.port > 65535 || (opts.orgClaims != "on" && opts.orgClaims != "off") {
		if err == nil {
			PrintUsage(os.Stderr, authDevUsage, "auth")
		}
		return opts, false
	}
	return opts, true
}

func cmdAuthDev(args []string) int {
	opts, ok := parseAuthDevFlags(args)
	if !ok {
		return 1
	}
	authzOpts, err := authDevAuthz(opts.authz)
	if err != nil {
		return printErr("Could not read the authorization file", err)
	}
	ui, err := fs.Sub(templates.FS, "auth/ui")
	if err != nil {
		return printErr("Hosted pages are missing from this build", err)
	}
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(opts.port)))
	if err != nil {
		return printErr("Could not listen on localhost", fmt.Errorf("%w; pick another port with --port", err))
	}
	origin := fmt.Sprintf("http://localhost:%d", opts.port)
	emuOpts := authDevEmulatorOptions(opts, origin, ui, authzOpts)
	if opts.state == "" {
		if err := ignoreAuthDevState(filepath.Dir(emuOpts.StatePath)); err != nil {
			_ = listener.Close()
			return printErr("Could not create the state directory", err)
		}
	}
	srv, err := authdev.New(emuOpts)
	if err != nil {
		_ = listener.Close()
		return printErr("Could not start the local Auth app", err)
	}
	printAuthDevBanner(origin, emuOpts, srv.KeyID())
	server := &http.Server{Handler: srv, ReadHeaderTimeout: 10 * time.Second}
	// localhost may resolve to ::1 first (Node's fetch does), so the IPv6
	// loopback is served too where the host has one.
	if v6, err := net.Listen("tcp", net.JoinHostPort("::1", strconv.Itoa(opts.port))); err == nil {
		go func() { _ = server.Serve(v6) }()
	} else if !errors.Is(err, syscall.EADDRNOTAVAIL) && !errors.Is(err, syscall.EAFNOSUPPORT) {
		PrintWarn(osStderr, "could not also listen on [::1]:%d (%v); clients that resolve localhost to ::1 will not reach the local Auth app", opts.port, err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return printErr("The local Auth app stopped", err)
	}
	return 0
}

// authDevEmulatorOptions fills defaults from the project: its framework's
// dev URL and its directory name.
func authDevEmulatorOptions(opts authDevOptions, origin string, ui fs.FS, authz authdev.Options) authdev.Options {
	siteURL := opts.siteURL
	if siteURL == "" {
		siteURL = authDevURLs["next"]
		if project, err := detectAuthProject(opts.dir, ""); err == nil && project.DevURL != "" {
			siteURL = project.DevURL
		}
	}
	state := opts.state
	if state == "" {
		state = filepath.Join(opts.dir, ".gregale", "auth-dev", "state.json")
	}
	app := opts.app
	if app == "" {
		app = strings.TrimSuffix(defaultAuthAppName(opts.dir), "-auth")
	}
	return authdev.Options{
		Origin: origin, App: app, SiteURL: siteURL, RedirectURLs: opts.redirects, StatePath: state, Reset: opts.reset,
		TestCode: opts.testCode, OrgClaims: opts.orgClaims == "on", Roles: authz.Roles, Policies: authz.Policies, UI: ui, Out: osStdout,
	}
}

// ignoreAuthDevState keeps the default state directory out of git: the
// state holds password hashes, refresh tokens and a signing key, while the
// rest of .gregale (project.json) is usually committed.
func ignoreAuthDevState(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	ignore := filepath.Join(dir, ".gitignore")
	if _, err := os.Stat(ignore); err == nil {
		return nil
	}
	return os.WriteFile(ignore, []byte("# gregale auth dev state: users, sessions and a signing key\n*\n"), 0o644)
}

// authDevAuthz reads roles and policies from the file gregale auth create
// --authz takes.
func authDevAuthz(path string) (authdev.Options, error) {
	if path == "" {
		return authdev.Options{}, nil
	}
	compact, err := readAuthzFile(path)
	if err != nil {
		return authdev.Options{}, err
	}
	var doc struct {
		Roles    map[string][]string `json:"roles"`
		Policies []authdev.Policy    `json:"policies"`
	}
	if err := json.Unmarshal([]byte(compact), &doc); err != nil {
		return authdev.Options{}, fmt.Errorf("%s: %w", path, err)
	}
	return authdev.Options{Roles: doc.Roles, Policies: doc.Policies}, nil
}

func printAuthDevBanner(origin string, opts authdev.Options, kid string) {
	w := osStdout
	PrintOK(w, "Local Auth app on %s (signing key %s)", origin, kid)
	_, _ = fmt.Fprintf(w, "  sign-in page: %s/ui/sign-in?redirect_to=%s\n", origin, opts.SiteURL)
	_, _ = fmt.Fprintf(w, "  returns to:   %s%s\n", opts.SiteURL, strings.Join(append([]string{""}, opts.RedirectURLs...), ", "))
	_, _ = fmt.Fprintf(w, "  point your app at it: NEXT_PUBLIC_GREGALE_AUTH_URL / VITE_GREGALE_AUTH_URL / GREGALE_AUTH_URL=%s\n", origin)
	_, _ = fmt.Fprintf(w, "  test users:   any address ending in .test or a +1 555 555 0100-0199 number; their code is %s\n", opts.TestCode)
	port := ""
	if !strings.HasSuffix(origin, fmt.Sprintf(":%d", authDevDefaultPort)) {
		port = " --port " + origin[strings.LastIndex(origin, ":")+1:]
	}
	_, _ = fmt.Fprintf(w, "  test session: gregale auth test-session --local%s ci@app.test --access-token\n", port)
	_, _ = fmt.Fprintf(w, "  state:        %s (--reset to start over)\n", opts.StatePath)
	_, _ = fmt.Fprintln(w, "  Messages are printed here, never sent. Press Ctrl-C to stop.")
}
