package imaged

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/sched"
)

func TestExecutionProfileBaseStagingIsOptInAndSeparate(t *testing.T) {
	ctx := context.Background()
	puller := newTwoLayerPuller(t)
	hs := newBaseHarness(t, puller, &callCountingBuilder{})
	env := map[string]string{}
	lookup := func(key string) string { return env[key] }
	if got, err := hs.h.EnsureExecutionProfileBases(ctx, "amd64", lookup); err != nil || len(got) != 0 || puller.manifestCalls != 0 {
		t.Fatalf("unconfigured profile fetched image: %+v, %v", got, err)
	}
	env[PythonDataBaseRefEnv] = "ghcr.io/poyrazk/execution-python-data-v1:latest"
	if _, err := hs.h.EnsureExecutionProfileBases(ctx, "amd64", lookup); err == nil || puller.manifestCalls != 0 {
		t.Fatal("unpinned profile fetched image")
	}
	env[PythonDataBaseRefEnv] = "ghcr.io/poyrazk/execution-python-data-v1@sha256:" + strings.Repeat("a", 64)
	if _, err := hs.h.EnsureExecutionProfileBases(ctx, "arm64", lookup); err == nil || puller.manifestCalls != 0 {
		t.Fatal("unsupported architecture fetched image")
	}
	got, err := hs.h.EnsureExecutionProfileBases(ctx, "amd64", lookup)
	if err != nil || len(got) != 1 || got[0].Runtime != "python-data-v1" {
		t.Fatalf("profile staging=%+v, %v", got, err)
	}
	if _, err := hs.be.Get(ctx, sched.BaseKeyForArch("python-data-v1", "amd64")); err != nil {
		t.Fatal(err)
	}
	if _, err := hs.be.Get(ctx, sched.BaseKeyForArch("python313", "amd64")); err == nil {
		t.Fatal("profile overwrote standard runtime base")
	}
	got, err = hs.h.EnsureExecutionProfileBases(ctx, "amd64", lookup)
	if err != nil || len(got) != 1 || !got[0].Skipped {
		t.Fatalf("shared profile base restaged: %+v, %v", got, err)
	}
}

type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLog) contains(s string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Contains(l.buf.String(), s)
}

// adr: 171 — a run profile's staging never stops imaged, and "run profile
// ready", which an operator waits for before offering the profile, is logged
// only when the base, its layer and a clean scan are all in place.
func TestRunProfileIsReadyOnlyWhenItsRunsCanBoot(t *testing.T) {
	const ready = "imaged: run profile ready"
	const pinned = "ghcr.io/poyrazk/execution-python-data-v1@sha256:"
	for _, tc := range []struct {
		name string
		// firstErr fails the first attempt's scan, critical is what every scan
		// finds, and refUnpinned fails the first attempt's staging.
		refUnpinned bool
		firstErr    error
		critical    int
		firstLog    string
		wantReady   bool
	}{
		{name: "staged at startup", wantReady: true},
		{name: "a failed stage is retried", refUnpinned: true, firstLog: "was not staged", wantReady: true},
		{name: "a failed scan is retried", firstErr: errors.New("no database"), firstLog: "did not complete", wantReady: true},
		{name: "a fixable critical needs a new image", critical: 1, firstLog: "pin a patched image"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			builder := &markerRecordingBuilder{markers: map[string]string{}, modes: map[string]os.FileMode{}}
			hs := newBaseHarness(t, newTwoLayerPuller(t), builder)
			logs := &lockedLog{}
			hs.h.log = slog.New(slog.NewTextHandler(logs, nil))
			hs.h.sandboxBaseRetryFirst = 200 * time.Millisecond
			var mu sync.Mutex
			scans := 0
			hs.h.grypeRun = func(context.Context, string) (*ScanResult, error) {
				mu.Lock()
				defer mu.Unlock()
				scans++
				if scans == 1 && tc.firstErr != nil {
					return nil, tc.firstErr
				}
				result := &ScanResult{}
				for range tc.critical {
					result.SeverityCounts.Critical++
					result.Vulnerabilities = append(result.Vulnerabilities, Vulnerability{Severity: SeverityCritical, FixedIn: "1.2.3"})
				}
				return result, nil
			}
			started := false
			lookup := func(key string) string {
				mu.Lock()
				defer mu.Unlock()
				switch key {
				case ExecutionMarkerLayersEnv:
					return "1"
				case PythonDataBaseRefEnv:
					if tc.refUnpinned && !started {
						return "ghcr.io/poyrazk/execution-python-data-v1:latest"
					}
					return pinned + strings.Repeat("a", 64)
				}
				return ""
			}
			hs.h.StageExecutionProfiles(ctx, "amd64", lookup)
			if tc.firstLog != "" && (!logs.contains(tc.firstLog) || logs.contains(ready)) {
				t.Fatalf("after the first attempt the log is %q", logs.buf.String())
			}
			mu.Lock()
			started = true
			mu.Unlock()
			if !tc.wantReady {
				return
			}
			deadline := time.Now().Add(10 * time.Second)
			for !logs.contains(ready) {
				if time.Now().After(deadline) {
					t.Fatal("the profile never became ready")
				}
				time.Sleep(10 * time.Millisecond)
			}
			for _, key := range []string{sched.BaseKeyForArch("python-data-v1", "amd64"), "layers/run-python-data-v1.ext4"} {
				rc, err := hs.be.Get(ctx, key)
				if err != nil {
					t.Fatalf("ready without %s: %v", key, err)
				}
				_ = rc.Close()
			}
			if builder.markers["layers/run-python-data-v1.ext4"] != pythonDataExecutionMarker {
				t.Fatalf("data marker = %q", builder.markers["layers/run-python-data-v1.ext4"])
			}
		})
	}
}
