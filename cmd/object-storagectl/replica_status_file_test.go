package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/objectnode"
)

type liveStatusTestSource struct {
	*observedFollowSource
	beforeHead func()
}

func (s *liveStatusTestSource) Head(ctx context.Context) (objectnode.ReplicationStatus, error) {
	s.beforeHead()
	return s.observedFollowSource.Head(ctx)
}

func readLiveStatusCLI(t *testing.T, ctx context.Context, path string, wantState string, wantError bool) replicaStatusReport {
	t.Helper()
	var output bytes.Buffer
	err := run(ctx, []string{"replica-status", "--status-file", path}, &output)
	var report replicaStatusReport
	if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil || (err != nil) != wantError || report.State != wantState {
		t.Fatalf("status wanted %s, got %s, command error %v, JSON error %v", wantState, output.String(), err, decodeErr)
	}
	return report
}

func TestFollowReplicaLiveStatusPublishesRetryRecoveryAndStop(t *testing.T) {
	primary, directory, httpSource := followFixture(t, false)
	if _, err := primary.Put(t.Context(), "test-bucket", "key", strings.NewReader("data"), 4, objectnode.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "status.json")
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	source := &liveStatusTestSource{observedFollowSource: &observedFollowSource{HTTPReplicationSource: httpSource}}
	var lastVerifiedAt time.Time
	var checkedRetry, recovered bool
	source.beforeHead = func() {
		switch source.headCalls {
		case 0:
			starting := readLiveStatusCLI(t, ctx, path, replicaStatusStarting, true)
			if starting.LastSuccessfulSourceCheckAt != nil || !starting.SourceCheckStale {
				t.Fatal(starting)
			}
		case 1:
			retrying := readLiveStatusCLI(t, ctx, path, replicaStatusRetrying, true)
			if retrying.Error != io.ErrUnexpectedEOF.Error() || retrying.Stale || retrying.SourceCheckStale ||
				retrying.LastSuccessfulSourceCheckAt == nil || !retrying.LastSuccessfulSourceCheckAt.Equal(lastVerifiedAt) {
				t.Fatal("retry lost the previous successful check or its error", retrying)
			}
			checkedRetry = true
		}
	}
	source.wait = func(waitCtx context.Context, _ objectnode.ReplicationWaitCursor) (objectnode.ReplicationStatus, error) {
		following := readLiveStatusCLI(t, waitCtx, path, replicaStatusFollowing, false)
		if following.Stale || following.SourceCheckStale || following.LastSuccessfulSourceCheckAt == nil ||
			following.Progress == nil || !following.Progress.CaughtUp || following.Progress.Local.AppliedSequence != 1 ||
			following.Progress.Scrub == nil || following.Progress.Scrub.Report == nil || following.Progress.Scrub.Report.Status.Verified != 2 {
			t.Fatal("the live reader missed follower progress", following)
		}
		lastVerifiedAt = *following.LastSuccessfulSourceCheckAt
		return objectnode.ReplicationStatus{}, io.ErrUnexpectedEOF
	}
	writer := followProgressWriter{receive: func(p replicationFollowProgress) {
		if p.Follow.Reconnects == 1 {
			current := readLiveStatusCLI(t, ctx, path, replicaStatusFollowing, false)
			if current.Error != "" || current.LastSuccessfulSourceCheckAt == nil || !current.LastSuccessfulSourceCheckAt.After(lastVerifiedAt) ||
				current.Progress == nil || current.Progress.Follow.Reconnects != 1 {
				t.Fatal("the live report missed recovery", current)
			}
			recovered = true
			cancel()
		}
	}}
	settings := replicaFollowMaintenance{statusFile: path, scrub: replicationFollowScrub{enabled: true, maxBytes: 64}}
	options := objectnode.CatchUpOptions{MaxEntries: 1, MaxBytes: 64}
	if err := followReplicaWithMaintenance(ctx, directory, source, options, true, settings, writer); err != nil {
		t.Fatal(err)
	}
	stopped := readLiveStatusCLI(t, t.Context(), path, replicaStatusStopped, true)
	if !checkedRetry || !recovered || stopped.LastSuccessfulSourceCheckAt == nil || stopped.Progress == nil || stopped.Progress.Local.AppliedSequence != 1 {
		t.Fatal("stop lost the final sample", checkedRetry, recovered, stopped)
	}
}

func TestReplicaStatusFileReportsStaleSnapshotsAndSourceChecks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	now := time.Now()
	old := now.Add(-3 * time.Minute)
	snapshot := replicaStatusSnapshot{Version: 1, State: replicaStatusFollowing, UpdatedAt: old,
		LastSuccessfulSourceCheckAt: &old, Progress: &replicationFollowProgress{ReplicationProgress: objectnode.ReplicationProgress{CaughtUp: true}},
	}
	if err := writeReplicaStatusSnapshot(path, snapshot); err != nil {
		t.Fatal(err)
	}
	stale := readLiveStatusCLI(t, t.Context(), path, replicaStatusFollowing, true)
	if !stale.Stale || !stale.SourceCheckStale {
		t.Fatal(stale)
	}
	snapshot.UpdatedAt = now
	if err := writeReplicaStatusSnapshot(path, snapshot); err != nil {
		t.Fatal(err)
	}
	sourceStale := readLiveStatusCLI(t, t.Context(), path, replicaStatusFollowing, true)
	if sourceStale.Stale || !sourceStale.SourceCheckStale {
		t.Fatal(sourceStale)
	}
	var output bytes.Buffer
	if err := run(t.Context(), []string{"replica-status", "--status-file", path, "--max-age=10m"}, &output); err != nil {
		t.Fatal("custom age was ignored", err)
	}
}

func TestReplicaStatusFileKeepsReadersOnCompleteSnapshots(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	directory := t.TempDir()
	publisher, err := openReplicaStatusPublisher(path, directory, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = publisher.lock.Close() }()
	if second, err := openReplicaStatusPublisher(path, directory, ""); err == nil {
		second.finish(nil)
		t.Fatal("two workers published to the same path")
	}
	publisher.publish(replicaStatusRetrying, io.ErrUnexpectedEOF)
	initial, err := readReplicaStatusSnapshot(path)
	if err != nil {
		t.Fatal(err)
	}
	publisher.nextAttempt = time.Now().Add(time.Hour)
	publisher.publish(replicaStatusRetrying, io.ErrClosedPipe)
	throttled, err := readReplicaStatusSnapshot(path)
	if err != nil || !throttled.UpdatedAt.Equal(initial.UpdatedAt) || throttled.Error != initial.Error {
		t.Fatal("repeated updates bypassed the write interval", throttled, err)
	}
	done := make(chan error, 1)
	go func() {
		for range 100 {
			snapshot, err := readReplicaStatusSnapshot(path)
			if err != nil {
				done <- err
				return
			}
			if snapshot.State != replicaStatusStarting && snapshot.State != replicaStatusRetrying {
				done <- errors.New("reader observed an unexpected lifecycle state")
				return
			}
		}
		done <- nil
	}()
	for range 30 {
		publisher.nextAttempt = time.Time{}
		publisher.publish(replicaStatusRetrying, io.ErrUnexpectedEOF)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	publisher.finish(io.ErrClosedPipe)
	failed := readLiveStatusCLI(t, t.Context(), path, replicaStatusFailed, true)
	if failed.Error != io.ErrClosedPipe.Error() {
		t.Fatal(failed)
	}
}

func TestReplicaStatusFilePreservesOtherFiles(t *testing.T) {
	directory := t.TempDir()
	external := t.TempDir()
	unrelated := filepath.Join(external, "config.json")
	original := []byte(`{"version":1,"config":"keep"}`)
	if err := os.WriteFile(unrelated, original, 0o600); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(external, "linked")
	if err := os.Symlink(unrelated, linked); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{unrelated, linked, filepath.Join(directory, "status.json")} {
		if publisher, err := openReplicaStatusPublisher(path, directory, ""); err == nil {
			publisher.finish(nil)
			t.Fatalf("accepted a reserved or unrelated path %q", path)
		}
	}
	// The unrelated file is private to the test.
	actual, err := os.ReadFile(unrelated) //nolint:forbidigo // Trusted test fixture.
	if err != nil || !bytes.Equal(actual, original) {
		t.Fatal("status publisher modified an unrelated file", err)
	}
}
