// adr: 20261224211500 amendment 3
package agentd_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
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
	if first.State != agentstore.StateSucceeded || f.kept(first.ID) != 3 || !first.Workspace.Kept || first.Workspace.Bytes != int64(len(commitArchive)+len("the end")) {
		t.Fatalf("run %+v workspace %+v kept %d", first, first.Workspace, f.kept(first.ID))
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

	// A guest from before this saves everything, and nothing is put in front.
	f.fake.sinceCheckout = false
	old := fromCommit()
	if next := f.run(f.replica, old.ID, nil); next.State != agentstore.StateSucceeded || f.fake.run.Restore.CheckoutBytes != 0 ||
		f.fake.run.Restore.Bytes != int64(len("the end")) || f.fake.run.Env[agentrunproto.SinceCheckoutEnv] != "" {
		t.Errorf("after an older guest: %+v, %+v", next, f.fake.run.Restore)
	}

	// Without the commit's archive the run cannot go back, and says so before
	// it boots.
	if err := f.backend.Delete(ctx, agentrunproto.InputImageKey(account, digestOf(commitArchive))); err != nil {
		t.Fatal(err)
	}
	if next := f.run(f.replica, first.ID, stepOf(1)); next.State != agentstore.StateFailed || next.OutcomeCode != "workspace_unavailable" || next.RunningAt != nil {
		t.Errorf("without the commit: %+v", next)
	}
}
