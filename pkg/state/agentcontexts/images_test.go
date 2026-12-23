package agentcontexts_test

import (
	"context"
	"errors"
	"fmt"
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

	// adr: 20261027090019 §3 — a refresh that resolves to the failed
	// version builds it again rather than reusing the failure.
	if _, err := s.RequestBuild(ctx, acct, "shop"); err != nil {
		t.Fatal(err)
	}
	build, ok, err := s.ClaimBuild(ctx, "agentd-a")
	if err != nil || !ok {
		t.Fatalf("ClaimBuild: %v %v", ok, err)
	}
	v, reused, err := s.ResolveBuild(ctx, build, "agentd-a", revisions(ctxCommit), "base@sha256:1")
	if err != nil || reused || v.Version != 1 || v.Status != api.AgentContextVersionBuilding || v.ErrorCode != "" {
		t.Fatalf("ResolveBuild of a failed version = %+v, reused %v, %v", v, reused, err)
	}
	if again, ok, err := s.ClaimImageBuild(ctx, "builder-a"); err != nil || !ok || again.Version != 1 {
		t.Fatalf("ClaimImageBuild after the rebuild = %+v, %v, %v", again, ok, err)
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

// adr: 20261027090019 §5 — a context keeps its newest
// AgentContextVersionsRetained ready versions plus any an unfinished run
// pinned; images no ready version uses are deleted, never while a version
// of the account is building.
func TestRetentionRetiresVersionsAndSweepsImages(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	if _, err := s.CreateContext(ctx, acct, api.PlanPro, shopRequest(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE accounts SET plan = 'hobby' WHERE id = $1`, acct); err != nil {
		t.Fatal(err)
	}
	keep := mustLimits(t, api.PlanHobby).AgentContextVersionsRetained
	commit := func(i int) string { return fmt.Sprintf("%04d", i) + ctxCommit[4:] }
	imageKey := func(i int) string { return fmt.Sprintf("%064d", i) }
	for i := 1; i <= keep+2; i++ {
		buildVersion(t, s, commit(i), true)
		if err := s.RecordContextImage(ctx, acct, agentcontexts.ImageSource, imageKey(i), agentcontexts.Image{StorageKey: "src-" + commit(i)[:4], Bytes: 4096}); err != nil {
			t.Fatal(err)
		}
	}
	// A queued run pinned version 2.
	nameRun(t, pool, runA, 2)
	if _, err := s.PinRunContext(ctx, acct, runA); err != nil {
		t.Fatal(err)
	}
	status := func() map[int]string {
		t.Helper()
		versions, err := s.ContextVersions(ctx, acct, "shop")
		if err != nil {
			t.Fatal(err)
		}
		out := map[int]string{}
		for _, v := range versions {
			out[v.Version] = v.Status
		}
		return out
	}

	if n, err := s.RetireVersions(ctx, 100); err != nil || n != 1 {
		t.Fatalf("RetireVersions = %d, %v; want version 1 only (2 is pinned)", n, err)
	}
	if got := status(); got[1] != api.AgentContextVersionRetired || got[2] != api.AgentContextVersionReady || got[keep+2] != api.AgentContextVersionReady {
		t.Fatalf("statuses = %v", got)
	}
	var deleted []string
	del := func(_ context.Context, key string) error { deleted = append(deleted, key); return nil }
	if n, err := s.SweepImages(ctx, 100, del); err != nil || n != 1 || len(deleted) != 1 || deleted[0] != "src-0001" {
		t.Fatalf("SweepImages = %d, %v, deleted %v", n, err, deleted)
	}
	if _, found, _ := s.ContextImage(ctx, acct, agentcontexts.ImageSource, imageKey(1)); found {
		t.Fatal("the swept image is still recorded")
	}

	// Once the run ends, its pin no longer keeps version 2.
	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET state = 'succeeded' WHERE id = $1`, runA); err != nil {
		t.Fatal(err)
	}
	if n, err := s.RetireVersions(ctx, 100); err != nil || n != 1 || status()[2] != api.AgentContextVersionRetired {
		t.Fatalf("RetireVersions after the run = %d, %v, %v", n, err, status())
	}
	// A version building in the account holds every sweep: it may reuse an
	// image. Asking for retired version 1 again builds it again.
	buildVersion(t, s, commit(1), false)
	if got := status()[1]; got != api.AgentContextVersionBuilding {
		t.Fatalf("version 1 after a refresh = %s, want building", got)
	}
	deleted = nil
	if n, err := s.SweepImages(ctx, 100, del); err != nil || n != 0 {
		t.Fatalf("SweepImages while building = %d, %v, deleted %v", n, err, deleted)
	}
	// An object that cannot be removed keeps its row for the next sweep.
	if _, err := pool.Exec(ctx, `UPDATE agent_context_versions SET status = 'failed', error_code = 'agent_context_deps_failed' WHERE status = 'building'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SweepImages(ctx, 100, func(context.Context, string) error { return errors.New("storage down") }); err == nil {
		t.Fatal("SweepImages hid a storage error")
	}
	if _, found, _ := s.ContextImage(ctx, acct, agentcontexts.ImageSource, imageKey(2)); !found {
		t.Fatal("an image whose object could not be deleted lost its row")
	}
}

func mustLimits(t *testing.T, plan api.Plan) api.Limits {
	t.Helper()
	l, ok := api.LimitsFor(plan)
	if !ok {
		t.Fatalf("no limits for %s", plan)
	}
	return l
}
