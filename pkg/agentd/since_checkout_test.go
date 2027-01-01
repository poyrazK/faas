// adr: 20261224211500 amendment 3
package agentd_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// drive is what the last run found on its input drive after the checkout,
// having checked that the checkout comes first.
func (f *checkpointFixture) drive(commitArchive []byte) string {
	f.t.Helper()
	restore, key := f.fake.run.Restore, f.fake.start.GetInputKey()
	if restore == nil || restore.CheckoutBytes != int64(len(commitArchive)) || !f.fake.run.ValidInputKey(key, account) {
		f.t.Fatalf("restore %+v key %q", restore, key)
	}
	object, err := f.backend.Get(context.Background(), key)
	if err != nil {
		f.t.Fatal(err)
	}
	image, _ := io.ReadAll(object)
	_ = object.Close()
	archive, err := agentrunproto.OpenInputArchive(bytes.NewReader(image), *restore)
	if err != nil {
		f.t.Fatal(err)
	}
	all, _ := io.ReadAll(archive)
	changes, ok := bytes.CutPrefix(all, commitArchive)
	if !ok {
		f.t.Fatalf("the drive does not begin with the checkout: %q", all)
	}
	return string(changes)
}

func TestRunSavesOnlyWhatChangedSinceItsCheckout(t *testing.T) {
	f := newCheckpointFixture(t)
	ctx := context.Background()
	commitArchive := repoArchive(t)
	f.replica.WithCheckouts(&agentd.Checkouts{Source: &fakeSource{archive: commitArchive}, Storage: f.backend, TempDir: f.temp})
	f.fake.sinceCheckout = true
	fromCommit := func() agentstore.Run {
		t.Helper()
		prompt := "fix it"
		run, _, err := f.store.AdmitRun(ctx, agentstore.Admission{AccountID: account, Agent: "coder", Trigger: "api", Prompt: &prompt,
			Checkout: &agentstore.Checkout{Repository: "acme/app", Commit: commit},
			Limits:   agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
		if err != nil {
			t.Fatal(err)
		}
		if claimed, err := f.replica.ClaimOnce(ctx); err != nil || !claimed {
			t.Fatal(claimed, err)
		}
		return runState(t, f.store, run.ID) //nolint:contextcheck // the shared helper reads with its own test context
	}
	first := fromCommit()
	if first.State != agentstore.StateSucceeded || f.kept(first.ID) != 3 || !first.Workspace.Kept || first.Workspace.Bytes != int64(len("the end")) {
		t.Fatalf("run %+v workspace %+v kept %d", first, first.Workspace, f.kept(first.ID))
	}

	// The end of the run stored its changes only. The image is made once, when a
	// run first continues it.
	stored := func(key string) bool {
		t.Helper()
		object, err := f.backend.Get(ctx, key)
		if err == nil {
			_ = object.Close()
		} else if !storage.IsNotFound(err) {
			t.Fatal(err)
		}
		return err == nil
	}
	changesKey, imageKey := agentrunproto.WorkspaceChangesKey(account, first.ID), agentrunproto.WorkspaceImageKey(account, first.ID)
	if !stored(changesKey) || stored(imageKey) {
		t.Fatalf("after the run: changes stored %v, image stored %v; want only the changes", stored(changesKey), stored(imageKey))
	}

	// A run that goes on from it, and one that goes on from that one, get the
	// checkout in front of the changes, for a step and for the end alike.
	from := first.ID
	for range 2 {
		if next := f.run(f.replica, from, stepOf(3)); next.State != agentstore.StateSucceeded || f.drive(commitArchive) != "start+one+three" || f.fake.run.Restore.Layers != 3 {
			t.Fatalf("back to step 3: %+v, %+v", next, f.fake.run.Restore)
		}
		next := f.run(f.replica, from, nil)
		if next.State != agentstore.StateSucceeded || f.drive(commitArchive) != "the end" || f.fake.run.Env[agentrunproto.SinceCheckoutEnv] != "1" {
			t.Fatalf("continue: %+v, %+v", next, f.fake.run)
		}
		from = next.ID
	}

	if f.count(`SELECT count(*) FROM agent_run_workspaces WHERE run_id=$1 AND image_key=$2 AND image_sha256 IS NOT NULL`, first.ID, imageKey) != 1 {
		t.Error("the image of the continued workspace is not recorded")
	}

	// A guest from before this saves everything, and nothing is put in front.
	f.fake.sinceCheckout = false
	old := fromCommit()
	if next := f.run(f.replica, old.ID, nil); next.State != agentstore.StateSucceeded || f.fake.run.Restore.CheckoutBytes != 0 ||
		f.fake.run.Restore.Bytes != int64(len("the end")) || f.fake.run.Env[agentrunproto.SinceCheckoutEnv] != "" {
		t.Errorf("after an older guest: %+v, %+v", next, f.fake.run.Restore)
	}

	// With the switch off a run is not asked to, and one that goes on from
	// changes still gets their commit.
	f.fake.sinceCheckout = true
	off := newAgentdWith(t, f.store, f.fake, func(c *agentd.Config) { c.Checkpoints = true }).
		WithWorkspaces(&agentd.Workspaces{Store: f.store, Storage: f.backend, TempDir: f.temp})
	if next := f.run(off, first.ID, nil); next.State != agentstore.StateSucceeded || f.drive(commitArchive) != "the end" ||
		f.fake.run.Env[agentrunproto.SinceCheckoutEnv] != "" {
		t.Errorf("with the switch off: %+v, env %v", next, f.fake.run.Env)
	}

	// Without the commit's archive the run cannot go back, and says so before
	// it boots.
	if err := f.backend.Delete(ctx, agentrunproto.InputImageKey(account, digestOf(commitArchive))); err != nil {
		t.Fatal(err)
	}
	if next := f.run(f.replica, first.ID, stepOf(1)); next.State != agentstore.StateFailed || next.OutcomeCode != "workspace_unavailable" || next.RunningAt != nil {
		t.Errorf("without the commit: %+v", next)
	}
	if next := f.run(f.replica, first.ID, nil); next.State != agentstore.StateSucceeded || f.drive(commitArchive) != "the end" {
		t.Errorf("the image made before was not used again: %+v", next)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE agent_run_workspaces SET expires_at=now() - interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	if err := f.replica.PruneWorkspacesOnce(ctx); err != nil || stored(changesKey) || stored(imageKey) || f.count(`SELECT count(*) FROM agent_run_workspaces`) != 0 {
		t.Errorf("an expired workspace is still there: %v, changes %v, image %v", err, stored(changesKey), stored(imageKey))
	}
}

// slowStore never stores a workspace, as a store far too slow for it.
type slowStore struct {
	storage.StorageBackend
	began chan struct{}
}

func (s *slowStore) Put(ctx context.Context, key string, r io.Reader) error {
	if !strings.HasSuffix(key, "/workspace.tar.gz") {
		return s.StorageBackend.Put(ctx, key, r)
	}
	close(s.began)
	<-ctx.Done()
	return ctx.Err()
}

// A replica that stops while it stores a finished run's workspace loses that
// workspace, not the run's result and outputs.
func TestStoppingWhileAWorkspaceIsStoredKeepsTheResult(t *testing.T) {
	f := newCheckpointFixture(t)
	slow := &slowStore{StorageBackend: f.backend, began: make(chan struct{})}
	f.fake.sinceCheckout = true
	f.fake.files = []agentrunproto.OutputFile{agentrunproto.NewOutputFile("report.txt", []byte("all good"))}
	replica := newAgentdWith(t, f.store, f.fake, func(c *agentd.Config) { c.SaveSinceCheckout = true }).WithOutputFiles(&agentd.OutputFiles{Storage: f.backend}).
		WithCheckouts(&agentd.Checkouts{Source: &fakeSource{archive: repoArchive(t)}, Storage: f.backend, TempDir: f.temp}).
		WithWorkspaces(&agentd.Workspaces{Store: f.store, Storage: slow, TempDir: f.temp})
	prompt := "fix it"
	run, _, err := f.store.AdmitRun(context.Background(), agentstore.Admission{AccountID: account, Agent: "coder", Trigger: "api", Prompt: &prompt,
		Checkout: &agentstore.Checkout{Repository: "acme/app", Commit: commit},
		Limits:   agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() { <-slow.began; stop() }()
	if claimed, err := replica.ClaimOnce(ctx); err != nil || !claimed {
		t.Fatal(claimed, err)
	}
	ended := runState(t, f.store, run.ID)
	if ended.State != agentstore.StateSucceeded || ended.Workspace == nil || ended.Workspace.Kept {
		t.Fatalf("run %+v workspace %+v", ended, ended.Workspace)
	}
	if out, err := f.store.RunOutputs(context.Background(), account, run.ID); err != nil || len(out.Files) != 1 || out.Files[0].Name != "report.txt" {
		t.Errorf("outputs %+v %v", out, err)
	}
}
