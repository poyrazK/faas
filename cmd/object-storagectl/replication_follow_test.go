package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectnode"
	"github.com/onebox-faas/faas/pkg/s3gateway"
)

func followFixture(t testing.TB, replica bool) (*objectnode.Store, string, *objectnode.HTTPReplicationSource) {
	t.Helper()
	directory, seed, follower := filepath.Join(t.TempDir(), "primary"), filepath.Join(t.TempDir(), "seed"), filepath.Join(t.TempDir(), "follower")
	node, err := objectnode.Open(directory)
	if err != nil {
		t.Fatal(err)
	}
	if err = node.CreateBucket("test-bucket"); err != nil {
		t.Fatal(err)
	}
	if err = node.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = objectnode.EnableReplication(t.Context(), directory); err != nil {
		t.Fatal(err)
	}
	if _, err = objectnode.Backup(t.Context(), directory, seed); err != nil {
		t.Fatal(err)
	}
	if _, err = objectnode.BootstrapReplica(t.Context(), seed, follower); err != nil {
		t.Fatal(err)
	}
	if replica {
		local, err := objectnode.ReadReplicationStatus(follower)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = objectnode.ConfigureDurability(t.Context(), directory, objectnode.DurabilityReplica, local.NodeID); err != nil {
			t.Fatal(err)
		}
	}
	node, err = objectnode.Open(directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = node.Close() })
	h, err := s3gateway.NewDiskHandler(s3gateway.DiskConfig{Store: node, AccessKeyID: "follow-cli", SecretAccessKey: "follow-cli", Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	source, err := objectnode.NewHTTPReplicationSource(server.URL, "us-east-1", "follow-cli", "follow-cli")
	if err != nil {
		t.Fatal(err)
	}
	return node, follower, source
}

type followProgressWriter struct {
	receive func(replicationFollowProgress)
}

func (w followProgressWriter) Write(body []byte) (int, error) {
	var p replicationFollowProgress
	if err := json.Unmarshal(body, &p); err != nil {
		return 0, err
	}
	w.receive(p)
	return len(body), nil
}

type observedFollowSource struct {
	*objectnode.HTTPReplicationSource
	wait      func(context.Context, objectnode.ReplicationWaitCursor) (objectnode.ReplicationStatus, error)
	headCalls int
	waitCalls int
}

func (s *observedFollowSource) Head(ctx context.Context) (objectnode.ReplicationStatus, error) {
	s.headCalls++
	return s.HTTPReplicationSource.Head(ctx)
}

func (s *observedFollowSource) WaitForChange(ctx context.Context, cursor objectnode.ReplicationWaitCursor) (objectnode.ReplicationStatus, error) {
	if err := ctx.Err(); err != nil {
		return objectnode.ReplicationStatus{}, err
	}
	s.waitCalls++
	if s.wait != nil {
		return s.wait(ctx, cursor)
	}
	return s.HTTPReplicationSource.WaitForChange(ctx, cursor)
}

func TestFollowReplicaDrainsPartialBatchesBeforeWaiting(t *testing.T) {
	primary, directory, httpSource := followFixture(t, true)
	for _, key := range []string{"first", "second", "third"} {
		if _, err := primary.Put(t.Context(), "test-bucket", key, strings.NewReader(key[:1]+"ayload!"), 8, objectnode.PutOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	source := &observedFollowSource{HTTPReplicationSource: httpSource}
	var progress []replicationFollowProgress
	writer := followProgressWriter{receive: func(p replicationFollowProgress) {
		progress = append(progress, p)
		if p.CaughtUp {
			cancel()
		}
	}}
	if err := followReplica(ctx, directory, source, objectnode.CatchUpOptions{MaxEntries: 1, MaxBytes: 2}, true, writer); err != nil {
		t.Fatal(err)
	}
	if len(progress) < 12 || !progress[len(progress)-1].CaughtUp || source.waitCalls != 0 {
		t.Fatal("backlog was paced or waited before being drained", len(progress), source.waitCalls)
	}
	for _, p := range progress[:len(progress)-1] {
		if p.WaitCursor != nil || p.CaughtUp || p.Follow.ChangeWaits != 0 || p.BytesTransferred > 2 || p.EntriesApplied > 1 || p.ConfirmedSequence == nil || *p.ConfirmedSequence != p.Local.AppliedSequence {
			t.Fatal("bounded partial work was waited on or confirmed prematurely", p)
		}
	}
	if err := primary.WaitForReplica(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestFollowReplicaIdleChangeConfirmsAppliedData(t *testing.T) {
	primary, directory, httpSource := followFixture(t, true)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	entered := make(chan struct{}, 1)
	source := &observedFollowSource{HTTPReplicationSource: httpSource}
	source.wait = func(ctx context.Context, cursor objectnode.ReplicationWaitCursor) (objectnode.ReplicationStatus, error) {
		select {
		case entered <- struct{}{}:
		default:
		}
		return httpSource.WaitForChange(ctx, cursor)
	}
	done := make(chan error, 1)
	writer := followProgressWriter{receive: func(p replicationFollowProgress) {
		if p.CaughtUp && p.Local.AppliedSequence == 1 && p.ConfirmedSequence != nil && *p.ConfirmedSequence == 1 {
			cancel()
		}
	}}
	go func() {
		done <- followReplica(ctx, directory, source, objectnode.CatchUpOptions{MaxEntries: api.ObjectNodeReplicationBatch, MaxBytes: api.ObjectNodeReplicationStepBytes}, true, writer)
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("follower never became idle")
	}
	if _, err := primary.Put(t.Context(), "test-bucket", "new", strings.NewReader("new"), 3, objectnode.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	local, err := objectnode.ReadReplicationStatus(directory)
	if err != nil || local.AppliedSequence != 1 || local.ReceivedSequence != 1 {
		t.Fatal("change notification did not lead to verified catch-up", local, err)
	}
	if err = primary.WaitForReplica(t.Context()); err != nil {
		t.Fatal("applied data was not confirmed", err)
	}
}

func TestFollowReplicaReconnectsAfterWaitFailureWithoutRecopying(t *testing.T) {
	_, directory, httpSource := followFixture(t, false)
	source := &observedFollowSource{HTTPReplicationSource: httpSource}
	source.wait = func(context.Context, objectnode.ReplicationWaitCursor) (objectnode.ReplicationStatus, error) {
		return objectnode.ReplicationStatus{}, io.ErrUnexpectedEOF
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var last replicationFollowProgress
	writer := followProgressWriter{receive: func(p replicationFollowProgress) {
		last = p
		if p.Follow.Reconnects == 1 {
			cancel()
		}
	}}
	if err := followReplica(ctx, directory, source, objectnode.CatchUpOptions{MaxEntries: 1, MaxBytes: 1}, true, writer); err != nil {
		t.Fatal(err)
	}
	if source.headCalls != 2 || source.waitCalls != 1 || last.EntriesApplied != 0 || last.BytesTransferred != 0 || last.Follow.Retries != 1 || last.Follow.Reconnects != 1 || last.Follow.ChangeWaits != 1 || last.Follow.LagRecords != 0 {
		t.Fatal("reconnect lost its position or telemetry", source.headCalls, source.waitCalls, last)
	}
}

func TestFollowReplicaStopsOnPermanentWaitErrors(t *testing.T) {
	for _, failure := range []error{objectnode.ErrReplicaReseed, objectnode.ErrReplicationFork, objectnode.ErrCorrupt, objectnode.ErrInvalid} {
		t.Run(failure.Error(), func(t *testing.T) {
			_, directory, httpSource := followFixture(t, false)
			source := &observedFollowSource{HTTPReplicationSource: httpSource}
			source.wait = func(context.Context, objectnode.ReplicationWaitCursor) (objectnode.ReplicationStatus, error) {
				return objectnode.ReplicationStatus{}, failure
			}
			if err := followReplica(t.Context(), directory, source, objectnode.CatchUpOptions{MaxEntries: 1, MaxBytes: 1}, true, io.Discard); !errors.Is(err, failure) {
				t.Fatal("permanent failure was retried", err)
			}
			if source.headCalls != 1 || source.waitCalls != 1 {
				t.Fatal("permanent failure was retried", source.headCalls, source.waitCalls)
			}
		})
	}
}

type failedProfileSource struct {
	*objectnode.HTTPReplicationSource
}

func (s failedProfileSource) Head(context.Context) (objectnode.ReplicationStatus, error) {
	return objectnode.ReplicationStatus{}, io.ErrUnexpectedEOF
}

func TestFollowReplicaEmitsFailedAttemptProfile(t *testing.T) {
	_, directory, source := followFixture(t, false)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var observed replicationFollowProgress
	writer := followProgressWriter{receive: func(p replicationFollowProgress) {
		observed = p
		cancel()
	}}
	if err := followReplica(ctx, directory, failedProfileSource{source}, objectnode.CatchUpOptions{MaxEntries: 1, MaxBytes: 1}, true, writer); err != nil {
		t.Fatal(err)
	}
	if observed.Error == "" || observed.ObservedAt.IsZero() || observed.Profile.SourceCheckMS <= 0 || observed.Profile.TotalMS < observed.Profile.SourceCheckMS || observed.EntriesApplied != 0 || observed.ConfirmedSequence != nil {
		t.Fatal("failed attempt was omitted or became proof", observed)
	}
}

func TestFollowReplicaScrubsOnlyAfterDrainingBacklog(t *testing.T) {
	primary, directory, httpSource := followFixture(t, false)
	if _, err := primary.Put(t.Context(), "test-bucket", "initial", strings.NewReader("initial"), 7, objectnode.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	source := &observedFollowSource{HTTPReplicationSource: httpSource}
	// Make new data available when the scrub wait ends. The next scrub step
	// is due at the same time, so replay must win.
	source.wait = func(wait context.Context, _ objectnode.ReplicationWaitCursor) (objectnode.ReplicationStatus, error) {
		<-wait.Done()
		if _, err := primary.Put(ctx, "test-bucket", "second", strings.NewReader("second"), 6, objectnode.PutOptions{}); err != nil {
			t.Fatal(err)
		}
		return objectnode.ReplicationStatus{}, wait.Err()
	}
	var first *objectnode.ReplicaScrubReport
	var sawBacklog bool
	var last replicationFollowProgress
	writer := followProgressWriter{receive: func(p replicationFollowProgress) {
		last = p
		if first == nil && !p.CaughtUp {
			if p.Scrub != nil {
				t.Fatal("scrub ran while draining the initial backlog", p.Scrub)
			}
			return
		}
		if p.Scrub == nil || p.Scrub.Error != "" || p.Scrub.Report == nil || p.Follow.Retries != 0 {
			t.Fatal("scrub progress or replication retries", p.Scrub, p.Follow)
		}
		report := p.Scrub.Report
		if first == nil {
			if report.Status.State != "running" || report.Status.BytesRead != 1 || p.Local.AppliedSequence != 1 {
				t.Fatal("first idle scrub step", report, p.Local)
			}
			first = report
			return
		}
		if !p.CaughtUp {
			sawBacklog = true
			if report.Status.BytesRead != first.Status.BytesRead {
				t.Fatal("scrub advanced with replication work outstanding", report)
			}
			return
		}
		if report.Status.RunID != first.Status.RunID || report.Status.BytesRead != 2 ||
			report.Current.AppliedSequence != 2 || report.Status.Replica == nil || *report.Status.Replica != first.Current {
			t.Fatal("scan did not resume after replay", report)
		}
		cancel()
	}}
	settings := replicaFollowMaintenance{scrub: replicationFollowScrub{enabled: true, maxBytes: 1}}
	if err := followReplicaWithMaintenance(ctx, directory, source, objectnode.CatchUpOptions{MaxEntries: 1, MaxBytes: 2}, true, settings, writer); err != nil {
		t.Fatal(err)
	}
	if !sawBacklog || !last.CaughtUp || last.Local.AppliedSequence != 2 || source.waitCalls != 1 {
		t.Fatal("the follower did not prioritize new data", sawBacklog, last.Local, source.waitCalls)
	}
}

func TestFollowReplicaScrubResumesCheckpoint(t *testing.T) {
	primary, directory, source := followFixture(t, false)
	if _, err := primary.Put(t.Context(), "test-bucket", "key", strings.NewReader("payload"), 7, objectnode.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	options := objectnode.CatchUpOptions{MaxEntries: 1, MaxBytes: 1024}
	stateDir := filepath.Join(t.TempDir(), "scrub")
	run := func(budget int64, untilComplete bool) objectnode.ReplicaScrubReport {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		var report objectnode.ReplicaScrubReport
		writer := followProgressWriter{receive: func(p replicationFollowProgress) {
			if !p.CaughtUp {
				return
			}
			if p.Scrub == nil || p.Scrub.Error != "" || p.Scrub.Report == nil || p.Follow.Retries != 0 {
				t.Fatal("expected idle scrub progress", p.Scrub, p.Follow)
			}
			report = *p.Scrub.Report
			if !untilComplete || report.Status.State == "complete" {
				cancel()
			}
		}}
		settings := replicaFollowMaintenance{scrub: replicationFollowScrub{enabled: true, maxBytes: budget, stateDir: stateDir}}
		if err := followReplicaWithMaintenance(ctx, directory, source, options, true, settings, writer); err != nil {
			t.Fatal(err)
		}
		return report
	}
	first := run(1, false)
	if first.Status.State != "running" || first.Status.BytesRead != 1 {
		t.Fatal(first)
	}
	paused, err := objectnode.ReplicaScrub(t.Context(), directory, objectnode.ReplicaScrubOptions{StatusOnly: true, StateDir: stateDir})
	if err != nil || paused.Status.RunID != first.Status.RunID || paused.Status.CurrentOffset != first.Status.CurrentOffset {
		t.Fatal("manual scrub could not read the worker's checkpoint", paused, err)
	}
	finished := run(7, true)
	if finished.Status.RunID != first.Status.RunID || finished.Status.State != "complete" ||
		finished.Status.Failures != 0 || finished.Status.BytesRead != 14 || finished.Status.LastVerifiedPosition == nil ||
		*finished.Status.LastVerifiedPosition != first.Current {
		t.Fatal("worker did not finish the same scan across idle waits", finished)
	}
	reopened := run(1, false)
	if reopened.Status.RunID != first.Status.RunID || !reopened.Status.CompletedAt.Equal(finished.Status.CompletedAt) ||
		reopened.Status.LastVerifiedPosition == nil || *reopened.Status.LastVerifiedPosition != first.Current {
		t.Fatal("recent completed scan was not reused after restart", reopened)
	}
}

func TestFollowReplicaContinuesAfterScrubError(t *testing.T) {
	primary, directory, source := followFixture(t, false)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	var last replicationFollowProgress
	writer := followProgressWriter{receive: func(p replicationFollowProgress) {
		if !p.CaughtUp {
			return
		}
		last = p
		if p.Scrub == nil || p.Scrub.Error == "" || p.Error != "" || p.Follow.Retries != 0 {
			t.Fatal("expected only a scrub error", p.Scrub, p.Error, p.Follow)
		}
		if p.Local.AppliedSequence == 1 {
			cancel()
			return
		}
		if _, err := primary.Put(ctx, "test-bucket", "new", strings.NewReader("new"), 3, objectnode.PutOptions{}); err != nil {
			t.Fatal(err)
		}
	}}
	settings := replicaFollowMaintenance{scrub: replicationFollowScrub{enabled: true, maxBytes: 1, stateDir: filepath.Join(directory, "inside")}}
	if err := followReplicaWithMaintenance(ctx, directory, source, objectnode.CatchUpOptions{MaxEntries: 1, MaxBytes: 3}, true, settings, writer); err != nil {
		t.Fatal(err)
	}
	if last.Local.AppliedSequence != 1 {
		t.Fatal("scrub error stalled replication", last.Local)
	}
}

func TestReplicaCatchUpValidatesScrubFlags(t *testing.T) {
	for _, tc := range []struct {
		flags []string
		want  string
	}{
		{[]string{"--scrub"}, "--scrub requires --follow"},
		{[]string{"--follow", "--scrub", "--scrub-bytes-per-step=0"}, objectnode.ErrInvalid.Error()},
		{[]string{"--follow", "--scrub", "--scrub-bytes-per-step=67108865"}, objectnode.ErrInvalid.Error()},
		{[]string{"--follow", "--scrub-state-dir=elsewhere"}, "scrub settings require --scrub"},
	} {
		args := append([]string{"replica-catch-up", "--data-dir=unused"}, tc.flags...)
		if err := runReplication(t.Context(), args, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("flags %v returned %v, want %q", tc.flags, err, tc.want)
		}
	}
}
