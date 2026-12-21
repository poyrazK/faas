package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/objectnode"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
)

func TestReplicaMetricsExportsStatusAndSourceSamples(t *testing.T) {
	dir := t.TempDir()
	statusPath, metricsPath := filepath.Join(dir, "status.json"), filepath.Join(dir, "follower.prom")
	args := []string{"replica-metrics", "--status-file", statusPath, "--metrics-file", metricsPath}
	export := func(wantErr bool) map[string]float64 {
		t.Helper()
		if err := run(t.Context(), args, io.Discard); (err != nil) != wantErr {
			t.Fatalf("export error = %v, want error = %t", err, wantErr)
		}
		text, err := os.ReadFile(metricsPath) //nolint:forbidigo // Bounded textfile in a test-owned directory.
		if err != nil {
			t.Fatal(err)
		}
		parser := expfmt.NewTextParser(model.LegacyValidation)
		families, err := parser.TextToMetricFamilies(bytes.NewReader(text))
		if err != nil {
			t.Fatal(err)
		}
		gauges := map[string]float64{}
		for name, family := range families {
			for _, m := range family.GetMetric() {
				key := name
				for _, label := range m.GetLabel() {
					if label.GetName() != "state" {
						t.Fatalf("unexpected label %s on %s", label.GetName(), name)
					}
					key += ":" + label.GetValue()
				}
				gauges[key] = m.GetGauge().GetValue()
			}
		}
		return gauges
	}
	assertGauge := func(gauges map[string]float64, name string, want int64) {
		t.Helper()
		value, ok := gauges["faas_object_node_follower_"+name]
		if !ok || value != float64(want) {
			t.Fatalf("%s = %v (present %t), want %d", name, value, ok, want)
		}
	}
	save := func(snapshot replicaStatusSnapshot) {
		t.Helper()
		if err := writeReplicaStatusSnapshot(statusPath, snapshot); err != nil {
			t.Fatal(err)
		}
	}

	if gauges := export(true); len(gauges) != 1 {
		t.Fatal("missing snapshot leaked old metrics", gauges)
	} else {
		assertGauge(gauges, "status_available", 0)
	}
	now := time.Now().UTC().Truncate(time.Second)
	checkedAt := now.Add(-5 * time.Second)
	sample := replicaStatusSnapshot{
		Version: 1, State: replicaStatusFollowing, UpdatedAt: now, LastSuccessfulSourceCheckAt: &checkedAt,
		Progress: &replicationFollowProgress{
			ReplicationProgress: objectnode.ReplicationProgress{Local: objectnode.ReplicationStatus{AppliedSequence: 12}, SourceSequence: 12, CaughtUp: true},
			Scrub: &replicationFollowScrubProgress{Report: &objectnode.ReplicaScrubReport{
				Status: objectnode.ScrubStatus{Failures: 2},
			}},
		},
	}
	save(sample)
	healthy := export(false)
	assertGauge(healthy, "status_available", 1)
	assertGauge(healthy, "status_updated_timestamp_seconds", now.Unix())
	assertGauge(healthy, "source_check_timestamp_seconds", checkedAt.Unix())
	assertGauge(healthy, "worker_state:following", 1)
	assertGauge(healthy, "worker_state:retrying", 0)
	assertGauge(healthy, "lag_records", 0)
	assertGauge(healthy, "scrub_failures", 2)
	if info, err := os.Stat(metricsPath); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatal("node_exporter cannot read the metrics output", info, err)
	}

	sample.State, sample.Error, sample.Progress.Error = replicaStatusRetrying, "private network error", "private entry error"
	sample.UpdatedAt = now.Add(time.Second)
	save(sample)
	retrying := export(false)
	assertGauge(retrying, "worker_state:following", 0)
	assertGauge(retrying, "worker_state:retrying", 1)
	assertGauge(retrying, "source_check_timestamp_seconds", checkedAt.Unix())
	if _, ok := retrying["faas_object_node_follower_lag_records"]; ok {
		t.Fatal("a failed attempt published an apparent lag observation")
	}

	recheckedAt := now.Add(2 * time.Second)
	sample.State, sample.Error, sample.Progress.Error = replicaStatusFollowing, "", ""
	sample.UpdatedAt, sample.LastSuccessfulSourceCheckAt = recheckedAt, &recheckedAt
	sample.Progress.SourceSequence = 18
	save(sample)
	recovered := export(false)
	assertGauge(recovered, "worker_state:following", 1)
	assertGauge(recovered, "source_check_timestamp_seconds", recheckedAt.Unix())
	assertGauge(recovered, "lag_records", 6)

	old := now.Add(-10 * time.Minute)
	sample.UpdatedAt, sample.LastSuccessfulSourceCheckAt = old, &old
	save(sample)
	stale := export(false)
	assertGauge(stale, "status_updated_timestamp_seconds", old.Unix())
	assertGauge(stale, "source_check_timestamp_seconds", old.Unix())
	if err := os.WriteFile(statusPath, []byte("{invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	unreadable := export(true)
	assertGauge(unreadable, "status_available", 0)
	if len(unreadable) != 1 {
		t.Fatal("unreadable input left a previously healthy metric", unreadable)
	}
}

func TestReplicaMetricsRefusesUnrelatedCollectorFiles(t *testing.T) {
	dir := t.TempDir()
	statusPath, metricsPath := filepath.Join(dir, "status.json"), filepath.Join(dir, "other.prom")
	contents := []byte("another_service_up 1\n")
	if err := os.WriteFile(metricsPath, contents, 0o644); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(dir, "link.prom")
	if err := os.Symlink(metricsPath, linked); err != nil {
		t.Fatal(err)
	}
	for _, output := range []string{metricsPath, linked} {
		if err := run(t.Context(), []string{"replica-metrics", "--status-file", statusPath, "--metrics-file", output}, io.Discard); err == nil || errors.Is(err, os.ErrNotExist) {
			t.Fatalf("accepted unrelated metrics output %s: %v", output, err)
		}
	}
	actual, err := os.ReadFile(metricsPath) //nolint:forbidigo // Trusted test fixture.
	if err != nil || !bytes.Equal(actual, contents) {
		t.Fatal("unrelated collector file was changed", err)
	}
}
