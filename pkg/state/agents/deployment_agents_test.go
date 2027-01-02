package agents_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	shopApp = "a0000000-0000-4000-8000-000000000001"
	docsApp = "a0000000-0000-4000-8000-000000000002"
)

// deployFixture has two apps of the account.
func deployFixture(t *testing.T) (*pgxpool.Pool, *agents.Store) {
	t.Helper()
	pool := open(t)
	if _, err := pool.Exec(context.Background(), `INSERT INTO apps (id, account_id, slug) VALUES ($1,$3,'shop'), ($2,$3,'docs')`,
		shopApp, docsApp, account); err != nil {
		t.Fatal(err)
	}
	return pool, agents.New(pool)
}

func declared(prompt string) []agents.DeployedAgent {
	v := spec()
	v.PromptTemplate = prompt
	return []agents.DeployedAgent{{Name: "triage", Description: "PR triage", Spec: v}}
}

func resolve(t *testing.T, s *agents.Store, app, prompt string) int {
	t.Helper()
	pins, err := s.ResolveDeployment(context.Background(), agents.DeployTarget{AccountID: account, AppID: app, Scope: "default"}, declared(prompt), 10)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	return pins["triage"]
}

// deployment inserts a deployment of shopApp and returns its id. An empty
// pins leaves the column out, as an insert that does not know it.
func deployment(t *testing.T, pool *pgxpool.Pool, pins, status, rollout string, traffic int) string {
	t.Helper()
	var id string
	err := pool.QueryRow(context.Background(), `INSERT INTO deployments (app_id, status, traffic_percent, rollout_state, agents, created_at)
		VALUES ($1,$2,$3,$4,nullif($5,'')::jsonb,clock_timestamp()) RETURNING id::text`, shopApp, status, traffic, rollout, pins).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func setDeployment(t *testing.T, pool *pgxpool.Pool, id, status, rollout string, traffic int) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `UPDATE deployments SET status=$2, rollout_state=$3, traffic_percent=$4 WHERE id=$1`,
		id, status, rollout, traffic); err != nil {
		t.Fatal(err)
	}
}

func admitVersion(t *testing.T, s *agents.Store, deploymentID string) int {
	t.Helper()
	return admit(t, s, agents.Admission{DeploymentID: deploymentID}).AgentVersion
}

// adr: 20261223120000 §2 — a run follows the app's release: it stays on the
// old version while a rollout is under way, moves when the rollout holds all
// traffic, and moves back with a rollback.
func TestReleasedAgentVersionFollowsTheApp(t *testing.T) {
	pool, s := deployFixture(t)
	if v := resolve(t, s, shopApp, "one"); v != 1 {
		t.Fatalf("first version %d", v)
	}
	if _, _, err := s.AdmitRun(context.Background(), agents.Admission{AccountID: account, Agent: "triage", Trigger: "api", Limits: roomy}); !errors.Is(err, agents.ErrNotReleased) {
		t.Fatalf("run before a release: %v", err)
	}
	first := deployment(t, pool, `{"triage":1}`, "live", "complete", 100)
	if v := admitVersion(t, s, ""); v != 1 {
		t.Fatalf("after the first release: version %d", v)
	}
	if v := resolve(t, s, shopApp, "two"); v != 2 {
		t.Fatalf("second version %d", v)
	}
	second := deployment(t, pool, `{"triage":2}`, "live", "rolling_out", 60)
	setDeployment(t, pool, first, "live", "complete", 40)
	if v := admitVersion(t, s, ""); v != 1 {
		t.Fatalf("during the canary: version %d, want the one it started from", v)
	}
	if v := admitVersion(t, s, second); v != 2 {
		t.Fatalf("the canary's own workflow: version %d, want its pin", v)
	}
	setDeployment(t, pool, second, "live", "complete", 100)
	setDeployment(t, pool, first, "superseded", "complete", 0)
	if v := admitVersion(t, s, ""); v != 2 {
		t.Fatalf("after the release: version %d", v)
	}
	setDeployment(t, pool, first, "live", "complete", 100)
	setDeployment(t, pool, second, "superseded", "complete", 0)
	if v := admitVersion(t, s, ""); v != 1 {
		t.Fatalf("after the rollback: version %d", v)
	}
}

// adr: 20261223120000 §2 — the same content is one version, also when two
// deploys make it at the same time and when an old version comes back.
func TestResolveDeploymentReusesTheVersion(t *testing.T) {
	_, s := deployFixture(t)
	var wg sync.WaitGroup
	got := make([]int, 6)
	errs := make([]error, len(got))
	for i := range got {
		wg.Go(func() {
			pins, err := s.ResolveDeployment(context.Background(), agents.DeployTarget{AccountID: account, AppID: shopApp, Scope: "default"}, declared("one"), 10)
			got[i], errs[i] = pins["triage"], err
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil || !reflect.DeepEqual(got, []int{1, 1, 1, 1, 1, 1}) {
		t.Fatalf("concurrent deploys of one content: %v %v", got, err)
	}
	if two, back := resolve(t, s, shopApp, "two"), resolve(t, s, shopApp, "one"); two != 2 || back != 1 {
		t.Fatalf("changed content got %d, reverted content got %d", two, back)
	}
}

// adr: 20261223120000 §3 — one app manages an agent: another app, the API
// and a delete of a released agent are refused, and the app's deletion
// frees the name.
func TestManagedAgentOwnership(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	resolve(t, s, shopApp, "one")
	docs := agents.DeployTarget{AccountID: account, AppID: docsApp, Scope: "default"}
	var managed *agents.ManagedError
	if _, err := s.ResolveDeployment(ctx, docs, declared("one"), 10); !errors.As(err, &managed) || managed.App != "shop" {
		t.Fatalf("a second app: %v", err)
	}
	if _, _, err := s.AddVersion(ctx, account, "triage", spec(), 10); !errors.As(err, &managed) || managed.App != "shop" {
		t.Fatalf("a version over the API: %v", err)
	}
	deployment(t, pool, `{"triage":1}`, "live", "complete", 100)
	if err := s.DeleteAgent(ctx, account, "triage"); !errors.Is(err, agents.ErrReleased) {
		t.Fatalf("delete of a released agent: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE apps SET status='deleted' WHERE id=$1`, shopApp); err != nil {
		t.Fatal(err)
	}
	if pins, err := s.ResolveDeployment(ctx, docs, declared("one"), 10); err != nil || pins["triage"] != 1 {
		t.Fatalf("after the app's deletion: %v %v", pins, err)
	}
	if _, _, err := s.CreateAgent(ctx, account, "by-hand", "", spec(), 10); err != nil {
		t.Fatal(err)
	}
	hand := declared("one")
	hand[0].Name = "by-hand"
	var unmanaged *agents.UnmanagedError
	if _, err := s.ResolveDeployment(ctx, docs, hand, 10); !errors.As(err, &unmanaged) {
		t.Fatalf("an agent made through the API: %v", err)
	}
	third := declared("one")
	third[0].Name = "third"
	var limit *agents.LimitError
	if _, err := s.ResolveDeployment(ctx, docs, third, 2); !errors.As(err, &limit) || limit.Limit != "AgentsPerAccount" {
		t.Fatalf("over the agent limit: %v", err)
	}
}

// adr: 20261223120000 §2 — a preview adds a version of its production app's
// agent and changes neither the live version nor the description.
func TestPreviewDeploymentLeavesTheReleaseAlone(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	resolve(t, s, shopApp, "one")
	deployment(t, pool, `{"triage":1}`, "live", "complete", 100)
	preview := declared("two")
	preview[0].Description = "from a pull request"
	pins, err := s.ResolveDeployment(ctx, agents.DeployTarget{AccountID: account, AppID: shopApp, Scope: "default", Preview: true}, preview, 10)
	if err != nil || pins["triage"] != 2 {
		t.Fatalf("preview pins %v %v", pins, err)
	}
	agent, _, err := s.Agent(ctx, account, "triage")
	if err != nil || agent.Description != "PR triage" {
		t.Fatalf("description %q %v", agent.Description, err)
	}
	if v := admitVersion(t, s, ""); v != 1 {
		t.Fatalf("live version %d after a preview", v)
	}
	if v := resolve(t, s, shopApp, "two"); v != 2 {
		t.Fatalf("the merge made version %d, want the preview's", v)
	}
}

// adr: 20261223120000 §1 — integrations and buckets are named; an unknown or
// ambiguous name is refused.
func TestResolveDeploymentNames(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	const integration, twin = "c0000000-0000-4000-8000-000000000001", "c0000000-0000-4000-8000-000000000002"
	const bucket = "b0000000-0000-4000-8000-000000000001"
	if _, err := pool.Exec(ctx, `INSERT INTO outbound_integrations (id, account_id, owner_kind, ai_provider, name) VALUES ($1,$2,'customer','openai','main')`, integration, account); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO object_buckets (id, account_id, app_id, name, scope) VALUES ($1,$2,$3,'reports','default')`, bucket, account, shopApp); err != nil {
		t.Fatal(err)
	}
	target := agents.DeployTarget{AccountID: account, AppID: shopApp, Scope: "default"}
	named := func(model, bucketName string) []agents.DeployedAgent {
		d := declared("one")
		d[0].Spec.Integrations = map[string]string{"openai": model}
		d[0].Spec.Deliveries = []agents.Delivery{{Type: api.AgentDeliveryBucket, Bucket: bucketName, Prefix: "runs/"}}
		return d
	}
	if _, err := s.ResolveDeployment(ctx, target, named("main", "reports"), 10); err != nil {
		t.Fatal(err)
	}
	version, err := s.Version(ctx, account, "triage", 1)
	if err != nil || version.Integrations["openai"] != integration || version.Deliveries[0].Bucket != bucket {
		t.Fatalf("stored version %+v %v", version, err)
	}
	var ref *agents.ReferenceError
	if _, err := s.ResolveDeployment(ctx, target, named("other", "reports"), 10); !errors.As(err, &ref) || ref.Name != "other" || ref.Ambiguous {
		t.Fatalf("unknown integration: %v", err)
	}
	if _, err := s.ResolveDeployment(ctx, target, named("main", "gone"), 10); !errors.As(err, &ref) || ref.Kind != agents.ReferenceBucket {
		t.Fatalf("unknown bucket: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO outbound_integrations (id, account_id, owner_kind, ai_provider, name) VALUES ($1,$2,'customer','openai','main')`, twin, account); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveDeployment(ctx, target, named("main", "reports"), 10); !errors.As(err, &ref) || !ref.Ambiguous {
		t.Fatalf("ambiguous integration: %v", err)
	}
}

// adr: 20261223120000 §2 — an insert that names no pins carries the released
// ones, an explicit empty set does not, and pins never change.
func TestDeploymentAgentsGuard(t *testing.T) {
	pool, _ := deployFixture(t)
	ctx := context.Background()
	pins := func(id string) (got string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT agents::text FROM deployments WHERE id=$1`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := pins(deployment(t, pool, "", "pending", "pending", 0)); got != `{}` {
		t.Fatalf("nothing released: %s", got)
	}
	released := deployment(t, pool, `{"triage": 3}`, "live", "complete", 100)
	if got := pins(deployment(t, pool, "", "pending", "pending", 0)); got != `{"triage": 3}` {
		t.Fatalf("carried forward: %s", got)
	}
	if got := pins(deployment(t, pool, `{}`, "pending", "pending", 0)); got != `{}` {
		t.Fatalf("declares none: %s", got)
	}
	if _, err := pool.Exec(ctx, `UPDATE deployments SET agents='{"triage": 4}' WHERE id=$1`, released); err == nil {
		t.Fatal("a deployment's pins changed")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO compute_node_db_logins (login, node_name) VALUES (session_user, 'node-1')`); err != nil {
		t.Fatal(err)
	}
	if got := pins(deployment(t, pool, `{"triage": 9}`, "pending", "pending", 0)); got != `{"triage": 3}` {
		t.Fatalf("a compute node chose its pins: %s", got)
	}
}

// adr: 20261223120000 §4 — a webhook trigger names one of the app's own
// endpoints, and one that no person bound to another workflow.
func TestResolveDeploymentEndpoints(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	const crm, taken = "e0000000-0000-4000-8000-000000000001", "e0000000-0000-4000-8000-000000000002"
	if _, err := pool.Exec(ctx, `INSERT INTO inbound_webhook_endpoints (id, app_id, account_id, name, provider)
		VALUES ($1,$3,$5,'crm','generic'), ($2,$3,$5,'taken','stripe'), (gen_random_uuid(),$4,$5,'docs-only','generic')`,
		crm, taken, shopApp, docsApp, account); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO workflow_webhook_bindings VALUES ($1,'orders')`, taken); err != nil {
		t.Fatal(err)
	}
	resolveEndpoint := func(name string) (int, error) {
		trigger, err := api.NewAgentWebhookTrigger("triage", 1, name, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		d := declared("one")
		d[0].Spec.Triggers = []api.AgentTrigger{trigger}
		pins, err := s.ResolveDeployment(ctx, agents.DeployTarget{AccountID: account, AppID: shopApp, Scope: "default"}, d, 10)
		return pins["triage"], err
	}
	first, err := resolveEndpoint("crm")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := resolveEndpoint("crm"); err != nil || again != first {
		t.Fatalf("the same trigger made version %d after %d: %v", again, first, err)
	}
	var source string
	if err := pool.QueryRow(ctx, `SELECT triggers->0->'workflow'->'trigger'->>'source' FROM agent_versions WHERE version=$1`, first).Scan(&source); err != nil || source != "gregale.inbound.generic."+crm {
		t.Fatalf("source %q %v", source, err)
	}
	if plain := resolve(t, s, shopApp, "one"); plain == first {
		t.Fatal("removing a trigger kept the version")
	}
	var missing *agents.ReferenceError
	for _, name := range []string{"nope", "docs-only"} {
		if _, err := resolveEndpoint(name); !errors.As(err, &missing) || missing.Kind != agents.ReferenceEndpoint {
			t.Errorf("%s: %v", name, err)
		}
	}
	var bound *agents.EndpointBoundError
	if _, err := resolveEndpoint("taken"); !errors.As(err, &bound) || bound.Workflow != "orders" {
		t.Errorf("bound endpoint: %v", err)
	}
}

// adr: 20261226200000 §6 — code can use a secret group only while the group is
// linked to the agent's app or its project, and the version keeps the app that
// Gregale chose.
func TestResolveDeploymentSecrets(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	const live, test, project = "d0000000-0000-4000-8000-000000000001", "d0000000-0000-4000-8000-000000000002", "d0000000-0000-4000-8000-000000000003"
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE secret_groups (id uuid PRIMARY KEY, account_id uuid NOT NULL, name text NOT NULL);
		CREATE TABLE secret_group_values (group_id uuid NOT NULL, account_id uuid NOT NULL, key text NOT NULL);
		CREATE TABLE secret_group_links (group_id uuid NOT NULL, account_id uuid NOT NULL, project_id uuid, app_id uuid)`)
	exec(`INSERT INTO secret_groups (id, account_id, name) VALUES ($1,$3,'payments'), ($2,$3,'payments-test')`, live, test, account)
	exec(`INSERT INTO secret_group_values (group_id, account_id, key) VALUES ($1,$3,'KEY'), ($2,$3,'KEY')`, live, test, account)
	exec(`ALTER TABLE apps ADD COLUMN IF NOT EXISTS project_id uuid`)
	exec(`UPDATE apps SET project_id=$2 WHERE id=$1`, shopApp, project)
	withSecret := func(key string) []agents.DeployedAgent {
		d := declared("one")
		d[0].Spec.Egress = &api.AgentEgress{AppID: docsApp, Allow: []string{"docs.example.com"}, Secrets: []api.AgentSecret{{Env: "KEY",
			From:     api.SandboxCredentialSecret{Group: "payments", Key: key},
			TestFrom: &api.SandboxCredentialSecret{Group: "payments-test", Key: "KEY"}, Hosts: []string{"api.example.com"}}}}
		return d
	}
	target := agents.DeployTarget{AccountID: account, AppID: shopApp, Scope: "default"}
	refused := func(target agents.DeployTarget, key, name string) {
		t.Helper()
		var ref *agents.ReferenceError
		if _, err := s.ResolveDeployment(ctx, target, withSecret(key), 10); !errors.As(err, &ref) || ref.Kind != agents.ReferenceSecret || ref.Name != name {
			t.Fatalf("got %v, want %s refused", err, name)
		}
	}
	refused(target, "KEY", "payments/KEY")
	exec(`INSERT INTO secret_group_links (group_id, account_id, app_id) VALUES ($1,$2,$3)`, live, account, shopApp)
	refused(target, "KEY", "payments-test/KEY")
	exec(`INSERT INTO secret_group_links (group_id, account_id, project_id) VALUES ($1,$2,$3)`, test, account, project)
	refused(target, "OTHER", "payments/OTHER")
	refused(agents.DeployTarget{AccountID: account, AppID: docsApp, Scope: "default"}, "KEY", "payments/KEY")
	if _, err := s.ResolveDeployment(ctx, target, withSecret("KEY"), 10); err != nil {
		t.Fatal(err)
	}
	v, err := s.Version(ctx, account, "triage", 1)
	if err != nil || v.Egress == nil || v.Egress.AppID != shopApp || len(v.Egress.Secrets) != 1 || v.Egress.Allow[0] != "docs.example.com" {
		t.Fatalf("stored egress %+v %v", v.Egress, err)
	}
	dep := deployment(t, pool, `{"triage":1}`, "snapshotting", "pending", 0)
	if exposed, err := s.DeploymentExposedSecrets(ctx, dep); err != nil || len(exposed) != 0 {
		t.Fatalf("a brokered secret is listed as exposed: %+v %v", exposed, err)
	}
	exec(`UPDATE agent_versions SET egress=jsonb_set(egress,'{secrets,0,exposed}','true') WHERE egress IS NOT NULL`)
	if exposed, err := s.DeploymentExposedSecrets(ctx, dep); err != nil || len(exposed) != 1 || exposed[0].Agent != "triage" || !slices.Equal(exposed[0].Secrets, []string{"KEY (payments/KEY)"}) {
		t.Fatalf("exposed %+v %v", exposed, err)
	}
}
