package state_test

// adr: 435

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/imagechain"
	"github.com/onebox-faas/faas/pkg/state"
)

type baseScanTestStore interface {
	state.BaseImageProducerStore
	state.BaseImageScanStore
}

// Real layer consumption and private store facts, not native scan/boot proof.
func baseScanFixture(t *testing.T, s baseScanTestStore) (state.BaseImageScanInput, state.BaseImageProducer) {
	t.Helper()
	base, err := s.PublishBaseImageProducer(t.Context(), state.BaseProducerFixture(t, "base/scan-fixture.ext4", "base layer"))
	if err != nil {
		t.Fatal(err)
	}
	report := &api.ScanResult{ImageDigest: base.Input.SourceReference, ArtifactDigest: base.Input.Artifact.Digest, ScannerVersion: "0.116.0", ScannerDBStatus: "valid", ScannerDBVersion: "v6.0.2", ScannerDBBuiltAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano), SeverityCounts: api.SeverityCounts{Low: 1}, Vulnerabilities: []api.Vulnerability{{ID: "CVE-fixture", Severity: "LOW", Package: "base", Paths: []string{"/base/file"}}}}
	return state.BaseImageScanInput{ID: uuid.NewString(), BaseProducerID: base.ID, BaseInputHash: base.InputHash, Artifact: base.Input.Artifact, SourceReference: base.Input.SourceReference, Status: "complete", ScannerName: "grype", Report: report}, base
}

func baseScanLifecycle(t *testing.T, s baseScanTestStore) {
	in, base := baseScanFixture(t, s)
	start := time.Now().UTC()
	value, err := s.PublishBaseImageScan(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if value.ScannedAt.Before(start.Add(-time.Second)) || value.ScannedAt.Before(base.PublishedAt) || value.ExpiresAt.Sub(value.ScannedAt) != api.ApplicationStandardArtifactScanTTL || value.Input.Report.ScannedAt != "" {
		t.Fatal("base scan clock was not storage owned")
	}
	retry, err := s.PublishBaseImageScan(t.Context(), in)
	if err != nil || retry.InputHash != value.InputHash || !retry.ScannedAt.Equal(value.ScannedAt) || !retry.ExpiresAt.Equal(value.ExpiresAt) {
		t.Fatalf("retry renewed base scan: %v", err)
	}
	in.Report.Vulnerabilities[0].Paths[0] = "caller mutation"
	value.Result.Vulnerabilities[0].Paths[0] = "returned result mutation"
	value.Input.Report.Vulnerabilities[0].Paths[0] = "returned input mutation"
	got, err := s.GetFreshBaseImageScan(t.Context(), base.ID, base.InputHash)
	if err != nil || got.Result.Vulnerabilities[0].Paths[0] != "/base/file" || got.Input.Report.Vulnerabilities[0].Paths[0] != "/base/file" {
		t.Fatalf("base scan buffers aliased: %v", err)
	}
	failed := got.Input
	failed.ID, failed.Status, failed.Failure, failed.ScannerName, failed.Report = uuid.NewString(), "failed", "scanner_unavailable", "", nil
	if _, err := s.PublishBaseImageScan(t.Context(), failed); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetFreshBaseImageScan(t.Context(), base.ID, base.InputHash); !errors.Is(err, state.ErrApplicationStandardRuntimeStale) {
		t.Fatalf("failed base scan remained fresh: %v", err)
	}
	history, err := s.GetCurrentBaseImageScan(t.Context(), base.Input.Artifact.StorageKey)
	if err != nil || history.ID != failed.ID || history.Result.Status != "failed" {
		t.Fatalf("failed scan history missing: %v", err)
	}
	if _, err := s.PublishBaseImageScan(t.Context(), got.Input); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("historical success reactivated: %v", err)
	}
	newBase := base.Input
	newBase.ID = uuid.NewString()
	if _, err := s.PublishBaseImageProducer(t.Context(), newBase); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetCurrentBaseImageScan(t.Context(), base.Input.Artifact.StorageKey); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("replaced producer scan exposed: %v", err)
	}
	if _, err := s.PublishBaseImageScan(t.Context(), failed); !errors.Is(err, state.ErrApplicationStandardRuntimeStale) {
		t.Fatalf("replaced producer renewed scan: %v", err)
	}
}

func baseScanRefusals(t *testing.T, s baseScanTestStore) {
	in, base := baseScanFixture(t, s)
	for _, field := range []string{"hash", "digest", "bytes", "source", "scanner", "clock", "counts", "null matches", "old database", "future database"} {
		t.Run(field, func(t *testing.T) {
			bad := state.CloneBaseImageScan(state.BaseImageScan{Input: in}).Input
			bad.ID = uuid.NewString()
			switch field {
			case "hash":
				bad.BaseInputHash = strings.Repeat("0", 64)
			case "digest":
				bad.Artifact.Digest = imagechain.Digest([]byte("other"))
				bad.Report.ArtifactDigest = bad.Artifact.Digest
			case "bytes":
				bad.Artifact.Bytes++
			case "source":
				bad.SourceReference = "registry.example/other@" + base.Input.SourceDigest
				bad.Report.ImageDigest = bad.SourceReference
			case "scanner":
				bad.ScannerName = "other"
			case "clock":
				bad.Report.ScannedAt = time.Now().UTC().Format(time.RFC3339Nano)
			case "counts":
				bad.Report.SeverityCounts.Low = 0
			case "null matches":
				bad.Report.Vulnerabilities = nil
			case "old database":
				bad.Report.ScannerDBBuiltAt = time.Now().Add(-api.ApplicationStandardScannerDBMaxAge - time.Minute).UTC().Format(time.RFC3339Nano)
			case "future database":
				bad.Report.ScannerDBBuiltAt = time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
			}
			if _, err := s.PublishBaseImageScan(t.Context(), bad); err == nil {
				t.Fatal("unbound base scan accepted")
			}
			if _, err := s.GetCurrentBaseImageScan(t.Context(), in.Artifact.StorageKey); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("refusal changed current scan: %v", err)
			}
		})
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.PublishBaseImageScan(cancelled, in); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled scan published: %v", err)
	}
	if _, err := s.PublishBaseImageScan(t.Context(), in); err != nil {
		t.Fatalf("valid retry refused: %v", err)
	}
}

// adr: 20261026181418 — a release makes its published base current again, with
// that base's newest scan, after another release's base replaced it.
func baseReselect(t *testing.T, s baseScanTestStore) {
	in, ours := baseScanFixture(t, s)
	key, source, guest := ours.Input.Artifact.StorageKey, ours.Input.SourceReference, ours.Input.GuestInitDigest
	passed, err := s.PublishBaseImageScan(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := s.PublishBaseImageProducer(t.Context(), state.BaseProducerFixture(t, key, "another release's layer"))
	if err != nil || theirs.Input.SourceReference == source {
		t.Fatalf("fixture: another release's base = %q, %v", theirs.Input.SourceReference, err)
	}

	latest, err := s.LatestBaseImageProducer(t.Context(), key, source, guest)
	if err != nil || latest.ID != ours.ID || latest.InputHash != ours.InputHash {
		t.Fatalf("latest = %s, %v; want our replaced %s", latest.ID, err, ours.ID)
	}
	for name, args := range map[string][3]string{
		"another key":        {"base/other.ext4", source, guest},
		"another image":      {key, "registry.example/none@" + ours.Input.SourceDigest, guest},
		"another guest-init": {key, source, imagechain.Digest([]byte("other init"))},
	} {
		if _, err := s.LatestBaseImageProducer(t.Context(), args[0], args[1], args[2]); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("%s: %v, want not found", name, err)
		}
	}

	requireCurrent := func(want state.BaseImageProducer, scanID string) {
		t.Helper()
		current, err := s.GetCurrentBaseImageProducer(t.Context(), key)
		if err != nil || current.ID != want.ID {
			t.Fatalf("current = %s, %v; want %s", current.ID, err, want.ID)
		}
		scan, err := s.GetCurrentBaseImageScan(t.Context(), key)
		if scanID == "" {
			if !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("an unscanned base has the scan %s, %v", scan.ID, err)
			}
			return
		}
		if err != nil || scan.ID != scanID {
			t.Fatalf("current scan = %s, %v; want %s", scan.ID, err, scanID)
		}
	}
	for range 2 { // selecting the current one again changes nothing
		if got, err := s.SelectBaseImageProducer(t.Context(), ours.ID, theirs.ID); err != nil || got.ID != ours.ID {
			t.Fatalf("select = %s, %v", got.ID, err)
		}
		requireCurrent(ours, passed.ID)
	}
	if _, err := s.GetFreshBaseImageScan(t.Context(), ours.ID, ours.InputHash); err != nil {
		t.Fatalf("the selected base lost its scan: %v", err)
	}

	// A newer failed scan wins over the older pass.
	failed := passed.Input
	failed.ID, failed.Status, failed.Failure, failed.ScannerName, failed.Report = uuid.NewString(), "failed", "scanner_unavailable", "", nil
	if _, err := s.PublishBaseImageScan(t.Context(), failed); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectBaseImageProducer(t.Context(), theirs.ID, ours.ID); err != nil {
		t.Fatal(err)
	}
	requireCurrent(theirs, "")
	if _, err := s.SelectBaseImageProducer(t.Context(), ours.ID, theirs.ID); err != nil {
		t.Fatal(err)
	}
	requireCurrent(ours, failed.ID)

	if _, err := s.SelectBaseImageProducer(t.Context(), uuid.NewString(), ours.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("select of an unknown base = %v", err)
	}
	requireCurrent(ours, failed.ID)

	// Another node changed the base after the caller chose one.
	refused := func(name, id, replacedID string, current state.BaseImageProducer) {
		t.Helper()
		if _, err := s.SelectBaseImageProducer(t.Context(), id, replacedID); !errors.Is(err, state.ErrApplicationStandardRuntimeStale) {
			t.Fatalf("%s: select = %v, want stale", name, err)
		}
		requireCurrent(current, "")
	}
	third, err := s.PublishBaseImageProducer(t.Context(), state.BaseProducerFixture(t, key, "a third release's layer"))
	if err != nil {
		t.Fatal(err)
	}
	refused("a third release's base became current", ours.ID, theirs.ID, third)
	again := ours.Input
	again.ID = uuid.NewString()
	newer, err := s.PublishBaseImageProducer(t.Context(), again)
	if err != nil {
		t.Fatal(err)
	}
	refused("our release published a newer base", ours.ID, third.ID, newer)
	if _, err := s.SelectBaseImageProducer(t.Context(), third.ID, newer.ID); err != nil {
		t.Fatal(err)
	}
	refused("the newer one was replaced again", ours.ID, third.ID, third)
	if _, err := s.SelectBaseImageProducer(t.Context(), newer.ID, third.ID); err != nil {
		t.Fatalf("select our newest base: %v", err)
	}
}

func TestMemBaseReselect(t *testing.T)      { baseReselect(t, state.NewMemStore()) }
func TestMemBaseScanLifecycle(t *testing.T) { baseScanLifecycle(t, state.NewMemStore()) }
func TestMemBaseScanRefusals(t *testing.T)  { baseScanRefusals(t, state.NewMemStore()) }
func TestMemBaseScanExpiredLease(t *testing.T) {
	s := state.NewMemStore()
	in, base := baseScanFixture(t, s)
	value, err := s.PublishBaseImageScan(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	// Model a formerly valid row; the private fresh read must refuse it.
	value.ScannedAt = time.Now().Add(-2 * api.ApplicationStandardArtifactScanTTL).UTC()
	value.ExpiresAt = value.ScannedAt.Add(api.ApplicationStandardArtifactScanTTL)
	value.Result = state.BaseScanResult(value.Input, value.ScannedAt)
	(*s.Mu()).Lock()
	(*s.BaseImageScans())[in.ID] = value
	(*s.Mu()).Unlock()
	if _, err := s.GetFreshBaseImageScan(t.Context(), base.ID, base.InputHash); !errors.Is(err, state.ErrApplicationStandardRuntimeStale) {
		t.Fatalf("expired scan remained fresh: %v", err)
	}
	retry, err := s.PublishBaseImageScan(t.Context(), in)
	if err != nil || !retry.ScannedAt.Equal(value.ScannedAt) || !retry.ExpiresAt.Equal(value.ExpiresAt) {
		t.Fatalf("expired retry extended scan: %v", err)
	}
}

// ADR-20261028102540: a renewal without rescanning is a new complete record
// that names the scan it copies; the reference is validated and canonical.
func TestMemBaseScanReusedScanReference(t *testing.T) {
	s := state.NewMemStore()
	in, _ := baseScanFixture(t, s)
	prior, err := s.PublishBaseImageScan(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	reused := state.CloneBaseImageScan(state.BaseImageScan{Input: in}).Input
	reused.ID, reused.ReusedScanID = uuid.NewString(), strings.ToUpper(prior.ID)
	value, err := s.PublishBaseImageScan(t.Context(), reused)
	if err != nil {
		t.Fatalf("reuse record refused: %v", err)
	}
	if value.Input.ReusedScanID != prior.ID || value.ID == prior.ID || value.InputHash == prior.InputHash {
		t.Fatalf("reuse record lost its reference: %+v", value.Input)
	}
	for name, mutate := range map[string]func(*state.BaseImageScanInput){
		"failed status": func(in *state.BaseImageScanInput) {
			in.Status, in.Failure, in.ScannerName, in.Report = "failed", "scanner_unavailable", "", nil
		},
		"self reference": func(in *state.BaseImageScanInput) { in.ReusedScanID = in.ID },
		"not a UUID":     func(in *state.BaseImageScanInput) { in.ReusedScanID = "scan-1" },
		"nil UUID":       func(in *state.BaseImageScanInput) { in.ReusedScanID = uuid.Nil.String() },
	} {
		t.Run(name, func(t *testing.T) {
			bad := state.CloneBaseImageScan(state.BaseImageScan{Input: in}).Input
			bad.ID, bad.ReusedScanID = uuid.NewString(), prior.ID
			mutate(&bad)
			if _, err := s.PublishBaseImageScan(t.Context(), bad); !errors.Is(err, state.ErrInvalidArgument) {
				t.Fatalf("invalid reuse reference accepted: %v", err)
			}
		})
	}
}
