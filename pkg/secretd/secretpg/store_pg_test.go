//go:build !no_pg

// adr: 20261110210000
package secretpg_test

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/secretd"
	"github.com/onebox-faas/faas/pkg/secretd/secretpg"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestStoreOnPostgres(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	st := state.NewPgStore(pool)
	store := secretpg.New(pool, st)
	ctx := t.Context()

	node, err := st.CreateComputeNode(ctx, state.ComputeNode{
		Name: "secretd-" + uuid.NewString()[:8], TargetURL: "unix:///run/faas/vmmd.sock",
		VPCPUs: 4, VCPUBudget: 160, MemMB: 8192, AdmissionCeilingMB: 8192, MaxConcurrency: 16, Active: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	peer, err := st.CreateComputeNode(ctx, state.ComputeNode{
		Name: "secretd-peer-" + uuid.NewString()[:8], TargetURL: "unix:///run/faas/vmmd.sock",
		VPCPUs: 4, VCPUBudget: 160, MemMB: 8192, AdmissionCeilingMB: 8192, MaxConcurrency: 16, Active: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	account, err := st.CreateAccount(ctx, uuid.NewString()+"@secretd.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := st.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "secretd-" + uuid.NewString()[:8], RAMMB: 128, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetAppNodeID(ctx, app.ID, node.ID); err != nil {
		t.Fatal(err)
	}

	// Node names resolve to active nodes only.
	if id, err := store.NodeIDByName(ctx, node.Name); err != nil || id != node.ID {
		t.Fatalf("node by name = %q, %v", id, err)
	}
	if _, err := store.NodeIDByName(ctx, "no-such-node"); !errors.Is(err, secretd.ErrUnknownNode) {
		t.Fatalf("unknown node = %v", err)
	}
	if err := st.SetComputeNodeActive(ctx, peer.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.NodeIDByName(ctx, peer.Name); !errors.Is(err, secretd.ErrUnknownNode) {
		t.Fatalf("inactive node = %v", err)
	}

	// The app's owner and resource account.
	target, err := store.AppTarget(ctx, app.ID)
	if err != nil || target.OwnerNodeID != node.ID || target.AccountID != account.ID {
		t.Fatalf("app target = %+v, %v", target, err)
	}

	// Grants: valid until expiry, renewed by upsert, swept after.
	now := time.Now().UTC().Truncate(time.Microsecond)
	expires, err := store.UpsertGrant(ctx, app.ID, peer.ID, node.ID, now.Add(10*time.Minute))
	if err != nil || !expires.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("upsert grant = %v, %v", expires, err)
	}
	if ok, err := store.GrantValid(ctx, app.ID, peer.ID, now); err != nil || !ok {
		t.Fatalf("grant valid now = %v, %v", ok, err)
	}
	if ok, _ := store.GrantValid(ctx, app.ID, peer.ID, now.Add(11*time.Minute)); ok {
		t.Fatal("grant valid after expiry")
	}
	if ok, _ := store.GrantValid(ctx, app.ID, node.ID, now); ok {
		t.Fatal("a grant for the peer is valid for another node")
	}
	if _, err := store.UpsertGrant(ctx, app.ID, peer.ID, node.ID, now.Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if ok, _ := store.GrantValid(ctx, app.ID, peer.ID, now.Add(20*time.Minute)); !ok {
		t.Fatal("renewed grant not extended")
	}
	if n, err := store.DeleteExpiredGrants(ctx, now.Add(time.Hour)); err != nil || n != 1 {
		t.Fatalf("expired sweep = %d, %v", n, err)
	}

	// Audit rows land.
	if err := store.RecordOpen(ctx, node.ID, app.ID, "owner", 3); err != nil {
		t.Fatal(err)
	}
	var via string
	var entries int
	if err := pool.QueryRow(ctx, `select via, entries from secret_open_audit where app_id = $1`, app.ID).Scan(&via, &entries); err != nil || via != "owner" || entries != 3 {
		t.Fatalf("audit = %s %d %v", via, entries, err)
	}
	if err := store.RecordOpen(ctx, node.ID, app.ID, "stolen", 1); err == nil {
		t.Fatal("audit accepted an unknown via")
	}
}

// Slice 3d: the by-reference lookups read only the named app's rows.
func TestReferenceLookupsOnPostgres(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	st := state.NewPgStore(pool)
	store := secretpg.New(pool, st)
	ctx := t.Context()

	account, err := st.CreateAccount(ctx, uuid.NewString()+"@secretd.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	newApp := func() state.App {
		app, err := st.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "ref-" + uuid.NewString()[:8], RAMMB: 128, MaxConcurrency: 1})
		if err != nil {
			t.Fatal(err)
		}
		return app
	}
	appA, appB := newApp(), newApp()

	// App secrets: the app's own (scope, key) row only.
	if err := st.UpsertAppSecret(ctx, account.ID, appA.ID, "DB_URL", []byte("ct-a")); err != nil {
		t.Fatal(err)
	}
	if ct, err := store.AppSecretCiphertext(ctx, appA.ID, "default", "DB_URL"); err != nil || string(ct) != "ct-a" {
		t.Fatalf("own secret = %q, %v", ct, err)
	}
	if _, err := store.AppSecretCiphertext(ctx, appB.ID, "default", "DB_URL"); !errors.Is(err, secretd.ErrUnknownSecret) {
		t.Fatalf("another app's secret = %v", err)
	}
	if _, err := store.AppSecretCiphertext(ctx, appA.ID, "preview", "DB_URL"); !errors.Is(err, secretd.ErrUnknownSecret) {
		t.Fatalf("other scope = %v", err)
	}

	// Sidecar env: only from a deployment of the named app.
	sidecars := []byte(`[{"name":"proxy","image":"example/proxy","env":{"TOKEN":"` + base64.StdEncoding.EncodeToString([]byte("ct-token")) + `"}}]`)
	dep, err := st.CreateDeployment(ctx, state.Deployment{AppID: appA.ID, Kind: state.DeploymentKindImage,
		ImageDigest: "sha256:secretd-ref", Status: state.DeployLive, Sidecars: sidecars})
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.SidecarEnv(ctx, appA.ID, dep.ID, "proxy")
	if err != nil || string(env["TOKEN"]) != "ct-token" {
		t.Fatalf("own sidecar env = %q, %v", env, err)
	}
	if _, err := store.SidecarEnv(ctx, appB.ID, dep.ID, "proxy"); !errors.Is(err, secretd.ErrUnknownSidecar) {
		t.Fatalf("another app's deployment = %v", err)
	}
	if _, err := store.SidecarEnv(ctx, appA.ID, uuid.NewString(), "proxy"); !errors.Is(err, secretd.ErrUnknownSidecar) {
		t.Fatalf("unknown deployment = %v", err)
	}

	// Log drains (slice 3f): a drain of the named app, with a header.
	drain, err := st.CreateAppLogDrain(ctx, state.AppLogDrain{AppID: appA.ID, AccountID: account.ID,
		Kind: state.AppLogDrainKindHTTPJSON, TargetURL: "https://logs.example.com/in", AuthHeaderSealed: []byte("sealed-header"), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if sealed, err := store.LogDrainHeader(ctx, appA.ID, drain.ID); err != nil || string(sealed) != "sealed-header" {
		t.Fatalf("own drain header = %q, %v", sealed, err)
	}
	if _, err := store.LogDrainHeader(ctx, appB.ID, drain.ID); !errors.Is(err, secretd.ErrUnknownDrain) {
		t.Fatalf("another app's drain = %v", err)
	}
	if _, err := store.LogDrainHeader(ctx, appA.ID, "not-a-uuid"); !errors.Is(err, secretd.ErrUnknownDrain) {
		t.Fatalf("bad drain id = %v", err)
	}

	// Registry credentials (slice 3j): the app's own, by exact host.
	if err := st.UpsertAppRegistryCredential(ctx, account.ID, appA.ID, "ghcr.io", "robot", []byte("sealed-pw")); err != nil {
		t.Fatal(err)
	}
	if user, sealed, err := store.RegistryCredential(ctx, appA.ID, "ghcr.io"); err != nil || user != "robot" || string(sealed) != "sealed-pw" {
		t.Fatalf("own registry credential = %q %q %v", user, sealed, err)
	}
	for name, args := range map[string][2]string{
		"another app":      {appB.ID, "ghcr.io"},
		"another registry": {appA.ID, "registry.example.com"},
		"bad app id":       {"not-a-uuid", "ghcr.io"},
	} {
		if _, _, err := store.RegistryCredential(ctx, args[0], args[1]); !errors.Is(err, secretd.ErrUnknownRegistryCredential) {
			t.Errorf("%s = %v", name, err)
		}
	}
	// ADR-20261205140000: an app without a credential for the host pulls
	// with its project's; its own still wins.
	project, err := st.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "registry-" + uuid.NewString()[:8]})
	if err != nil {
		t.Fatal(err)
	}
	member, err := st.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "member-" + uuid.NewString()[:8], RAMMB: 128, MaxConcurrency: 1, ProjectID: project.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertProjectRegistryCredential(ctx, account.ID, project.ID, "ghcr.io", "shared", []byte("sealed-shared")); err != nil {
		t.Fatal(err)
	}
	if user, sealed, err := store.RegistryCredential(ctx, member.ID, "ghcr.io"); err != nil || user != "shared" || string(sealed) != "sealed-shared" {
		t.Fatalf("project registry credential = %q %q %v", user, sealed, err)
	}
	if err := st.UpsertAppRegistryCredential(ctx, account.ID, member.ID, "ghcr.io", "own", []byte("sealed-own")); err != nil {
		t.Fatal(err)
	}
	if user, _, err := store.RegistryCredential(ctx, member.ID, "ghcr.io"); err != nil || user != "own" {
		t.Fatalf("app credential should win = %q %v", user, err)
	}
	if _, _, err := store.RegistryCredential(ctx, appA.ID, "ghcr.io"); err != nil {
		t.Fatalf("an app outside the project keeps its own = %v", err)
	}

	// Image preparations (slice 3j-2): an unfinished preparation of one of
	// the app's deployments, held by the named node, within the window.
	prepDep, err := st.CreateDeployment(ctx, state.Deployment{AppID: appA.ID, Kind: state.DeploymentKindImage,
		ImageDigest: "sha256:secretd-prep", Status: state.DeployPending})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.BeginImagePreparation(ctx, prepDep.ID, "compute-7"); err != nil {
		t.Fatal(err)
	}
	since := time.Now().Add(-time.Hour)
	if ok, err := store.PreparesImage(ctx, appA.ID, "compute-7", since); err != nil || !ok {
		t.Fatalf("preparing node = %v, %v", ok, err)
	}
	for name, args := range map[string][2]string{
		"another node": {appA.ID, "compute-8"},
		"another app":  {appB.ID, "compute-7"},
		"bad app id":   {"not-a-uuid", "compute-7"},
	} {
		if ok, err := store.PreparesImage(ctx, args[0], args[1], since); err != nil || ok {
			t.Errorf("%s = %v, %v", name, ok, err)
		}
	}
	if ok, err := store.PreparesImage(ctx, appA.ID, "compute-7", time.Now().Add(time.Hour)); err != nil || ok {
		t.Errorf("stale preparation = %v, %v", ok, err)
	}
	// A preparation of any app in the account (amendment 2): appB shares
	// appA's account; an app of another account does not.
	strangerAcct, err := st.CreateAccount(ctx, uuid.NewString()+"@secretd.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := st.CreateApp(ctx, state.App{AccountID: strangerAcct.ID, Slug: "stranger-" + uuid.NewString()[:8], RAMMB: 128, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		app, node string
		since     time.Time
		want      bool
	}{
		"same app":        {appA.ID, "compute-7", since, true},
		"same account":    {appB.ID, "compute-7", since, true},
		"another account": {stranger.ID, "compute-7", since, false},
		"another node":    {appB.ID, "compute-8", since, false},
		"stale":           {appB.ID, "compute-7", time.Now().Add(time.Hour), false},
		"bad app id":      {"not-a-uuid", "compute-7", since, false},
	} {
		if ok, err := store.NodePreparesAccountImage(ctx, tc.app, tc.node, tc.since); err != nil || ok != tc.want {
			t.Errorf("account preparation %s = %v, %v; want %v", name, ok, err, tc.want)
		}
	}

	// Crash captures: a live sealed capture's app and key. The fixture row
	// skips foreign keys and the status-transition trigger.
	captureID := uuid.NewString()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SET session_replication_role = replica`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO crash_captures
		(id, account_id, app_id, deployment_id, instance_id, trigger, status, requested_at, updated_at,
		 storage_key, vmstate_storage_key, fc_version, mem_bytes, captured_at, expires_at,
		 plaintext_state, sealed_key, encrypted_at)
		VALUES ($1, $2, $3, $4, $5, 'manual', 'ready', now(), now(),
		 'k/mem', 'k/vmstate', '1.12.0', 1, now(), now() + interval '1 day',
		 'sealed', '\x01'::bytea, now())`, captureID, account.ID, appA.ID, dep.ID, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	// Triggers (slice 3g): a trigger of the named app only.
	triggerID := uuid.NewString()
	if _, err := conn.Exec(ctx, `INSERT INTO triggers (id, account_id, app_id, kind, slug, config)
		VALUES ($1, $2, $3, 'kafka', 'orders', '{"topic":"orders"}'::jsonb)`, triggerID, account.ID, appA.ID); err != nil {
		t.Fatal(err)
	}
	// Edge rule header values (slice 3i): a value of the named app that one
	// of its headers rules references; an orphaned value does not open.
	referenced, orphan := uuid.NewString(), uuid.NewString()
	if _, err := conn.Exec(ctx, `INSERT INTO edge_rule_header_secrets (id, account_id, app_id, ciphertext)
		VALUES ($1, $3, $4, '\x02'::bytea), ($2, $3, $4, '\x03'::bytea)`, referenced, orphan, account.ID, appA.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO edge_rules (account_id, app_id, match_host, kind, action)
		VALUES ($1, $2, 'a.example.com', 'headers', jsonb_build_object('kind', 'headers', 'headers',
		  jsonb_build_object('request_headers', jsonb_build_array(
		    jsonb_build_object('name', 'Authorization', 'action', 'set', 'secret', true, 'secret_id', $3::text)))))`,
		account.ID, appA.ID, referenced); err != nil {
		t.Fatal(err)
	}
	// Jobs (slice 3j-2b): a job's lease and its own registry credential.
	jobID := uuid.NewString()
	if _, err := conn.Exec(ctx, `INSERT INTO jobs (id, account_id, kind, name, image_ref, ram_mb, task_timeout_s,
		max_parallelism, retry_max, command, image_materialization_lease_owner, image_materialization_lease_until)
		VALUES ($1, $2, 'batch', 'nightly', 'ghcr.io/team/job:v1', 256, 60, 1, 0, '{run}', 'compute-7/claim',
		now() + interval '5 minutes')`, jobID, account.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `RESET session_replication_role`); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertJobRegistryCredential(ctx, account.ID, jobID, "ghcr.io", "job-robot", []byte("job-sealed")); err != nil {
		t.Fatal(err)
	}
	if user, sealed, err := store.JobRegistryCredential(ctx, jobID, "ghcr.io"); err != nil || user != "job-robot" || string(sealed) != "job-sealed" {
		t.Fatalf("job registry credential = %q %q %v", user, sealed, err)
	}
	if _, _, err := store.JobRegistryCredential(ctx, jobID, "registry.example.com"); !errors.Is(err, secretd.ErrUnknownRegistryCredential) {
		t.Fatalf("job credential for another registry = %v", err)
	}
	if owner, until, err := store.JobMaterializationLease(ctx, jobID); err != nil || owner != "compute-7/claim" || !until.After(time.Now()) {
		t.Fatalf("job lease = %q %v %v", owner, until, err)
	}
	if _, _, err := store.JobMaterializationLease(ctx, uuid.NewString()); !errors.Is(err, secretd.ErrUnknownJob) {
		t.Fatalf("unknown job lease = %v", err)
	}
	node, err := st.ComputeNodeByName(ctx, state.DefaultLocalNodeName)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RecordJobOpen(ctx, node.ID, jobID, "grant"); err != nil {
		t.Fatalf("record job open: %v", err)
	}
	var jobAudits int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM secret_open_audit WHERE job_id = $1 AND app_id IS NULL`, jobID).Scan(&jobAudits); err != nil || jobAudits != 1 {
		t.Fatalf("job audit rows = %d, %v", jobAudits, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO secret_open_audit (node_id, app_id, job_id, via, entries) VALUES ($1, $2, $3, 'grant', 1)`,
		node.ID, appA.ID, jobID); err == nil {
		t.Fatal("an audit row naming both an app and a job was accepted")
	}
	// Builds (slice 3j-3): the build's app, state and recorded node.
	buildDep, err := st.CreateDeployment(ctx, state.Deployment{AppID: appA.ID, Kind: state.DeploymentKindTarball, Status: state.DeployPending, SourcePath: "/spool/b.tar.gz"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.CreateBuild(ctx, buildDep.ID, state.DeploymentKindTarball, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if run, err := store.BuildRunner(ctx, b.ID); err != nil || run.AppID != appA.ID || run.Running || run.Node != "" || run.ScopeRecorded {
		t.Fatalf("queued build = %+v, %v", run, err)
	}
	if _, err := st.ClaimQueuedBuild(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordBuildNode(ctx, b.ID, "compute-7"); err != nil {
		t.Fatal(err)
	}
	if run, err := store.BuildRunner(ctx, b.ID); err != nil || run.AppID != appA.ID || !run.Running || run.Node != "compute-7" ||
		time.Since(run.StartedAt) > time.Minute {
		t.Fatalf("running build = %+v, %v", run, err)
	}
	for _, id := range []string{uuid.NewString(), "not-a-uuid"} {
		if _, err := store.BuildRunner(ctx, id); !errors.Is(err, secretd.ErrUnknownBuild) {
			t.Errorf("build %q = %v, want ErrUnknownBuild", id, err)
		}
	}
	// Slice 3j-4: the deployment's recorded registry scope.
	scopedDep, err := st.CreateDeployment(ctx, state.Deployment{AppID: appA.ID, Kind: state.DeploymentKindTarball, Status: state.DeployPending,
		SourcePath: "/spool/s.tar.gz", BuildRegistryScope: []string{"ghcr.io/acme/base"}})
	if err != nil {
		t.Fatal(err)
	}
	scoped, err := st.CreateBuild(ctx, scopedDep.ID, state.DeploymentKindTarball, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if run, err := store.BuildRunner(ctx, scoped.ID); err != nil || !run.ScopeRecorded || len(run.Scope) != 1 || run.Scope[0] != "ghcr.io/acme/base" {
		t.Fatalf("scoped build = %+v, %v", run, err)
	}
	// Slice 3c-1: the build secrets its Dockerfile options declare; options
	// the deployment froze win over the app's.
	if run, err := store.BuildRunner(ctx, scoped.ID); err != nil || len(run.Secrets) != 0 {
		t.Fatalf("build without options = %+v, %v", run, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE apps SET manifest = manifest || '{"dockerfile_build":{"secrets":[{"id":"npm","secret":"NPM_TOKEN"}]}}' WHERE id = $1`, appA.ID); err != nil {
		t.Fatal(err)
	}
	if run, err := store.BuildRunner(ctx, scoped.ID); err != nil || strings.Join(run.Secrets, ",") != "NPM_TOKEN" {
		t.Fatalf("build secrets of the app = %+v, %v", run, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE deployments SET inferred_profile = '{"version":"v1","dockerfile_build":{"secrets":[{"id":"pip","secret":"PIP_TOKEN"}]}}' WHERE id = $1`, scopedDep.ID); err != nil {
		t.Fatal(err)
	}
	if run, err := store.BuildRunner(ctx, scoped.ID); err != nil || strings.Join(run.Secrets, ",") != "PIP_TOKEN" {
		t.Fatalf("build secrets of the deployment = %+v, %v", run, err)
	}
	if sealed, err := store.EdgeHeaderSecret(ctx, appA.ID, referenced); err != nil || len(sealed) != 1 || sealed[0] != 2 {
		t.Fatalf("referenced edge header value = %x, %v", sealed, err)
	}
	for name, args := range map[string][2]string{
		"orphaned value":      {appA.ID, orphan},
		"another app's value": {appB.ID, referenced},
		"bad value id":        {appA.ID, "not-a-uuid"},
	} {
		if _, err := store.EdgeHeaderSecret(ctx, args[0], args[1]); !errors.Is(err, secretd.ErrUnknownEdgeHeaderSecret) {
			t.Errorf("%s = %v", name, err)
		}
	}
	if kind, cfg, err := store.TriggerConfig(ctx, appA.ID, triggerID); err != nil || kind != "kafka" || !strings.Contains(string(cfg), "orders") {
		t.Fatalf("own trigger = %s %s %v", kind, cfg, err)
	}
	if _, _, err := store.TriggerConfig(ctx, appB.ID, triggerID); !errors.Is(err, secretd.ErrUnknownTrigger) {
		t.Fatalf("another app's trigger = %v", err)
	}
	if app, sealed, err := store.CaptureKey(ctx, captureID); err != nil || app != appA.ID || len(sealed) != 1 {
		t.Fatalf("capture key = %s %x %v", app, sealed, err)
	}
	if _, _, err := store.CaptureKey(ctx, uuid.NewString()); !errors.Is(err, secretd.ErrUnknownCapture) {
		t.Fatalf("unknown capture = %v", err)
	}
	if _, _, err := store.CaptureKey(ctx, "not-a-uuid"); !errors.Is(err, secretd.ErrUnknownCapture) {
		t.Fatalf("bad capture id = %v", err)
	}
	// Slice 3d-3: a sealed park snapshot's key resolves through its
	// deployment's app; a delete-pending one does not.
	snapToken := uuid.NewString()
	snap, err := st.CreateSnapshot(ctx, state.Snapshot{DeploymentID: scopedDep.ID, FCVersion: "fc-1", MemBytes: 1, DiskBytes: 1,
		StorageKey: state.SnapshotCaptureMemKey(scopedDep.ID, state.SnapshotTierInit, snapToken), Tier: state.SnapshotTierInit,
		SealedKey: []byte{7}, SealedCaptureID: snapToken})
	if err != nil {
		t.Fatal(err)
	}
	if app, sealed, err := store.CaptureKey(ctx, snapToken); err != nil || app != appA.ID || len(sealed) != 1 || sealed[0] != 7 {
		t.Fatalf("snapshot capture key = %s %x %v", app, sealed, err)
	}
	if _, err := pool.Exec(ctx, `update snapshots set delete_pending = true where id = $1`, snap.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CaptureKey(ctx, snapToken); !errors.Is(err, secretd.ErrUnknownCapture) {
		t.Fatalf("delete-pending snapshot capture key = %v", err)
	}
}
