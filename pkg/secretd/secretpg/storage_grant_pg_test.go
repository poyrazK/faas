//go:build !no_pg

// adr: 20261117190000
package secretpg_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/secretd"
	"github.com/onebox-faas/faas/pkg/secretd/secretpg"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// The placement lookups behind GrantStorageObjects, and its audit.
func TestStorageGrantStoreOnPostgres(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	st := state.NewPgStore(pool)
	store := secretpg.New(pool, st)
	ctx := t.Context()

	newNode := func(prefix string) state.ComputeNode {
		t.Helper()
		n, err := st.CreateComputeNode(ctx, state.ComputeNode{
			Name: prefix + uuid.NewString()[:8], TargetURL: "unix:///run/faas/vmmd.sock",
			VPCPUs: 4, VCPUBudget: 160, MemMB: 8192, AdmissionCeilingMB: 8192, MaxConcurrency: 16, Active: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	node, other := newNode("grant-"), newNode("grant-other-")
	account, err := st.CreateAccount(ctx, uuid.NewString()+"@grants.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := st.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "grants-" + uuid.NewString()[:8], RAMMB: 128, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, Status: state.DeployLive, ImageDigest: "sha256:grants"})
	if err != nil {
		t.Fatal(err)
	}

	if got, err := store.DeploymentApp(ctx, dep.ID); err != nil || got != app.ID {
		t.Fatalf("deployment app = %q, %v", got, err)
	}
	if _, err := store.DeploymentApp(ctx, uuid.NewString()); !errors.Is(err, secretd.ErrUnknownDeployment) {
		t.Fatalf("unknown deployment = %v", err)
	}

	// An instance that is not over places the app; a stopped one does not.
	instance := uuid.NewString()
	if _, err := pool.Exec(ctx, `insert into instances (id, app_id, deployment_id, state, ram_mb, node_id) values ($1, $2, $3, 'parked', 128, $4)`,
		instance, app.ID, dep.ID, node.ID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		node string
		want bool
	}{{node.ID, true}, {other.ID, false}} {
		if ok, err := store.NodeRunsApp(ctx, app.ID, tc.node); err != nil || ok != tc.want {
			t.Errorf("node %s runs app = %v, %v; want %v", tc.node, ok, err, tc.want)
		}
	}
	if _, err := pool.Exec(ctx, `update instances set state = 'stopped', terminal_at = now() where id = $1`, instance); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.NodeRunsApp(ctx, app.ID, node.ID); err != nil || ok {
		t.Errorf("stopped instance still places the app: %v, %v", ok, err)
	}

	// A running build the node claimed.
	build := uuid.NewString()
	if _, err := pool.Exec(ctx, `insert into builds (id, deployment_id, kind, source_bytes, status, started_at) values ($1, $2, 'dockerfile', 1, 'running', now())`,
		build, dep.ID); err != nil {
		t.Fatal(err)
	}
	// A shared login records the claiming node the way builderd does.
	if err := st.RecordBuildNode(ctx, build, node.Name); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.NodeBuildsDeployment(ctx, dep.ID, node.Name, time.Now().Add(-time.Hour)); err != nil || !ok {
		t.Errorf("claimed build = %v, %v", ok, err)
	}
	if ok, err := store.NodeBuildsDeployment(ctx, dep.ID, other.Name, time.Now().Add(-time.Hour)); err != nil || ok {
		t.Errorf("another node's build = %v, %v", ok, err)
	}
	if ok, err := store.NodeBuildsDeployment(ctx, dep.ID, node.Name, time.Now().Add(time.Hour)); err != nil || ok {
		t.Errorf("a build started before the window = %v, %v", ok, err)
	}

	// A shared image is written only while the node that reserved it builds it.
	shared, err := st.SharedImageLayerReserve(ctx, state.SharedImageIdentity{Repository: "registry.example/tool",
		Digest: "sha256:" + strings.Repeat("a", 64), Plan: api.PlanPro, Format: 1, GuestInitDigest: "sha256:v1"}, node.Name)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.NodeBuildsSharedImage(ctx, shared.ID, node.Name); err != nil || !ok {
		t.Errorf("reserved shared image = %v, %v", ok, err)
	}
	if ok, err := store.NodeBuildsSharedImage(ctx, shared.ID, other.Name); err != nil || ok {
		t.Errorf("another node's shared image = %v, %v", ok, err)
	}
	if err := st.SharedImageLayerPublish(ctx, shared); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.NodeBuildsSharedImage(ctx, shared.ID, node.Name); err != nil || ok {
		t.Errorf("published shared image = %v, %v", ok, err)
	}

	// Malformed ids place nothing.
	if ok, err := store.NodeRunsApp(ctx, "not-a-uuid", node.ID); err != nil || ok {
		t.Errorf("malformed app = %v, %v", ok, err)
	}
	if ok, err := store.NodeRunsSandboxOf(ctx, account.ID, node.ID); err != nil || ok {
		t.Errorf("no sandbox session = %v, %v", ok, err)
	}
	// A session placed on the node but not yet up (placed_node_id), then
	// up (node_id); a closed one places nothing.
	session := uuid.NewString()
	if _, err := pool.Exec(ctx, `insert into sandbox_sessions (id, account_id, preset, ram_mb, idle_timeout_sec, expires_at, state, placed_node_id)
		values ($1, $2, 'base', 512, 60, now() + interval '1 hour', 'starting', $3)`, session, account.ID, node.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.NodeRunsSandboxOf(ctx, account.ID, node.ID); err != nil || !ok {
		t.Errorf("placed session = %v, %v", ok, err)
	}
	if ok, err := store.NodeRunsSandboxOf(ctx, account.ID, other.ID); err != nil || ok {
		t.Errorf("another node's session = %v, %v", ok, err)
	}
	// The session boots a template the app builds: its node may read the
	// app's layer.
	template := uuid.NewString()
	if _, err := pool.Exec(ctx, `insert into sandbox_templates (id, account_id, name, app_id) values ($1, $2, 'tpl', $3)`,
		template, account.ID, app.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.NodeRunsSandboxTemplateOf(ctx, app.ID, node.ID); err != nil || ok {
		t.Errorf("template before the session names it = %v, %v", ok, err)
	}
	if _, err := pool.Exec(ctx, `update sandbox_sessions set template_id = $2 where id = $1`, session, template); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.NodeRunsSandboxTemplateOf(ctx, app.ID, node.ID); err != nil || !ok {
		t.Errorf("session's template = %v, %v", ok, err)
	}
	if _, err := pool.Exec(ctx, `update sandbox_sessions set state = 'resuming', kind = 'persistent' where id = $1`, session); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.NodeRunsSandboxTemplateOf(ctx, app.ID, node.ID); err != nil || !ok {
		t.Errorf("resuming session's template = %v, %v", ok, err)
	}
	if ok, err := store.NodeRunsSandboxTemplateOf(ctx, app.ID, other.ID); err != nil || ok {
		t.Errorf("another node's session template = %v, %v", ok, err)
	}
	templateRootfs := storagekey.AppLayer("sbt-0123456789ab", uuid.NewString())
	jobID := uuid.NewString()
	jobRootfs := storagekey.JobLayerAttempt(jobID, uuid.NewString())
	if _, err := pool.Exec(ctx, `update sandbox_sessions set requires_app_read = true, pinned_template_rootfs_key = $2, lease_token = 'test', lease_expires_at = now()+interval '1 minute' where id = $1`, session, templateRootfs); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `delete from sandbox_templates where id = $1`, template); err != nil {
		t.Fatal(err)
	}
	if got, err := store.SandboxTemplateBootOwner(ctx, templateRootfs, node.ID); err != nil || got != account.ID {
		t.Errorf("resuming pinned template with no template or deployment row = %q, %v", got, err)
	}
	if got, err := store.SandboxTemplateBootOwner(ctx, templateRootfs, other.ID); err != nil || got != "" {
		t.Errorf("another node got pinned template placement = %q, %v", got, err)
	}
	if _, err := pool.Exec(ctx, `update sandbox_sessions set pinned_template_rootfs_key = null, pinned_registry_rootfs_key = $2 where id = $1`, session, jobRootfs); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		node string
		key  string
		want bool
	}{
		{"resuming after the job is deleted", node.ID, jobRootfs, true},
		{"another revision", node.ID, storagekey.JobLayerAttempt(jobID, uuid.NewString()), false},
		{"another node", other.ID, jobRootfs, false},
		{"write without a read key", node.ID, "", false},
	} {
		if ok, err := store.NodeRunsJob(ctx, jobID, tc.node, tc.key); err != nil || ok != tc.want {
			t.Errorf("%s = %v, %v; want %v", tc.name, ok, err, tc.want)
		}
	}
	if _, err := pool.Exec(ctx, `update sandbox_sessions set state = 'ready', node_id = $2, instance_id = 'new-instance' where id = $1`,
		session, other.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.NodeRunsJob(ctx, jobID, node.ID, jobRootfs); err != nil || ok {
		t.Errorf("old placement after the session is ready = %v, %v", ok, err)
	}
	if ok, err := store.NodeRunsJob(ctx, jobID, other.ID, jobRootfs); err != nil || !ok {
		t.Errorf("live placement after the session is ready = %v, %v", ok, err)
	}
	if _, err := pool.Exec(ctx, `update sandbox_sessions set lease_expires_at = now() where id = $1`, session); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.NodeRunsJob(ctx, jobID, other.ID, jobRootfs); err != nil || ok {
		t.Errorf("expired sandbox placement = %v, %v", ok, err)
	}
	if _, err := pool.Exec(ctx, `update sandbox_sessions set state = 'closed', closed_at = now() where id = $1`, session); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.NodeRunsSandboxOf(ctx, account.ID, node.ID); err != nil || ok {
		t.Errorf("closed session = %v, %v", ok, err)
	}
	sandboxVolumeGrants(t, pool, store, account.ID, node.ID, other.ID)
	agentFileGrants(t, pool, store, account.ID, app.ID, node, other)
	if ok, err := store.NodeRunsJob(ctx, jobID, other.ID, jobRootfs); err != nil || ok {
		t.Errorf("closed session boot placement = %v, %v", ok, err)
	}

	// The audit appends; refuses a bad subject class (platform and
	// build_output are valid since 20261124135843100).
	if err := store.RecordStorageGrant(ctx, secretd.StorageGrantRecord{NodeID: node.ID, Class: "deployment", SubjectID: dep.ID,
		AppID: app.ID, Access: "read", Objects: 3}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, `select objects from storage_grant_audit where node_id = $1 and subject_id = $2`, node.ID, dep.ID).Scan(&n); err != nil || n != 3 {
		t.Fatalf("audit row objects = %d, %v", n, err)
	}
	if err := store.RecordStorageGrant(ctx, secretd.StorageGrantRecord{NodeID: node.ID, Class: "unknown_class", SubjectID: dep.ID,
		Access: "read", Objects: 1}); err == nil {
		t.Fatal("the audit accepted an unknown subject class")
	}
}

// sandboxVolumeGrants: a paused persistent session's node still stores its
// capture and volumes for a day, and a node picked to write a volume's files
// reaches them while the claim lasts (ADR-20261117190000 amendment 3).
func sandboxVolumeGrants(t *testing.T, pool *pgxpool.Pool, store *secretpg.Store, account, node, other string) {
	t.Helper()
	ctx := t.Context()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	session := uuid.NewString()
	exec(`insert into sandbox_sessions (id, account_id, preset, ram_mb, idle_timeout_sec, expires_at, state, node_id, kind, volume_gb, paused_at)
		values ($1, $2, 'base', 512, 60, now() + interval '1 hour', 'paused', $3, 'persistent', 1, now() - interval '23 hours')`, session, account, node)
	runs := func(node string, want bool, what string) {
		t.Helper()
		if ok, err := store.NodeRunsSandboxOf(ctx, account, node); err != nil || ok != want {
			t.Errorf("%s = %v, %v", what, ok, err)
		}
	}
	runs(node, true, "paused 23 hours ago")
	runs(other, false, "paused on another node")
	exec(`update sandbox_sessions set paused_at = now() - interval '25 hours' where id = $1`, session)
	runs(node, false, "paused 25 hours ago")

	volume, upload := uuid.NewString(), uuid.NewString()
	exec(`insert into sandbox_named_volumes (id, account_id, name, size_gb) values ($1, $2, 'data', 1)`, volume, account)
	exec(`insert into sandbox_volume_uploads (id, account_id, volume_id, path, mode, state, sha256, claimed_until, writer_node_ids)
		values ($1, $2, $3, '/a', 420, 'pending', repeat('a', 64), now() + interval '1 minute', array[$4])`, upload, account, volume, node)
	writes := func(node string, want bool, what string) {
		t.Helper()
		if ok, err := store.NodeWritesSandboxVolumeOf(ctx, account, node); err != nil || ok != want {
			t.Errorf("%s = %v, %v", what, ok, err)
		}
	}
	writes(node, true, "a picked node")
	writes(other, false, "a node not picked")
	exec(`update sandbox_volume_uploads set claimed_until = now() where id = $1`, upload)
	writes(node, false, "past the claim")
}

// agentFileGrants: the placements behind profiles, agent runs and agent
// contexts (ADR-20261117190000 amendment 4).
func agentFileGrants(t *testing.T, pool *pgxpool.Pool, store *secretpg.Store, account, app string, node, other state.ComputeNode) {
	t.Helper()
	ctx := t.Context()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	check := func(what string, want bool) func(bool, error) {
		return func(ok bool, err error) {
			t.Helper()
			if err != nil || ok != want {
				t.Errorf("%s = %v, %v; want %v", what, ok, err, want)
			}
		}
	}

	// The profile's owner need not be the session's account.
	owner, profile, session := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`insert into accounts (id, email, plan) values ($1, $2, 'pro')`, owner, owner+"@grants.test")
	exec(`insert into sandbox_browser_profiles (id, account_id, name) values ($1, $2, 'login')`, profile, owner)
	exec(`insert into sandbox_sessions (id, account_id, preset, ram_mb, idle_timeout_sec, expires_at, state, placed_node_id, browser_profile_id, browser_profile_mode)
		values ($1, $2, 'base', 512, 60, now() + interval '1 hour', 'starting', $3, $4, 'read_only')`, session, account, node.ID, profile)
	check("reader loads", true)(store.NodeHoldsBrowserProfile(ctx, owner, profile, node.ID, false))
	check("reader saves", false)(store.NodeHoldsBrowserProfile(ctx, owner, profile, node.ID, true))
	check("another owner's key", false)(store.NodeHoldsBrowserProfile(ctx, account, profile, node.ID, false))
	check("another node's profile", false)(store.NodeHoldsBrowserProfile(ctx, owner, profile, other.ID, false))
	exec(`update sandbox_sessions set browser_profile_mode = 'read_write' where id = $1`, session)
	check("writer saves", true)(store.NodeHoldsBrowserProfile(ctx, owner, profile, node.ID, true))
	exec(`update sandbox_sessions set state = 'closed', closed_at = now() where id = $1`, session)
	check("closed session's profile", false)(store.NodeHoldsBrowserProfile(ctx, owner, profile, node.ID, false))

	agent, run, digest := uuid.NewString(), uuid.NewString(), strings.Repeat("c", 64)
	exec(`insert into agents (id, account_id, name) values ($1, $2, 'fixer')`, agent, account)
	exec(`insert into agent_versions (agent_id, version, account_id, harness_image, harness_run, prompt_template, timeout_sec)
		values ($1, 1, $2, $3, '{run}', 'go', 60)`, agent, account, "build:sha256:"+digest)
	exec(`insert into agent_images (account_id, digest, app_id) values ($1, $2, $3)`, account, digest, app)
	exec(`insert into agent_runs (id, account_id, agent_id, agent_version, trigger, timeout_sec, state, node_id) values ($1, $2, $3, 1, 'api', 60, 'starting', $4)`,
		run, account, agent, node.ID)
	check("run not yet placed", false)(store.NodeRunsAgentRunOf(ctx, account, node.ID))
	exec(`update agent_runs set state = 'running' where id = $1`, run)
	check("placed run", true)(store.NodeRunsAgentRunOf(ctx, account, node.ID))
	check("another node's run", false)(store.NodeRunsAgentRunOf(ctx, account, other.ID))
	check("run's agent image", true)(store.NodeRunsAgentImageOf(ctx, app, node.ID))
	check("another node's agent image", false)(store.NodeRunsAgentImageOf(ctx, app, other.ID))
	exec(`update agent_images set digest = $2 where app_id = $1`, app, strings.Repeat("d", 64))
	check("an image the run does not use", false)(store.NodeRunsAgentImageOf(ctx, app, node.ID))

	agentContext, version := uuid.NewString(), uuid.NewString()
	exec(`insert into agent_contexts (id, account_id, name, sources) values ($1, $2, 'repo', '[]')`, agentContext, account)
	exec(`insert into agent_context_versions (id, context_id, account_id, version, digest, base_image, revisions, build_owner, build_lease_until)
		values ($1, $2, $3, 1, $4, 'base', '[]', $5, now() + interval '1 minute')`, version, agentContext, account, digest, node.Name)
	check("leased context build", true)(store.NodeBuildsAgentContextOf(ctx, account, node.Name))
	check("another node's context build", false)(store.NodeBuildsAgentContextOf(ctx, account, other.Name))
	exec(`update agent_context_versions set build_lease_until = now() where id = $1`, version)
	check("lapsed context build", false)(store.NodeBuildsAgentContextOf(ctx, account, node.Name))

	exec(`insert into agent_setups (account_id, key, scope, spec, lease_owner, lease_expires_at) values ($1, $2, 'trusted', '{}', $3, now() + interval '1 minute')`, account, digest, node.Name)
	check("leased setup build", true)(store.NodeBuildsAgentSetupOf(ctx, account, node.Name))
	check("another node's setup build", false)(store.NodeBuildsAgentSetupOf(ctx, account, other.Name))
	exec(`update agent_setups set lease_expires_at = now() where account_id = $1`, account)
	check("lapsed setup build", false)(store.NodeBuildsAgentSetupOf(ctx, account, node.Name))
}
