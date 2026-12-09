package objectnode

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

func TestReplicaVerificationCancellationInterruptsPacingWait(t *testing.T) {
	for _, workers := range []int{1, 2} {
		t.Run(strconv.Itoa(workers), func(t *testing.T) {
			testReplicaVerificationPacingCancellation(t, workers)
		})
	}
}

func testReplicaVerificationPacingCancellation(t *testing.T, workers int) {
	t.Helper()
	local := &Store{root: t.TempDir()}
	for _, name := range []string{"format.json", "recovery.json"}[:workers] {
		path := filepath.Join(local.root, name)
		if err := os.WriteFile(path, bytes.Repeat([]byte("x"), 32), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	limiter := rate.NewLimiter(1, 32)
	if !limiter.AllowN(time.Now(), limiter.Burst()) {
		t.Fatal("could not consume the initial burst")
	}
	scan := &replicaVerificationScan{limiter: limiter}
	var report ReplicaDataVerification
	done := make(chan error, 1)
	go func() {
		done <- local.verifyPromotionFiles(ctx, true, &report, scan, nil, nil, workers, 0)
	}()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	waiting := time.NewTimer(3 * time.Second)
	defer waiting.Stop()
	// Each concurrent worker reserves a full burst on the shared limiter.
	for limiter.Tokens() > -float64(workers*limiter.Burst())+4 {
		select {
		case err := <-done:
			t.Fatal("the scan exited before reserving read bytes", err)
		case <-waiting.C:
			t.Fatalf("%d workers did not enter the pacing wait", workers)
		case <-ticker.C:
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || report.FilesVerified != 0 || report.BytesVerified != 0 {
			t.Fatal("verification advanced after cancellation", report, err)
		}
	case <-time.After(time.Second):
		t.Fatal("verification did not leave the pacing wait")
	}
}

func TestReplicaVerificationPacingReportsDeadline(t *testing.T) {
	primary, directory := replicationPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	report, err := ReplicaPreflightWithOptions(ctx, directory, localReplicationSource{primary}, ReplicaPreflightOptions{
		VerifyData: true, VerifyBytesPerSecond: 1,
	})
	if !errors.Is(err, context.DeadlineExceeded) || report.Reason != "data_verification_canceled" ||
		report.Verification == nil || report.Verification.State != "canceled" || report.Verification.Phase != "payloads" {
		t.Fatal("a pacing deadline was not reported as cancellation", report, err)
	}
}
