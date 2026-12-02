package agentd

// adr: 20261128180407 amendment 1 — a fresh sandbox session's start splits
// into queue, place, relay and vmm stages plus the total, labelled by source
// and boot method; a stage with missing or skewed instants is not recorded.

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	dtopb "github.com/prometheus/client_model/go"

	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxStartedStages(t *testing.T) {
	m, err := NewMetrics(prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	m.sandboxStarted("image", "cold", sandboxStartTimes{created: t0, claimed: t0.Add(100 * time.Millisecond),
		placed: t0.Add(150 * time.Millisecond), booted: t0.Add(1150 * time.Millisecond), vmm: 900 * time.Millisecond})
	for stage, want := range map[string]float64{
		sandboxStageQueue: 0.1, sandboxStagePlace: 0.05, sandboxStageRelay: 0.1, sandboxStageVMM: 0.9, sandboxStageTotal: 1.15,
	} {
		h := m.sandboxStart.WithLabelValues(stage, "image", "cold").(prometheus.Histogram)
		if n := testutil.CollectAndCount(h); n != 1 {
			t.Fatalf("%s: %d series", stage, n)
		}
		if got := histogramSum(t, h); got < want-0.001 || got > want+0.001 {
			t.Errorf("%s = %.3f s, want %.3f", stage, got, want)
		}
	}

	// vmmd's boot longer than agentd saw (clock granularity) clamps relay
	// to zero; a created_at after the claim (skew) skips queue and total.
	m.sandboxStarted("preset", "restore", sandboxStartTimes{created: t0.Add(time.Second), claimed: t0,
		placed: t0, booted: t0.Add(100 * time.Millisecond), vmm: 200 * time.Millisecond})
	if got := histogramCount(t, m.sandboxStart.WithLabelValues(sandboxStageRelay, "preset", "restore").(prometheus.Histogram)); got != 1 {
		t.Errorf("relay count = %d, want 1", got)
	}
	for _, stage := range []string{sandboxStageQueue, sandboxStageTotal} {
		if got := histogramCount(t, m.sandboxStart.WithLabelValues(stage, "preset", "restore").(prometheus.Histogram)); got != 0 {
			t.Errorf("%s count = %d, want 0 under skew", stage, got)
		}
	}

	var nilMetrics *Metrics
	nilMetrics.sandboxStarted("preset", "cold", sandboxStartTimes{})
}

func TestSandboxStartLabels(t *testing.T) {
	for _, tc := range []struct {
		claim agentstore.SandboxClaim
		want  string
	}{
		{agentstore.SandboxClaim{}, "preset"},
		{agentstore.SandboxClaim{ImageKey: "k"}, "image"},
		{agentstore.SandboxClaim{ImageKey: "k", StartCmd: "serve"}, "template"},
		{agentstore.SandboxClaim{Browser: true}, "browser"},
		{agentstore.SandboxClaim{ForkOf: "sb_1", Browser: true}, "fork"},
		{agentstore.SandboxClaim{Preset: "ubuntu"}, "base"},
		{agentstore.SandboxClaim{Preset: "codex"}, "preset"},
	} {
		if got := sandboxStartSource(tc.claim); got != tc.want {
			t.Errorf("source(%+v) = %q, want %q", tc.claim, got, tc.want)
		}
	}
	if sandboxStartMethod(vmmdWakeRestore) != "restore" || sandboxStartMethod("COLD_BOOT") != "cold" {
		t.Error("method labels")
	}
}

// adr: 20261128180407 amendment 2 — only an ubuntu preset session without an
// image boots the Ubuntu base; one admitted through the image path boots
// its image.
func TestSandboxBase(t *testing.T) {
	for _, tc := range []struct {
		claim agentstore.SandboxClaim
		want  string
	}{
		{agentstore.SandboxClaim{Preset: "ubuntu"}, "ubuntu"},
		{agentstore.SandboxClaim{Preset: "ubuntu", ImageKey: "jobs/x.ext4"}, ""},
		{agentstore.SandboxClaim{Preset: "desktop", DesktopResolution: "1280x800"}, "desktop"},
		{agentstore.SandboxClaim{Preset: "image", ImageKey: "jobs/x.ext4"}, ""},
		{agentstore.SandboxClaim{Preset: "codex"}, ""},
		{agentstore.SandboxClaim{}, ""},
	} {
		if got := sandboxBase(tc.claim); got != tc.want {
			t.Errorf("sandboxBase(%+v) = %q, want %q", tc.claim, got, tc.want)
		}
	}
}

func histogramCount(t *testing.T, h prometheus.Histogram) uint64 {
	t.Helper()
	return dto(t, h).GetHistogram().GetSampleCount()
}

func histogramSum(t *testing.T, h prometheus.Histogram) float64 {
	t.Helper()
	return dto(t, h).GetHistogram().GetSampleSum()
}

func dto(t *testing.T, h prometheus.Histogram) *dtopb.Metric {
	t.Helper()
	var out dtopb.Metric
	if err := h.Write(&out); err != nil {
		t.Fatal(err)
	}
	return &out
}
