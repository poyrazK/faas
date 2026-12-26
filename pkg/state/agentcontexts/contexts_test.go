package agentcontexts_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

const ctxCommit = "0123456789abcdef0123456789abcdef01234567"

func shopRequest(t *testing.T) api.CreateAgentContextRequest {
	t.Helper()
	req, err := agentcontext.NormalizeContext(api.CreateAgentContextRequest{Name: "shop", Sources: []api.AgentContextSource{
		{Name: "code", Kind: "git", Repository: "acme/shop", Ref: "main"},
		{Name: "deps", Kind: "deps", Command: "npm ci", Lockfiles: []string{"package-lock.json"}},
	}}, 20)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func revisions(commit string) []api.AgentContextRevision {
	return []api.AgentContextRevision{
		{Source: "code", Kind: "git", Repository: "acme/shop", Ref: "main", Commit: commit, InstallationID: 7},
		{Source: "deps", Kind: "deps", Command: "npm ci", In: "code", Lockfiles: []string{"package-lock.json"}},
	}
}

func TestContextLifecycleAndBuilds(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	c, err := s.CreateContext(ctx, acct, api.PlanPro, shopRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	if c.LastBuild == nil || c.LastBuild.State != api.AgentContextBuildPending || c.LastBuild.Reason != api.AgentContextBuildCreate || c.Latest != nil {
		t.Fatalf("created = %+v", c)
	}
	if _, err := s.CreateContext(ctx, acct, api.PlanPro, shopRequest(t)); !errors.Is(err, agentcontexts.ErrContextExists) {
		t.Fatalf("duplicate: %v", err)
	}
	// A build request while one is open returns the open one.
	b, err := s.RequestBuild(ctx, acct, "shop")
	if err != nil || b.ID != c.LastBuild.ID {
		t.Fatalf("RequestBuild = %+v, %v; want open build %s", b, err, c.LastBuild.ID)
	}

	claim, ok, err := s.ClaimBuild(ctx, "replica-a")
	if err != nil || !ok || claim.Name != "shop" || len(claim.Sources) != 2 || claim.AccountID != acct {
		t.Fatalf("ClaimBuild = %+v, %v, %v", claim, ok, err)
	}
	if _, ok, _ := s.ClaimBuild(ctx, "replica-b"); ok {
		t.Fatal("a leased build must not be claimed twice")
	}
	if _, _, err := s.ResolveBuild(ctx, claim, "replica-b", revisions(ctxCommit), "base@sha256:1"); !errors.Is(err, agentcontexts.ErrBuildLost) {
		t.Fatalf("resolve by another owner: %v", err)
	}
	v, reused, err := s.ResolveBuild(ctx, claim, "replica-a", revisions(ctxCommit), "base@sha256:1")
	if err != nil || reused || v.Version != 1 || v.Status != api.AgentContextVersionBuilding || v.Digest != agentcontext.VersionDigest(revisions(ctxCommit), "base@sha256:1") {
		t.Fatalf("ResolveBuild = %+v, %v, %v", v, reused, err)
	}

	// Same inputs reuse the version; a new commit makes version 2.
	if _, err := s.RequestBuild(ctx, acct, "shop"); err != nil {
		t.Fatal(err)
	}
	claim, _, _ = s.ClaimBuild(ctx, "replica-a")
	if v, reused, err = s.ResolveBuild(ctx, claim, "replica-a", revisions(ctxCommit), "base@sha256:1"); err != nil || !reused || v.Version != 1 {
		t.Fatalf("reuse = %+v, %v, %v", v, reused, err)
	}
	if _, err := s.RequestBuild(ctx, acct, "shop"); err != nil {
		t.Fatal(err)
	}
	claim, _, _ = s.ClaimBuild(ctx, "replica-a")
	other := "fedcba9876543210fedcba9876543210fedcba98"
	if v, _, err = s.ResolveBuild(ctx, claim, "replica-a", revisions(other), "base@sha256:1"); err != nil || v.Version != 2 {
		t.Fatalf("new commit = %+v, %v", v, err)
	}

	got, err := s.Context(ctx, acct, "shop")
	if err != nil || got.Latest == nil || got.Latest.Version != 2 || got.LastBuild == nil || got.LastBuild.Version == nil || *got.LastBuild.Version != 2 {
		t.Fatalf("Context = %+v, %v", got, err)
	}
	versions, err := s.ContextVersions(ctx, acct, "shop")
	if err != nil || len(versions) != 2 || versions[0].Revisions[0].Commit != other {
		t.Fatalf("versions = %+v, %v", versions, err)
	}
	builds, err := s.Builds(ctx, acct, "shop", 0)
	if err != nil || len(builds) != 3 || !builds[1].Reused {
		t.Fatalf("builds = %+v, %v", builds, err)
	}

	// Patching only the description requests no build; changing sources does.
	desc := "Shop storefront"
	if _, err := s.PatchContext(ctx, acct, "shop", api.PatchAgentContextRequest{Description: &desc}, 20); err != nil {
		t.Fatal(err)
	}
	if b, _ := s.Builds(ctx, acct, "shop", 0); len(b) != 3 {
		t.Fatalf("description patch queued a build: %d builds", len(b))
	}
	sources := shopRequest(t).Sources[:1]
	patched, err := s.PatchContext(ctx, acct, "shop", api.PatchAgentContextRequest{Sources: &sources}, 20)
	if err != nil || len(patched.Sources) != 1 || patched.Description != desc || patched.LastBuild.Reason != api.AgentContextBuildUpdate {
		t.Fatalf("patch = %+v, %v", patched, err)
	}
	bad := []api.AgentContextSource{{Name: "db", Kind: "database"}}
	var p *agentcontext.Problem
	if _, err := s.PatchContext(ctx, acct, "shop", api.PatchAgentContextRequest{Sources: &bad}, 20); !errors.As(err, &p) {
		t.Fatalf("bad patch: %v", err)
	}

	if err := s.DeleteContext(ctx, acct, "shop"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Context(ctx, acct, "shop"); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
	if _, ok, _ := s.ClaimBuild(ctx, "replica-a"); ok {
		t.Fatal("a deleted context's build must not be claimed")
	}
	if _, err := s.CreateContext(ctx, acct, api.PlanPro, shopRequest(t)); err != nil {
		t.Fatalf("name must be free after delete: %v", err)
	}
}

func TestContextLimitsAndIsolation(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if _, err := s.CreateContext(ctx, free, api.PlanFree, shopRequest(t)); !errors.Is(err, agentcontexts.ErrContextsLimit) {
		t.Fatalf("free plan: %v", err)
	}
	limits, _ := api.LimitsFor(api.PlanHobby)
	for i := 0; i < limits.AgentContextsMax; i++ {
		req := shopRequest(t)
		req.Name = "c" + string(rune('a'+i))
		if _, err := s.CreateContext(ctx, acct, api.PlanHobby, req); err != nil {
			t.Fatal(err)
		}
	}
	req := shopRequest(t)
	req.Name = "overflow"
	if _, err := s.CreateContext(ctx, acct, api.PlanHobby, req); !errors.Is(err, agentcontexts.ErrContextsLimit) {
		t.Fatalf("over limit: %v", err)
	}
	if _, err := s.Context(ctx, other, "ca"); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("other account sees the context: %v", err)
	}
}

func TestContextResolveHelpersAndSweep(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO github_installations (account_id, installation_id, sealed_at) VALUES ($1, 5, now() - interval '1 day'), ($1, 9, now())`, acct); err != nil {
		t.Fatal(err)
	}
	if inst, ok, err := s.Installation(ctx, acct, 0); err != nil || !ok || inst != 9 {
		t.Fatalf("latest installation = %d %v %v", inst, ok, err)
	}
	if inst, ok, _ := s.Installation(ctx, acct, 5); !ok || inst != 5 {
		t.Fatalf("named installation = %d %v", inst, ok)
	}
	if _, ok, _ := s.Installation(ctx, other, 0); ok {
		t.Fatal("another account's installation must not resolve")
	}
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "docs", map[string]string{"a.md": "a"}), "", false); err != nil {
		t.Fatal(err)
	}
	if v, ok, err := s.PackageVersion(ctx, acct, "docs", 0); err != nil || !ok || v != 1 {
		t.Fatalf("live package = %d %v %v", v, ok, err)
	}
	if _, ok, _ := s.PackageVersion(ctx, acct, "docs", 2); ok {
		t.Fatal("missing version resolved")
	}
	if _, ok, _ := s.PackageVersion(ctx, other, "docs", 0); ok {
		t.Fatal("another account's package resolved")
	}

	if _, err := s.CreateContext(ctx, acct, api.PlanPro, shopRequest(t)); err != nil {
		t.Fatal(err)
	}
	if err := s.SweepBuilds(ctx, time.Now().Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	c, err := s.Context(ctx, acct, "shop")
	if err != nil || c.LastBuild.State != api.AgentContextBuildFailed || c.LastBuild.ErrorCode != "agent_context_build_expired" {
		t.Fatalf("expired build = %+v, %v", c.LastBuild, err)
	}
	if err := s.SweepBuilds(ctx, time.Now().AddDate(0, 0, api.AgentContextBuildRetentionDays+1)); err != nil {
		t.Fatal(err)
	}
	if b, _ := s.Builds(ctx, acct, "shop", 0); len(b) != 0 {
		t.Fatalf("old builds kept: %d", len(b))
	}
}

// adr: 20261218233807 amendment 9 — customers cannot name a context in the
// suite- prefix, and suite contexts do not count against AgentContextsMax.
func TestSuiteContextNamesAreReserved(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	req := shopRequest(t)
	req.Name = "suite-1a2b3c4d-live"
	var p *agentcontext.Problem
	if _, err := s.CreateContext(ctx, acct, api.PlanPro, req); !errors.As(err, &p) || p.Code != "agent_context_invalid_name" {
		t.Fatalf("customer context in the suite- prefix: %v", err)
	}
	// Fill the plan with suite contexts; a customer context still fits.
	limit := mustLimits(t, api.PlanPro).AgentContextsMax
	for i := 0; i < limit; i++ {
		if _, err := pool.Exec(ctx, `INSERT INTO agent_contexts (account_id, name, sources, permissions, refresh)
			SELECT $1, $2, '[]', '{}', 'manual'`, acct, fmt.Sprintf("suite-%d-live", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.CreateContext(ctx, acct, api.PlanPro, shopRequest(t)); err != nil {
		t.Fatalf("suite contexts counted against AgentContextsMax: %v", err)
	}
	if got := agentcontexts.SuiteContextName("0f6c2d6e-5b1a-4c1e-9d0a-2f6e8b7c9a10", api.AgentContextSuiteArmCandidate); got != "suite-0f6c2d6e-5b1a-4c1e-9d0a-2f6e8b7c9a10-cand" {
		t.Fatalf("suite context name = %q", got)
	}
}

// adr: 20261027090019 amendment 6 — a push builds the contexts that read the
// branch again.
func TestPushBuilds(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO github_installations (account_id, installation_id) VALUES ($1, 7), ($1, 8), ($2, 9)`, acct, other)
	create := func(account, name string, change func(*api.CreateAgentContextRequest)) {
		t.Helper()
		req := shopRequest(t)
		req.Name = name
		if change != nil {
			change(&req)
		}
		if _, err := s.CreateContext(ctx, account, api.PlanScale, req); err != nil {
			t.Fatal(err)
		}
	}
	create(acct, "shop", nil)
	create(acct, "named", func(r *api.CreateAgentContextRequest) { r.Sources[0].InstallationID = 7 })
	create(acct, "by-hand", func(r *api.CreateAgentContextRequest) { r.Refresh = api.AgentContextRefreshManual })
	create(acct, "develop", func(r *api.CreateAgentContextRequest) { r.Sources[0].Ref = "develop" })
	create(acct, "pinned", func(r *api.CreateAgentContextRequest) { r.Sources[0].Ref = ctxCommit })
	create(acct, "elsewhere", func(r *api.CreateAgentContextRequest) { r.Sources[0].Repository = "acme/other" })
	create(acct, "other-install", func(r *api.CreateAgentContextRequest) { r.Sources[0].InstallationID = 8 })
	create(acct, "deleted", nil)
	create(other, "shop", nil)
	if err := s.DeleteContext(ctx, acct, "deleted"); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE agent_context_builds SET state = 'resolved', finished_at = now() WHERE state = 'pending'`)

	push := agentcontexts.GitChange{InstallationID: 7, Repository: "Acme/Shop", Branch: "main"}
	if n, err := s.RequestPushBuilds(ctx, push, everyone); err != nil || n != 2 {
		t.Fatalf("push: %d contexts, %v; want shop and named", n, err)
	}
	for _, name := range []string{"shop", "named"} {
		if c, err := s.Context(ctx, acct, name); err != nil || c.LastBuild.State != api.AgentContextBuildPending || c.LastBuild.Reason != api.AgentContextBuildPush {
			t.Fatalf("%s = %+v, %v", name, c.LastBuild, err)
		}
	}
	exec(`UPDATE agent_context_builds SET state = 'resolved', finished_at = now() WHERE state = 'pending'`)
	if n, err := s.RequestPushBuilds(ctx, push, func(string, api.Plan) bool { return false }); err != nil || n != 0 {
		t.Fatalf("account without the capability: %d, %v", n, err)
	}
	if n, err := s.RequestPushBuilds(ctx, push, everyone); err != nil || n != 2 {
		t.Fatalf("push again: %d, %v", n, err)
	}
	exec(`UPDATE accounts SET status = 'suspended' WHERE id = $1`, acct)
	if n, err := s.RequestPushBuilds(ctx, push, everyone); err != nil || n != 0 {
		t.Fatalf("suspended account: %d, %v", n, err)
	}
	exec(`UPDATE accounts SET status = 'active' WHERE id = $1`, acct)
	if err := s.DeleteContext(ctx, acct, "named"); err != nil {
		t.Fatal(err)
	}

	// A push while a replica resolves the build takes it from the replica,
	// which may have read the old head.
	old, ok, err := s.ClaimBuild(ctx, "replica-a")
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if n, err := s.RequestPushBuilds(ctx, push, everyone); err != nil || n != 1 {
		t.Fatalf("push while resolving: %d, %v", n, err)
	}
	if _, _, err := s.ResolveBuild(ctx, old, "replica-a", revisions(ctxCommit), "base@sha256:1"); !errors.Is(err, agentcontexts.ErrBuildLost) {
		t.Fatalf("the replica that read the old head resolved the build: %v", err)
	}
	if v, err := s.ContextVersions(ctx, acct, "shop"); err != nil || len(v) != 0 {
		t.Fatalf("a lost build left versions %+v, %v", v, err)
	}
}

func TestPushVersionReplacesWaitingOnes(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO github_installations (account_id, installation_id) VALUES ($1, 7)`, acct); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateContext(ctx, acct, api.PlanPro, shopRequest(t)); err != nil {
		t.Fatal(err)
	}
	resolve := func(version int) {
		t.Helper()
		claim, ok, err := s.ClaimBuild(ctx, "a")
		if err != nil || !ok {
			t.Fatalf("claim: %v %v", ok, err)
		}
		if v, _, err := s.ResolveBuild(ctx, claim, "a", revisions(fmt.Sprintf("%040d", version)), "base@sha256:1"); err != nil || v.Version != version {
			t.Fatalf("resolve = %+v, %v; want version %d", v, err, version)
		}
	}
	push := func(version int) {
		t.Helper()
		if n, err := s.RequestPushBuilds(ctx, agentcontexts.GitChange{InstallationID: 7, Repository: "acme/shop", Branch: "main"}, everyone); err != nil || n != 1 {
			t.Fatalf("push: %d, %v", n, err)
		}
		resolve(version)
	}
	resolve(1) // made with the context, which is not a push
	push(2)
	// A builder works on version 2.
	if _, err := pool.Exec(ctx, `UPDATE agent_context_versions SET build_attempts = 1, build_owner = 'b', build_lease_until = now() + interval '5 minutes' WHERE version = 2`); err != nil {
		t.Fatal(err)
	}
	push(3)
	push(4)
	versions, err := s.ContextVersions(ctx, acct, "shop")
	if err != nil {
		t.Fatal(err)
	}
	got := map[int]string{}
	for _, v := range versions {
		got[v.Version] = v.Status
	}
	building, retired := api.AgentContextVersionBuilding, api.AgentContextVersionRetired
	want := map[int]string{1: building, 2: building, 3: retired, 4: building}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("versions = %v, want %v", got, want)
	}
	// Someone who asks for version 4 keeps it through later pushes.
	if _, err := s.RequestBuild(ctx, acct, "shop"); err != nil {
		t.Fatal(err)
	}
	resolve(4)
	push(5)
	if v, err := s.ContextVersions(ctx, acct, "shop"); err != nil || v[1].Version != 4 || v[1].Status != building {
		t.Fatalf("versions = %+v, %v", v, err)
	}
	// So does someone whose request joins the open build of a push.
	if _, err := s.RequestPushBuilds(ctx, agentcontexts.GitChange{InstallationID: 7, Repository: "acme/shop", Branch: "main"}, everyone); err != nil {
		t.Fatal(err)
	}
	if b, err := s.RequestBuild(ctx, acct, "shop"); err != nil || b.Reason != api.AgentContextBuildManual {
		t.Fatalf("joined build = %+v, %v", b, err)
	}
	resolve(6)
	push(7)
	if v, err := s.ContextVersions(ctx, acct, "shop"); err != nil || v[1].Version != 6 || v[1].Status != building || v[2].Status != retired {
		t.Fatalf("versions = %+v, %v", v, err)
	}
}

func everyone(string, api.Plan) bool { return true }
