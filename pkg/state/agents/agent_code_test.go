// adr: 20261226200000
package agents_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentcode"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// codeFixture is an app whose agent is written in code.
type codeFixture struct {
	t    *testing.T
	pool *pgxpool.Pool
	s    *agents.Store
}

func newCodeFixture(t *testing.T) codeFixture {
	pool, s := deployFixture(t)
	return codeFixture{t: t, pool: pool, s: s}
}

// deploy pins the agent whose package has the content digest names.
func (f codeFixture) deploy(digest string) (version int, deploymentID string) {
	f.t.Helper()
	version = f.pin(digest, false)
	return version, deployment(f.t, f.pool, `{"triage":`+string(rune('0'+version))+`}`, "snapshotting", "pending", 0)
}

func (f codeFixture) pin(digest string, preview bool) int {
	f.t.Helper()
	d := agents.DeployedAgent{Name: "triage", Spec: agents.VersionSpec{PromptTemplate: agentcode.PromptTemplate, TimeoutSec: 60,
		Harness: agents.Harness{Image: "build:sha256:" + digest, Run: agentcode.RunCommand()}, Code: &agents.AgentCode{File: "agent.ts"}}}
	pins, err := f.s.ResolveDeployment(context.Background(), agents.DeployTarget{AccountID: account, AppID: shopApp, Scope: "default", Preview: preview}, []agents.DeployedAgent{d}, 10)
	if err != nil {
		f.t.Fatal(err)
	}
	return pins["triage"]
}

// build finishes the image's build, whose program and settings are bundle.
func (f codeFixture) build(digest, bundle string) {
	f.t.Helper()
	ctx := context.Background()
	app := imageApp(f.t, f.pool, "img-"+digest[:4])
	if _, err := f.s.AddImage(ctx, account, digest, app); err != nil {
		f.t.Fatal(err)
	}
	if err := f.s.SetImageBuild(ctx, account, digest, imageBuild(f.t, f.pool, app, "live", "apps/"+app+"/x.ext4")); err != nil {
		f.t.Fatal(err)
	}
	if err := f.s.SetImageDefinition(ctx, app, agentcode.Definition{JSON: `{"version":1}`, BundleDigest: bundle}); err != nil {
		f.t.Fatal(err)
	}
}

func (f codeFixture) waiting() []agents.CodeVersion {
	f.t.Helper()
	versions, err := f.s.CodeVersionsToDefine(context.Background(), 10)
	if err != nil {
		f.t.Fatal(err)
	}
	return versions
}

func (f codeFixture) define(v agents.CodeVersion, change func(*agents.VersionSpec)) error {
	return f.describe(v, "Answers", change)
}

func (f codeFixture) describe(v agents.CodeVersion, description string, change func(*agents.VersionSpec)) error {
	spec := agents.VersionSpec{PromptTemplate: agentcode.PromptTemplate, TimeoutSec: 120, RAMMB: 512,
		Harness: agents.Harness{Image: v.Image, Run: agentcode.RunCommand(), Models: map[string]string{"anthropic": "ANTHROPIC_BASE_URL"}},
		Tests:   []api.AgentTest{{Name: "refund"}}, Rollout: &api.AgentRolloutSettings{Share: 20, Runs: 10}}
	if change != nil {
		change(&spec)
	}
	return f.s.DefineCodeVersion(context.Background(), v, agents.DeployedAgent{Name: v.Agent, Description: description, Spec: spec})
}

func (f codeFixture) waits(deploymentID string) bool {
	f.t.Helper()
	var waits bool
	if err := f.pool.QueryRow(context.Background(), `SELECT deployment_waits_for_agents($1)`, deploymentID).Scan(&waits); err != nil {
		f.t.Fatal(err)
	}
	return waits
}

// A version is pinned before its settings are known, takes no run until they
// are, and gets them once.
func TestCodeVersionIsDefinedOnce(t *testing.T) {
	f, ctx := newCodeFixture(t), context.Background()
	version, dep := f.deploy(imageDigest)
	if got := f.waiting(); len(got) != 0 {
		t.Fatalf("defined before the build: %+v", got)
	}
	if _, _, err := f.s.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "triage", Version: version, Trigger: "api", Limits: roomy}); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("a pending version took a run: %v", err)
	}
	f.build(imageDigest, "bundle-1")
	got := f.waiting()
	if len(got) != 1 || got[0].Agent != "triage" || got[0].Version != version || got[0].Definition != `{"version":1}` ||
		got[0].Code != (agents.AgentCode{File: "agent.ts", AppID: shopApp, Scope: "default"}) {
		t.Fatalf("waiting %+v", got)
	}
	if code, err := f.s.DeploymentCode(ctx, dep); err != nil || len(code) != 1 || code[0] != (agents.CodeSettings{Agent: "triage"}) {
		t.Fatalf("deployment code %+v, %v", code, err)
	}
	if !f.waits(dep) {
		t.Fatal("the release does not wait for the settings")
	}
	if err := f.define(got[0], nil); err != nil {
		t.Fatal(err)
	}
	if err := f.define(got[0], func(s *agents.VersionSpec) { s.TimeoutSec = 999 }); err != nil {
		t.Fatal(err)
	}
	if code, err := f.s.DeploymentCode(ctx, dep); err != nil || len(code) != 0 || f.waits(dep) || len(f.waiting()) != 0 {
		t.Fatalf("after: %+v, %v", code, err)
	}
	run := admit(t, f.s, agents.Admission{Version: version})
	if run.AgentVersion != version || run.TimeoutSec != 120 {
		t.Fatalf("run %+v", run)
	}
	if again, _ := f.deploy(imageDigest); again != version || len(f.waiting()) != 0 {
		t.Fatalf("the same content became version %d", again)
	}
}

// Refused settings name their reason, and the next deploy tries them again.
func TestCodeVersionRefusedAndRetried(t *testing.T) {
	f, ctx := newCodeFixture(t), context.Background()
	version, dep := f.deploy(imageDigest)
	f.build(imageDigest, "bundle-1")
	v := f.waiting()[0]
	unnamed := func(s *agents.VersionSpec) { s.Integrations = map[string]string{"anthropic": ""} }
	var missing *agents.ReferenceError
	if err := f.define(v, unnamed); !errors.As(err, &missing) || missing.Name != "" || missing.Ambiguous {
		t.Fatalf("no integration: %v", err)
	}
	if err := f.s.RefuseCodeVersion(ctx, v, "agents.triage: no integration"); err != nil {
		t.Fatal(err)
	}
	if code, err := f.s.DeploymentCode(ctx, dep); err != nil || len(code) != 1 || !strings.Contains(code[0].Error, "no integration") || f.waits(dep) {
		t.Fatalf("refused: %+v, %v", code, err)
	}
	if again, _ := f.deploy(imageDigest); again != version {
		t.Fatalf("version %d", again)
	}
	retried := f.waiting()
	if len(retried) != 1 {
		t.Fatalf("not tried again: %+v", retried)
	}
	// A worker that still holds the earlier try must not refuse this one.
	if err := f.s.RefuseCodeVersion(ctx, v, "late"); err != nil || len(f.waiting()) != 1 {
		t.Fatalf("a late refusal counted: %v", err)
	}
	if err := f.define(retried[0], nil); err != nil {
		t.Fatal(err)
	}
}

// A change outside the program and its settings makes a version, but runs no
// test case again and starts no rollout.
func TestSameBundleNeedsNoTestsAndNoRollout(t *testing.T) {
	f, ctx := newCodeFixture(t), context.Background()
	release := func(digest, bundle string) (version, queued int) {
		t.Helper()
		version, dep := f.deploy(digest)
		f.build(digest, bundle)
		if err := f.define(f.waiting()[0], nil); err != nil {
			t.Fatal(err)
		}
		tests, err := f.s.QueueReleaseTests(context.Background(), dep)
		if err != nil {
			t.Fatal(err)
		}
		exec(t, f.pool, `UPDATE deployment_agent_tests SET state='passed', finished_at=now() WHERE deployment_id=$1`, dep)
		exec(t, f.pool, `UPDATE deployments SET status='superseded', traffic_percent=0 WHERE app_id=$1 AND status='live'`, shopApp)
		setDeployment(t, f.pool, dep, "live", "released", 100)
		return version, len(tests)
	}
	first, queued := release(strings.Repeat("a", 64), "bundle-1")
	if queued != 1 || admit(t, f.s, agents.Admission{}).AgentVersion != first {
		t.Fatalf("first release queued %d", queued)
	}
	second, queued := release(strings.Repeat("b", 64), "bundle-1")
	if second == first || queued != 0 {
		t.Fatalf("version %d queued %d", second, queued)
	}
	if got := admit(t, f.s, agents.Admission{}).AgentVersion; got != second {
		t.Fatalf("a run got version %d", got)
	}
	if _, err := f.s.Rollout(ctx, account, "triage"); !errors.Is(err, agents.ErrNoRollout) {
		t.Fatalf("a rollout started: %v", err)
	}
	if _, queued = release(strings.Repeat("c", 64), "bundle-2"); queued != 1 {
		t.Fatalf("a changed program queued %d", queued)
	}
	admit(t, f.s, agents.Admission{})
	if _, err := f.s.Rollout(ctx, account, "triage"); err != nil {
		t.Fatalf("a changed program: %v", err)
	}
}

// A newer version that is awaited or was refused does not hide the agent.
func TestAgentShowsItsLatestReadyVersion(t *testing.T) {
	f, ctx := newCodeFixture(t), context.Background()
	shows := func(want int) {
		t.Helper()
		agent, version, err := f.s.Agent(ctx, account, "triage")
		if want == 0 && errors.Is(err, agents.ErrNotFound) {
			return
		}
		if err != nil || agent.Name != "triage" || version.Version != want {
			t.Fatalf("agent %+v version %d, %v; want version %d", agent, version.Version, err, want)
		}
	}
	first, _ := f.deploy(imageDigest)
	shows(0)
	f.build(imageDigest, "bundle-1")
	if err := f.define(f.waiting()[0], nil); err != nil {
		t.Fatal(err)
	}
	shows(first)
	next := strings.Repeat("b", 64)
	second, _ := f.deploy(next)
	shows(first)
	f.build(next, "bundle-2")
	if err := f.s.RefuseCodeVersion(ctx, f.waiting()[0], "agents.triage: no integration"); err != nil {
		t.Fatal(err)
	}
	shows(first)
	f.deploy(next)
	if err := f.define(f.waiting()[0], nil); err != nil {
		t.Fatal(err)
	}
	shows(second)
}

// A preview leaves the description of the live agent, and the deploy that
// pins the preview's version brings its own.
func TestPreviewKeepsTheDescription(t *testing.T) {
	f, ctx := newCodeFixture(t), context.Background()
	described := func(want string) {
		t.Helper()
		if agent, _, err := f.s.Agent(ctx, account, "triage"); err != nil || agent.Description != want {
			t.Fatalf("description %q %v, want %q", agent.Description, err, want)
		}
	}
	f.deploy(imageDigest)
	f.build(imageDigest, "bundle-1")
	if err := f.describe(f.waiting()[0], "live", nil); err != nil {
		t.Fatal(err)
	}
	described("live")
	// Merged after its settings are known.
	known := strings.Repeat("b", 64)
	version := f.pin(known, true)
	f.build(known, "bundle-2")
	if err := f.describe(f.waiting()[0], "known", nil); err != nil {
		t.Fatal(err)
	}
	described("live")
	if again := f.pin(known, true); again != version {
		t.Fatalf("version %d, want %d", again, version)
	}
	described("live")
	f.pin(known, false)
	described("known")
	// Merged while they are awaited.
	awaited := strings.Repeat("c", 64)
	f.pin(awaited, true)
	f.build(awaited, "bundle-3")
	f.pin(awaited, false)
	described("known")
	if err := f.describe(f.waiting()[0], "awaited", nil); err != nil {
		t.Fatal(err)
	}
	described("awaited")
}

func TestEvictImage(t *testing.T) {
	f, ctx := newCodeFixture(t), context.Background()
	old, used := strings.Repeat("d", 64), strings.Repeat("a", 64)
	f.deploy(used)
	f.build(used, "bundle-1")
	f.build(old, "bundle-0")
	var removed []string
	evict := func(cutoff time.Time) bool {
		t.Helper()
		ok, err := f.s.EvictImage(ctx, account, cutoff, func(_ context.Context, _, app string) error { removed = append(removed, app); return nil })
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if evict(time.Now().Add(-time.Minute)) {
		t.Fatal("an image just used was removed")
	}
	if !evict(time.Now().Add(time.Minute)) || len(removed) != 1 || evict(time.Now().Add(time.Minute)) {
		t.Fatalf("removed %v; the image of a deployment stays", removed)
	}
	if image, err := f.s.Image(ctx, account, used); err != nil || image.State != agents.ImageReady {
		t.Fatalf("image %+v, %v", image, err)
	}
}
