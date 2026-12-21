package agentcontexts_test

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// buildingVersion creates the shop context and resolves its first build
// into a building version.
func buildingVersion(t *testing.T, s *agentcontexts.Store) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.CreateContext(ctx, acct, api.PlanPro, shopRequest(t)); err != nil {
		t.Fatal(err)
	}
	claim, ok, err := s.ClaimBuild(ctx, "agentd-a")
	if err != nil || !ok {
		t.Fatalf("ClaimBuild: %v %v", ok, err)
	}
	if _, _, err := s.ResolveBuild(ctx, claim, "agentd-a", revisions(ctxCommit), "base@sha256:1"); err != nil {
		t.Fatal(err)
	}
}

func TestImageBuildClaimFinish(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	buildingVersion(t, s)

	claim, ok, err := s.ClaimImageBuild(ctx, "builder-a")
	if err != nil || !ok || claim.AccountID != acct || claim.Plan != api.PlanPro || claim.Version != 1 || claim.BaseImage != "base@sha256:1" || len(claim.Revisions) != 2 || claim.Revisions[0].Commit != ctxCommit {
		t.Fatalf("ClaimImageBuild = %+v, %v, %v", claim, ok, err)
	}
	if _, ok, _ := s.ClaimImageBuild(ctx, "builder-b"); ok {
		t.Fatal("a leased version must not be claimed twice")
	}
	if err := s.ExtendImageBuild(ctx, claim, "builder-b"); !errors.Is(err, agentcontexts.ErrBuildLost) {
		t.Fatalf("extend by another owner: %v", err)
	}
	if err := s.ExtendImageBuild(ctx, claim, "builder-a"); err != nil {
		t.Fatal(err)
	}
	src := agentcontexts.Image{StorageKey: "agent-contexts/a/images/src/k.ext4", Bytes: 4096}
	deps := agentcontexts.Image{StorageKey: "agent-contexts/a/images/deps/k.ext4", Bytes: 8192}
	pkg := agentcontexts.Image{StorageKey: "agent-contexts/a/images/pkg/k.ext4", Bytes: 2048}
	if err := s.FinishImageBuild(ctx, claim, "builder-b", src, deps, pkg); !errors.Is(err, agentcontexts.ErrBuildLost) {
		t.Fatalf("finish by another owner: %v", err)
	}
	if err := s.FinishImageBuild(ctx, claim, "builder-a", src, deps, pkg); err != nil {
		t.Fatal(err)
	}
	if err := s.FailImageBuild(ctx, claim, "builder-a", "agent_context_deps_failed"); !errors.Is(err, agentcontexts.ErrBuildLost) {
		t.Fatalf("fail after finish: %v", err)
	}
	c, err := s.Context(ctx, acct, "shop")
	if err != nil || c.Latest == nil || c.Latest.Status != api.AgentContextVersionReady || c.Latest.ReadyAt == nil || c.Latest.SourceBytes != 4096 || c.Latest.DepsBytes != 8192 {
		t.Fatalf("ready version = %+v, %v", c.Latest, err)
	}
}

func TestImageBuildFailAndRetries(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	buildingVersion(t, s)

	// A lapsed lease is claimed again, at most AgentContextImageBuildAttempts
	// times; then the version fails as interrupted.
	for i := 0; i < api.AgentContextImageBuildAttempts; i++ {
		if _, ok, err := s.ClaimImageBuild(ctx, "builder-a"); err != nil || !ok {
			t.Fatalf("attempt %d: %v %v", i+1, ok, err)
		}
		if _, err := pool.Exec(ctx, `UPDATE agent_context_versions SET build_lease_until = now() - interval '1 second'`); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok, err := s.ClaimImageBuild(ctx, "builder-a"); err != nil || ok {
		t.Fatalf("claim past the attempts: %v %v", ok, err)
	}
	versions, err := s.ContextVersions(ctx, acct, "shop")
	if err != nil || len(versions) != 1 || versions[0].Status != api.AgentContextVersionFailed || versions[0].ErrorCode != "agent_context_build_interrupted" {
		t.Fatalf("versions = %+v, %v", versions, err)
	}
}

func TestImageBuildFailCode(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	buildingVersion(t, s)
	claim, _, err := s.ClaimImageBuild(ctx, "builder-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FailImageBuild(ctx, claim, "builder-a", "agent_context_secret_found"); err != nil {
		t.Fatal(err)
	}
	versions, err := s.ContextVersions(ctx, acct, "shop")
	if err != nil || len(versions) != 1 || versions[0].ErrorCode != "agent_context_secret_found" {
		t.Fatalf("versions = %+v, %v", versions, err)
	}
}

func TestContextImages(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	key := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if _, found, err := s.ContextImage(ctx, acct, agentcontexts.ImageDeps, key); err != nil || found {
		t.Fatalf("empty: %v %v", found, err)
	}
	img := agentcontexts.Image{StorageKey: "agent-contexts/a/images/deps/" + key + ".ext4", Bytes: 1 << 20}
	if err := s.RecordContextImage(ctx, acct, agentcontexts.ImageDeps, key, img); err != nil {
		t.Fatal(err)
	}
	// A second builder recording the same key keeps the first.
	if err := s.RecordContextImage(ctx, acct, agentcontexts.ImageDeps, key, agentcontexts.Image{StorageKey: "other", Bytes: 1}); err != nil {
		t.Fatal(err)
	}
	got, found, err := s.ContextImage(ctx, acct, agentcontexts.ImageDeps, key)
	if err != nil || !found || got != img {
		t.Fatalf("ContextImage = %+v, %v, %v", got, found, err)
	}
	// The package image kind is stored beside the others.
	if err := s.RecordContextImage(ctx, acct, agentcontexts.ImagePackages, key, img); err != nil {
		t.Fatal(err)
	}
	if _, found, err := s.ContextImage(ctx, acct, agentcontexts.ImagePackages, key); err != nil || !found {
		t.Fatalf("package image: %v %v", found, err)
	}
	if _, found, _ := s.ContextImage(ctx, other, agentcontexts.ImageDeps, key); found {
		t.Fatal("images must not cross accounts")
	}
	if _, found, _ := s.ContextImage(ctx, acct, agentcontexts.ImageSource, key); found {
		t.Fatal("kinds must not mix")
	}
	if err := s.RecordContextImage(ctx, acct, agentcontexts.ImageDeps, "not-hex", img); err == nil {
		t.Fatal("a malformed key was stored")
	}
}

// PackageFiles gives builderd a package version with what it requires and
// every file's bytes, and records no resolution (those rows are apid's).
func TestPackageFiles(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "base", map[string]string{"instructions/style.md": "Short sentences.\n"}), "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "frontend", map[string]string{
		"context.yaml": "requires: [base@live]\n", "instructions/ui.md": "Use Dialog.\n"}), "", false); err != nil {
		t.Fatal(err)
	}
	res, bodies, err := s.PackageFiles(ctx, acct, "frontend", 1)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range res.Files {
		got[f.Package+"/"+f.Path] = string(bodies[f.SHA256])
	}
	if res.Digest == "" || len(res.Packages) != 2 || got["base/instructions/style.md"] != "Short sentences.\n" || got["frontend/instructions/ui.md"] != "Use Dialog.\n" {
		t.Fatalf("resolution %+v files %v", res, got)
	}
	var recorded int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_context_resolutions`).Scan(&recorded); err != nil || recorded != 0 {
		t.Fatalf("PackageFiles recorded %d resolutions, %v", recorded, err)
	}
	if _, _, err := s.PackageFiles(ctx, acct, "frontend", 9); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("missing version: %v", err)
	}
	if _, _, err := s.PackageFiles(ctx, other, "frontend", 1); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("another account: %v", err)
	}
}
