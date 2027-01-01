// adr: 20261027090010
package agentd_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

const commit = "0123456789abcdef0123456789abcdef01234567"

// fakeSource serves one archive per call, or fails.
type fakeSource struct {
	archive   []byte
	truncated bool
	resolved  string
	err       error
	calls     int
	heads     int
}

func (f *fakeSource) StreamSourceRef(_ context.Context, _ string, installationID int64, repo, ref string, maxBytes int64) (*githubdgrpc.StreamSourceRefResult, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	if installationID != 42 || repo != "acme/app" || ref != commit || maxBytes < 1 {
		return nil, status.Error(codes.InvalidArgument, "unexpected request")
	}
	resolved := f.resolved
	if resolved == "" {
		resolved = commit
	}
	return &githubdgrpc.StreamSourceRefResult{Body: io.NopCloser(bytes.NewReader(f.archive)),
		Stats: &githubdgrpc.StreamSourceRefStats{Truncated: f.truncated, ResolvedCommitSHA: resolved}}, nil
}

// GetBranchHead knows one branch.
func (f *fakeSource) GetBranchHead(_ context.Context, _ string, installationID int64, repo, branch string) (string, bool, error) {
	f.heads++
	return strings.ToUpper(commit), installationID == 42 && repo == "acme/app" && branch == "main", f.err
}

func repoArchive(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := "package main\n"
	if err := tw.WriteHeader(&tar.Header{Name: "acme-app-0123456/main.go", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func checkoutClaim() agentstore.Claim {
	return agentstore.Claim{RunID: "run-1", AccountID: "11111111-2222-3333-4444-555555555555", Plan: "pro",
		Checkout: &agentstore.Checkout{Repository: "acme/app", Commit: commit, InstallationID: 42}}
}

func checkouts(t *testing.T, source *fakeSource) (*agentd.Checkouts, storage.StorageBackend) {
	t.Helper()
	backend, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &agentd.Checkouts{Source: source, Branches: source, Storage: backend, TempDir: t.TempDir()}, backend
}

func TestCheckoutIsFetchedOnceAndRoundTrips(t *testing.T) {
	source := &fakeSource{archive: repoArchive(t)}
	c, backend := checkouts(t, source)
	ctx := context.Background()
	key, checkout, err := c.Prepare(ctx, checkoutClaim())
	if err != nil {
		t.Fatal(err)
	}
	if !agentrunproto.ValidInputKey(key, checkoutClaim().AccountID) || !strings.HasSuffix(key, checkout.SHA256+".img") || checkout.Bytes != int64(len(source.archive)) {
		t.Fatalf("key %q checkout %+v", key, checkout)
	}
	again, checkoutAgain, err := c.Prepare(ctx, checkoutClaim())
	if err != nil || again != key || checkoutAgain != checkout || source.calls != 1 {
		t.Fatalf("second prepare %q %+v %v, fetches %d", again, checkoutAgain, err, source.calls)
	}
	r, err := backend.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	image, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil {
		t.Fatal(err)
	}
	archive, err := agentrunproto.OpenInputArchive(bytes.NewReader(image), checkout)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "repo")
	if err := agentrunproto.ExtractCheckout(archive, dir, checkout); err != nil {
		t.Fatal(err)
	}
}

// A commit's archive is marked, so that the sweep of uploads with the same
// bytes leaves it. One from before there were marks may be gone already.
func TestCheckoutIsMarkedAgainstTheUploadSweep(t *testing.T) {
	source := &fakeSource{archive: repoArchive(t)}
	c, backend := checkouts(t, source)
	ctx := context.Background()
	prepare := func(fetches int) string {
		t.Helper()
		key, checkout, err := c.Prepare(ctx, checkoutClaim())
		if err != nil || source.calls != fetches {
			t.Fatalf("prepare: %v, fetches %d; want %d", err, source.calls, fetches)
		}
		for _, stored := range []string{key, agentrunproto.CommitMarkKey(checkoutClaim().AccountID, checkout.SHA256)} {
			object, err := backend.Get(ctx, stored)
			if err != nil {
				t.Fatalf("%s: %v", stored, err)
			}
			_ = object.Close()
		}
		return key
	}
	key := prepare(1)
	mark := agentrunproto.CommitMarkKey(checkoutClaim().AccountID, strings.TrimSuffix(filepath.Base(key), ".img"))
	if err := backend.Delete(ctx, mark); err != nil {
		t.Fatal(err)
	}
	prepare(1) // still there: only marked
	if err := errors.Join(backend.Delete(ctx, mark), backend.Delete(ctx, key)); err != nil {
		t.Fatal(err)
	}
	prepare(2) // gone: fetched again

	// Gone again, and GitHub does not answer: the mark written meanwhile must
	// not pass for the archive, or no run on the commit ever starts again.
	if err := errors.Join(backend.Delete(ctx, mark), backend.Delete(ctx, key)); err != nil {
		t.Fatal(err)
	}
	source.err = status.Error(codes.Unavailable, "GitHub is down")
	if _, _, err := c.Prepare(ctx, checkoutClaim()); err == nil {
		t.Fatal("prepared a checkout that is not stored")
	}
	source.err = nil
	prepare(4)
}

func TestCheckoutFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		source *fakeSource
		code   string // empty: transient
	}{
		"too large":      {&fakeSource{archive: []byte("x"), truncated: true}, "checkout_too_large"},
		"not found":      {&fakeSource{err: status.Error(codes.NotFound, "no install")}, "checkout_failed"},
		"other commit":   {&fakeSource{archive: []byte("x"), resolved: strings.Repeat("f", 40)}, "checkout_failed"},
		"empty":          {&fakeSource{archive: nil}, "checkout_failed"},
		"githubd is out": {&fakeSource{err: status.Error(codes.Unavailable, "down")}, ""},
	} {
		c, _ := checkouts(t, tc.source)
		_, _, err := c.Prepare(context.Background(), checkoutClaim())
		var final *agentd.CheckoutError
		switch {
		case err == nil:
			t.Errorf("%s: prepared", name)
		case tc.code == "" && errors.As(err, &final):
			t.Errorf("%s: a transient error was final: %v", name, err)
		case tc.code != "" && (!errors.As(err, &final) || final.Code != tc.code):
			t.Errorf("%s: %v, want %s", name, err, tc.code)
		}
	}
}

// adr: 20261223120000 §7 — a dev run's working files are an input image
// already: nothing is fetched.
func TestDevSourceNeedsNoFetch(t *testing.T) {
	source := &fakeSource{}
	c, _ := checkouts(t, source)
	claim := checkoutClaim()
	claim.Checkout, claim.Source = nil, &agentstore.RunSource{SHA256: strings.Repeat("a", 64), Bytes: 7}
	key, checkout, err := c.Prepare(context.Background(), claim)
	if err != nil || source.calls != 0 {
		t.Fatalf("prepare: %v, fetches %d", err, source.calls)
	}
	if key != agentrunproto.InputImageKey(claim.AccountID, claim.Source.SHA256) || checkout.SHA256 != claim.Source.SHA256 || checkout.Bytes != 7 || checkout.MaxExtractedBytes == 0 {
		t.Fatalf("key %q checkout %+v", key, checkout)
	}
}

// adr: 20261229103500 §4 — next to a checkout, a run's files travel in its
// start frame, and files that can't be used end the run.
func TestCheckoutWithFiles(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	filesArchive := func(name, content string) []byte {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(tw.Close(), gz.Close()); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	c, backend := checkouts(t, &fakeSource{archive: repoArchive(t)})
	fake := &fakeSchedd{}
	replica := newAgentd(t, store, fake).WithCheckouts(c)
	for i, tc := range []struct {
		name    string
		archive []byte
		lost    bool
		want    string
	}{
		{"ok", filesArchive("mission/files/2/fix.patch", "+1"), false, agentstore.StateSucceeded},
		{"lost", filesArchive("mission/files/2/fix.patch", "+2"), true, agentstore.StateFailed},
		{"elsewhere", filesArchive("mission/repo/main.go", "x"), false, agentstore.StateFailed},
		{"large", filesArchive("mission/files/2/big", strings.Repeat("x", api.AgentMissionCheckoutFilesMaxBytes+1)), false, agentstore.StateFailed},
	} {
		sum := sha256.Sum256(tc.archive)
		source := agentstore.RunSource{SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(tc.archive))}
		if !tc.lost {
			var image bytes.Buffer
			if err := agentrunproto.WriteInputImage(&image, bytes.NewReader(tc.archive), source.Bytes, sum); err != nil {
				t.Fatal(err)
			}
			if err := backend.Put(ctx, agentrunproto.InputImageKey(account, source.SHA256), &image); err != nil {
				t.Fatal(err)
			}
		}
		if i == 0 {
			queueRunWith(t, store, "ok", nil)
			if claimed, err := replica.ClaimOnce(ctx); err != nil || !claimed {
				t.Fatalf("claim: %v %v", claimed, err)
			}
		}
		fake.run = agentrunproto.Request{}
		run, _, err := store.AdmitRun(ctx, agentstore.Admission{AccountID: account, Agent: "ok", Trigger: "api", Source: &source,
			Checkout: &agentstore.Checkout{Repository: "acme/app", Commit: commit, InstallationID: 42},
			Limits:   agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
		if err != nil {
			t.Fatal(err)
		}
		if claimed, err := replica.ClaimOnce(ctx); err != nil || !claimed {
			t.Fatalf("claim: %v %v", claimed, err)
		}
		got := runState(t, store, run.ID)
		if got.State != tc.want {
			t.Fatalf("%s: run %+v", tc.name, got)
		}
		if tc.want != agentstore.StateSucceeded {
			if got.OutcomeCode != "files_unavailable" || len(fake.run.Command) > 0 {
				t.Errorf("%s: %s, started %v", tc.name, got.OutcomeCode, len(fake.run.Command) > 0)
			}
			continue
		}
		last := fake.run.Files[len(fake.run.Files)-1]
		if fake.run.Checkout == nil || last.Path != "files/2/fix.patch" || string(last.Content) != "+1" {
			t.Errorf("start frame: checkout %+v, files %+v", fake.run.Checkout, fake.run.Files)
		}
	}
}
