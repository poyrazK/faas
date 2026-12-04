package main

// Remote resources for `gregale dev --local` (ADR-20261107210000 slice 2):
// local functions use the developer session's Postgres and buckets. Owner
// decisions 2026-11-07: Postgres through the task-VM tunnel by default,
// a bucket credential minted per local session and revoked on exit, and
// secrets stay sealed — only their missing names are reported.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// devLocalRemote is what a local session borrowed from the remote one.
type devLocalRemote struct {
	App     string
	Env     map[string]string
	notes   []string
	cleanup []func()
	// remoteKeys are the env and secret names the dev app has.
	remoteKeys []string
	// postgresKey is the Env key holding the session Postgres URL, through
	// a loopback tunnel; "" when Postgres is not connected.
	postgresKey string
}

func (r *devLocalRemote) note(format string, args ...any) {
	r.notes = append(r.notes, fmt.Sprintf(format, args...))
}

// close revokes credentials and closes tunnels, newest first.
func (r *devLocalRemote) close() {
	for i := len(r.cleanup) - 1; i >= 0; i-- {
		r.cleanup[i]()
	}
	r.cleanup = nil
}

// attachDevLocalRemote connects to the source directory's developer session.
// Every failure degrades to a note: local functions still run without it.
func attachDevLocalRemote(ctx context.Context, sourcePath, name string, progress io.Writer) *devLocalRemote {
	r := &devLocalRemote{Env: map[string]string{}}
	target, terr := resolveDevTarget(sourcePath, name)
	if terr != nil {
		r.note("Remote resources: off (%v)", terr.err)
		return r
	}
	client, err := authedClient()
	if err != nil {
		r.note("Remote resources: off (not logged in; run gregale login to use your developer session's database and buckets)")
		return r
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	session, err := client.GetDevSession(lookupCtx, target.Project, target.WorkspaceID)
	cancel()
	if isNotFound(err) {
		r.note("Remote resources: off (no developer environment for %s from this directory; start one with gregale dev to use its database and buckets)", target.Project)
		return r
	}
	if err != nil {
		r.note("Remote resources: off (%v)", err)
		return r
	}
	r.App = session.App.Slug
	if session.Postgres != nil && !r.attachPostgresLocalLogin(ctx, client, target.Project, target.WorkspaceID, *session.Postgres) {
		r.attachPostgres(ctx, client, *session.Postgres, progress)
	}
	for _, b := range session.Buckets {
		r.attachBucket(ctx, client, b)
	}
	if list, err := client.GetAppsSlugEnv(ctx, r.App); err == nil {
		for _, e := range list.Env {
			r.remoteKeys = append(r.remoteKeys, e.Key)
		}
	}
	return r
}

func (r *devLocalRemote) attachPostgres(ctx context.Context, client *api.Client, pg api.DevPostgresResponse, progress io.Writer) {
	if pg.BindingState != "ready" || pg.EnvironmentKey == "" {
		r.note("Postgres %s: binding is %s; not connected", pg.Name, pg.BindingState)
		return
	}
	_, _ = fmt.Fprintf(progress, "Connecting to Postgres %s through %s (starts a task VM)...\n", pg.Name, r.App)
	dsn, err := readAppTaskEnv(ctx, client, r.App, pg.EnvironmentKey, appExecInteractiveStartupWait)
	if err != nil {
		r.note("Postgres %s: not connected (%v); app tasks must be on your plan", pg.Name, err)
		return
	}
	target, err := parsePostgresConnectTarget(dsn)
	if err != nil {
		r.note("Postgres %s: not connected (%v)", pg.Name, err)
		return
	}
	tunnel, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		r.note("Postgres %s: not connected (%v)", pg.Name, err)
		return
	}
	session, closeSession, err := openAppTaskStreamSession(ctx, client, r.App, []string{api.AppTaskPortForwardCommand, target.hostPort}, appExecInteractiveStartupWait)
	if err != nil {
		_ = tunnel.Close()
		r.note("Postgres %s: not connected (%v)", pg.Name, err)
		return
	}
	relayLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = tunnel.Close()
		closeSession()
		r.note("Postgres %s: not connected (%v)", pg.Name, err)
		return
	}
	pgCtx, cancel := context.WithCancel(ctx)
	go func() { _ = forwardAppTaskSession(pgCtx, tunnel, session, session.stdout, closeSession) }()
	go pgRelay{upstream: tunnel.Addr().String(), host: target.host, sslMode: target.sslMode}.serve(pgCtx, relayLn)
	r.cleanup = append(r.cleanup, func() {
		cancel()
		_ = relayLn.Close()
		_ = tunnel.Close()
		_ = session.CloseStdin()
		closeSession()
	})
	r.Env[pg.EnvironmentKey] = localPostgresURL(target, relayLn.Addr().(*net.TCPAddr).Port)
	r.postgresKey = pg.EnvironmentKey
	r.note("Postgres %s: %s points at a local tunnel (TLS to the database is verified as its binding asks)", pg.Name, pg.EnvironmentKey)
}

// attachPostgresLocalLogin connects through a local login on the session's
// database (ADR-20261203140817), which needs no deployed session app and no
// task VM. It reports false when apid cannot issue one, so the caller falls
// back to reading the app's binding in a task VM.
func (r *devLocalRemote) attachPostgresLocalLogin(ctx context.Context, client *api.Client, project, workspaceID string, pg api.DevPostgresResponse) bool {
	issueCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	login, err := client.IssueDevPostgresLocalLogin(issueCtx, project, workspaceID)
	cancel()
	if err != nil {
		if !devLocalLoginRouteMissing(err) {
			r.note("Postgres %s: no local login (%v); reading the session app's binding instead", pg.Name, err)
		}
		return false
	}
	revoke := func() {
		revokeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if err := client.RevokeDevPostgresLocalLogin(revokeCtx, project, workspaceID, login.ID); err != nil {
			_, _ = fmt.Fprintf(osStderr, "! could not revoke the local database login %s: %v; it expires at %s\n", login.ID, err, login.ExpiresAt.Local().Format(time.Kitchen))
		}
	}
	readWrite, err := parsePostgresConnectTarget(login.DatabaseURL)
	migration, migrationErr := parsePostgresConnectTarget(login.MigrationDatabaseURL)
	if err != nil || migrationErr != nil {
		revoke()
		r.note("Postgres %s: not connected (%v)", pg.Name, errors.Join(err, migrationErr))
		return true
	}
	pgCtx, stop := context.WithCancel(ctx)
	var listeners []net.Listener
	closeRelays := func() {
		stop()
		for _, ln := range listeners {
			_ = ln.Close()
		}
	}
	// One relay per database host: a backend may give the migration login a
	// direct host and the read_write login a pooled one. The relay carries
	// each connection's own startup message, so logins on one host share it.
	relays := map[string]int{}
	relayFor := func(target postgresConnectTarget) (int, error) {
		if port, ok := relays[target.hostPort]; ok {
			return port, nil
		}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return 0, err
		}
		listeners = append(listeners, ln)
		go pgRelay{upstream: target.hostPort, host: target.host, sslMode: target.sslMode}.serve(pgCtx, ln)
		port := ln.Addr().(*net.TCPAddr).Port
		relays[target.hostPort] = port
		return port, nil
	}
	readWritePort, err := relayFor(readWrite)
	migrationPort, migrationErr := relayFor(migration)
	if err != nil || migrationErr != nil {
		closeRelays()
		revoke()
		r.note("Postgres %s: not connected (%v)", pg.Name, errors.Join(err, migrationErr))
		return true
	}
	r.cleanup = append(r.cleanup, func() {
		closeRelays()
		revoke()
	})
	key := pg.EnvironmentKey
	if key == "" {
		key = "DATABASE_URL"
	}
	r.Env[key] = localPostgresURL(readWrite, readWritePort)
	r.Env["MIGRATION_DATABASE_URL"] = localPostgresURL(migration, migrationPort)
	r.postgresKey = key
	r.note("Postgres %s: %s and MIGRATION_DATABASE_URL use a login for this session, revoked when you stop (TLS to the database is verified)", pg.Name, key)
	return true
}

// devLocalLoginRouteMissing reports an apid that predates local logins: the
// route is unknown (404 without a problem code of its own, or 405).
func devLocalLoginRouteMissing(err error) bool {
	var ae *api.APIError
	if !errors.As(err, &ae) {
		return false
	}
	switch ae.Problem.Status {
	case http.StatusMethodNotAllowed:
		return true
	case http.StatusNotFound:
		return ae.Problem.Code != api.CodeDevPostgresNotProvisioned
	}
	return false
}

func (r *devLocalRemote) attachBucket(ctx context.Context, client *api.Client, b api.DevBucketResponse) {
	permission := b.Binding.Credential.Permission
	if permission == "" {
		permission = api.ObjectBucketPermissionReadWrite
	}
	host, _ := os.Hostname()
	label := "gregale dev --local " + host
	if len(label) > 64 {
		label = label[:64]
	}
	cred, err := client.CreateObjectS3Credential(ctx, r.App, b.Bucket.ID, api.CreateObjectS3CredentialRequest{Label: label, Permission: permission})
	if err != nil {
		r.note("Bucket %s: not connected (%v)", b.Bucket.Name, err)
		return
	}
	keys := b.Binding.SecretKeys
	for k, v := range map[string]string{
		keys.Endpoint: cred.Endpoint, keys.Region: cred.Region, keys.Bucket: b.Bucket.Name,
		keys.AccessKeyID: cred.AccessKeyID, keys.SecretAccessKey: cred.SecretAccessKey, keys.AddressingStyle: cred.AddressingStyle,
	} {
		if k != "" {
			r.Env[k] = v
		}
	}
	bucketID, credID := b.Bucket.ID, cred.ID
	r.cleanup = append(r.cleanup, func() {
		revokeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if err := client.RevokeObjectS3Credential(revokeCtx, r.App, bucketID, credID); err != nil {
			_, _ = fmt.Fprintf(osStderr, "! could not revoke the local credential %s on bucket %s: %v; revoke it with the API\n", credID, b.Bucket.Name, err)
		}
	})
	r.note("Bucket %s: %s_* use a credential for this session, revoked when you stop", b.Bucket.Name, strings.TrimSuffix(keys.Endpoint, "_ENDPOINT"))
}

// missingSecrets lists the dev app's env and secret names that no local
// source supplies. Values never leave Gregale.
func (r *devLocalRemote) missingSecrets(have func(string) bool) []string {
	var missing []string
	for _, k := range r.remoteKeys {
		if _, injected := r.Env[k]; injected || have(k) {
			continue
		}
		missing = append(missing, k)
	}
	sort.Strings(missing)
	return missing
}
