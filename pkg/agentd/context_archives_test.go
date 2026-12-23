package agentd_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
	"github.com/onebox-faas/faas/pkg/storage"
)

// archiveSource serves a commit archive of acme/shop.
type archiveSource struct {
	body      []byte
	truncated bool
	resolved  string
	err       error
	calls     int
	max       int64
}

func (f *archiveSource) StreamSourceRef(_ context.Context, _ string, inst int64, repo, ref string, max int64) (*githubdgrpc.StreamSourceRefResult, error) {
	f.calls++
	f.max = max
	if f.err != nil {
		return nil, f.err
	}
	if inst != 7 || repo != "acme/shop" || ref != contextCommit {
		return nil, status.Error(codes.InvalidArgument, "unexpected request")
	}
	resolved := f.resolved
	if resolved == "" {
		resolved = contextCommit
	}
	return &githubdgrpc.StreamSourceRefResult{Body: io.NopCloser(bytes.NewReader(f.body)),
		Stats: &githubdgrpc.StreamSourceRefStats{Truncated: f.truncated, ResolvedCommitSHA: resolved}}, nil
}

func archiveBuilds(t *testing.T, src *archiveSource) (*agentd.ContextBuilds, *fakeContextStore, storage.StorageBackend) {
	t.Helper()
	backend, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	claim := contextClaim(api.AgentContextSource{Name: "code", Kind: "git", Repository: "acme/shop", Ref: "main"})
	claim.Plan = api.PlanPro
	store := &fakeContextStore{installs: map[int64]bool{7: true}, claims: []agentcontexts.BuildClaim{claim}}
	b := &agentd.ContextBuilds{Store: store, GitHub: fakeBranches{heads: map[string]string{"acme/shop@main": contextCommit}},
		BaseImage: "b", Owner: "o", Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Archives: &agentd.ContextArchives{Source: src, Storage: backend, TempDir: t.TempDir()}}
	return b, store, backend
}

func TestContextArchivesStoresEachCommitOnce(t *testing.T) {
	ctx := context.Background()
	src := &archiveSource{body: []byte("archive bytes")}
	b, store, backend := archiveBuilds(t, src)
	if _, err := b.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if len(store.resolved) != 1 || len(store.failed) != 0 || src.max != api.AgentCheckoutArchiveMaxBytes[api.PlanPro.PlanIndex()] {
		t.Fatalf("resolved %v failed %v max %d", store.resolved, store.failed, src.max)
	}
	r, err := backend.Get(ctx, agentcontext.ArchiveKey("a1", "acme/shop", contextCommit))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	_ = r.Close()
	if string(got) != "archive bytes" {
		t.Fatalf("stored %q", got)
	}
	// The next build of the same commit finds the archive in storage.
	claim := contextClaim(api.AgentContextSource{Name: "code", Kind: "git", Repository: "acme/shop", Ref: "main"})
	claim.Plan = api.PlanPro
	store.claims = []agentcontexts.BuildClaim{claim}
	if _, err := b.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if src.calls != 1 || len(store.resolved) != 2 {
		t.Fatalf("calls %d resolved %d", src.calls, len(store.resolved))
	}
}

func TestContextArchivesFailures(t *testing.T) {
	cases := map[string]struct {
		src       *archiveSource
		wantCode  string
		transient bool
	}{
		"too large":    {&archiveSource{body: []byte("x"), truncated: true}, "agent_context_archive_too_large", false},
		"empty":        {&archiveSource{}, "agent_context_ref_not_found", false},
		"other commit": {&archiveSource{body: []byte("x"), resolved: "fedcba9876543210fedcba9876543210fedcba98"}, "agent_context_ref_not_found", false},
		"refused":      {&archiveSource{err: status.Error(codes.PermissionDenied, "no access")}, "agent_context_ref_not_found", false},
		"githubd down": {&archiveSource{err: status.Error(codes.Unavailable, "down")}, "", true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			b, store, _ := archiveBuilds(t, tc.src)
			_, err := b.Once(context.Background())
			if tc.transient {
				if err == nil || len(store.failed) != 0 || len(store.resolved) != 0 {
					t.Fatalf("transient: err %v failed %v", err, store.failed)
				}
				return
			}
			if err != nil || len(store.failed) != 1 || store.failed[0] != tc.wantCode || len(store.resolved) != 0 {
				t.Fatalf("err %v failed %v resolved %v", err, store.failed, store.resolved)
			}
		})
	}
}
