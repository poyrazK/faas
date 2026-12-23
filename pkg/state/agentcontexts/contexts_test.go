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
