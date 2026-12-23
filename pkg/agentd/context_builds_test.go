package agentd_test

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

const contextCommit = "0123456789abcdef0123456789abcdef01234567"

type fakeContextStore struct {
	claims    []agentcontexts.BuildClaim
	installs  map[int64]bool
	packages  map[string]int // name -> live version
	resolved  [][]api.AgentContextRevision
	base      string
	failed    []string
	failedMsg []string
}

func (f *fakeContextStore) ClaimBuild(context.Context, string) (agentcontexts.BuildClaim, bool, error) {
	if len(f.claims) == 0 {
		return agentcontexts.BuildClaim{}, false, nil
	}
	c := f.claims[0]
	f.claims = f.claims[1:]
	return c, true, nil
}

func (f *fakeContextStore) Installation(_ context.Context, _ string, named int64) (int64, bool, error) {
	if named == 0 {
		named = 7
	}
	return named, f.installs[named], nil
}

func (f *fakeContextStore) PackageVersion(_ context.Context, _ string, name string, version int) (int, bool, error) {
	live, ok := f.packages[name]
	if !ok {
		return 0, false, nil
	}
	if version == 0 {
		return live, true, nil
	}
	return version, version <= live, nil
}

func (f *fakeContextStore) ResolveBuild(_ context.Context, _ agentcontexts.BuildClaim, _ string, revs []api.AgentContextRevision, base string) (api.AgentContextDriveVersion, bool, error) {
	f.resolved = append(f.resolved, revs)
	f.base = base
	return api.AgentContextDriveVersion{Version: len(f.resolved)}, false, nil
}

func (f *fakeContextStore) FailBuild(_ context.Context, _ agentcontexts.BuildClaim, _, code, msg string) error {
	f.failed = append(f.failed, code)
	f.failedMsg = append(f.failedMsg, msg)
	return nil
}

func (f *fakeContextStore) SweepBuilds(context.Context, time.Time) error { return nil }

type fakeBranches struct {
	heads map[string]string
	err   error
}

func (f fakeBranches) GetBranchHead(_ context.Context, _ string, _ int64, repo, branch string) (string, bool, error) {
	if f.err != nil {
		return "", false, f.err
	}
	sha, ok := f.heads[repo+"@"+branch]
	return sha, ok, nil
}

func contextClaim(sources ...api.AgentContextSource) agentcontexts.BuildClaim {
	return agentcontexts.BuildClaim{BuildID: "b1", ContextID: "c1", AccountID: "a1", Name: "shop", Sources: sources}
}

func TestContextBuildsPinsSources(t *testing.T) {
	store := &fakeContextStore{installs: map[int64]bool{7: true}, packages: map[string]int{"docs": 3}, claims: []agentcontexts.BuildClaim{contextClaim(
		api.AgentContextSource{Name: "code", Kind: "git", Repository: "acme/shop", Ref: "main"},
		api.AgentContextSource{Name: "deps", Kind: "deps", Command: "npm ci", In: "code", Lockfiles: []string{"package-lock.json"}},
		api.AgentContextSource{Name: "docs", Kind: "package", Package: "docs@live"},
	)}}
	b := &agentd.ContextBuilds{Store: store, GitHub: fakeBranches{heads: map[string]string{"acme/shop@main": contextCommit}},
		BaseImage: "agent-base@sha256:abc", Owner: "o", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	worked, err := b.Once(context.Background())
	if err != nil || !worked {
		t.Fatalf("Once = %v, %v", worked, err)
	}
	if len(store.resolved) != 1 || store.base != "agent-base@sha256:abc" {
		t.Fatalf("resolved = %+v base %q", store.resolved, store.base)
	}
	revs := store.resolved[0]
	if revs[0].Commit != contextCommit || revs[0].Ref != "main" || revs[0].InstallationID != 7 {
		t.Fatalf("git revision = %+v", revs[0])
	}
	if revs[1].Command != "npm ci" || revs[1].In != "code" {
		t.Fatalf("deps revision = %+v", revs[1])
	}
	if revs[2].Package != "docs" || revs[2].PackageVersion != 3 {
		t.Fatalf("package revision = %+v", revs[2])
	}
	if worked, err := b.Once(context.Background()); worked || err != nil {
		t.Fatalf("empty queue: Once = %v, %v", worked, err)
	}
}

func TestContextBuildsTakesACommitAsDeclared(t *testing.T) {
	store := &fakeContextStore{installs: map[int64]bool{7: true}, claims: []agentcontexts.BuildClaim{contextClaim(
		api.AgentContextSource{Name: "code", Kind: "git", Repository: "acme/shop", Ref: contextCommit})}}
	b := &agentd.ContextBuilds{Store: store, BaseImage: "b", Owner: "o", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if _, err := b.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if store.resolved[0][0].Commit != contextCommit {
		t.Fatalf("revision = %+v", store.resolved[0][0])
	}
}

func TestContextBuildsFailures(t *testing.T) {
	git := api.AgentContextSource{Name: "code", Kind: "git", Repository: "acme/shop", Ref: "main"}
	cases := map[string]struct {
		store     *fakeContextStore
		branches  fakeBranches
		wantCode  string
		transient bool
	}{
		"no installation": {&fakeContextStore{installs: map[int64]bool{}}, fakeBranches{}, "agent_context_installation_missing", false},
		"no branch":       {&fakeContextStore{installs: map[int64]bool{7: true}}, fakeBranches{heads: map[string]string{}}, "agent_context_ref_not_found", false},
		"refused":         {&fakeContextStore{installs: map[int64]bool{7: true}}, fakeBranches{err: status.Error(codes.PermissionDenied, "no access")}, "agent_context_ref_not_found", false},
		"unavailable":     {&fakeContextStore{installs: map[int64]bool{7: true}}, fakeBranches{err: status.Error(codes.Unavailable, "down")}, "", true},
		"no package":      {&fakeContextStore{installs: map[int64]bool{7: true}, packages: map[string]int{}}, fakeBranches{}, "agent_context_package_not_found", false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			src := git
			if name == "no package" {
				src = api.AgentContextSource{Name: "docs", Kind: "package", Package: "docs@2"}
			}
			tc.store.claims = []agentcontexts.BuildClaim{contextClaim(src)}
			b := &agentd.ContextBuilds{Store: tc.store, GitHub: tc.branches, BaseImage: "b", Owner: "o", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
			worked, err := b.Once(context.Background())
			if !worked {
				t.Fatal("a claimed build must count as work")
			}
			if tc.transient {
				if err == nil || len(tc.store.failed) != 0 {
					t.Fatalf("transient: err %v failed %v", err, tc.store.failed)
				}
				return
			}
			if err != nil || len(tc.store.failed) != 1 || tc.store.failed[0] != tc.wantCode || len(tc.store.resolved) != 0 {
				t.Fatalf("err %v failed %v resolved %v", err, tc.store.failed, tc.store.resolved)
			}
		})
	}
}
