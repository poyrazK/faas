package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectnode"
)

func TestReplicaPreflightPacesAndCancelsLargeFollowerVerification(t *testing.T) {
	primary, directory, source := followFixture(t, false)
	body := strings.Repeat("x", 4*api.ObjectNodeBackupBufferBytes)
	if _, err := primary.Put(t.Context(), "test-bucket", "large", strings.NewReader(body), int64(len(body)), objectnode.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	catchUp, err := objectnode.CatchUpReplica(t.Context(), directory, source, objectnode.CatchUpOptions{
		MaxEntries: api.ObjectNodeReplicationBatch, MaxBytes: api.ObjectNodeReplicationStepBytes,
	})
	if err != nil || !catchUp.CaughtUp {
		t.Fatal(catchUp, err)
	}

	t.Run("parallel progress and shared rate", func(t *testing.T) {
		serial, err := objectnode.ReplicaPreflightWithOptions(t.Context(), directory, source, objectnode.ReplicaPreflightOptions{VerifyData: true})
		if err != nil || serial.Verification == nil || serial.Verification.State != "verified" {
			t.Fatal(serial.Reason, serial.Verification, err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		limit := int64(len(body))
		var last objectnode.ReplicaVerificationProgress
		var partial bool
		report, err := objectnode.ReplicaPreflightWithOptions(ctx, directory, source, objectnode.ReplicaPreflightOptions{
			VerifyData: true, VerifyWorkers: 4, VerifyBytesPerSecond: limit,
			VerifyProgress: func(p objectnode.ReplicaVerificationProgress) {
				partial = partial || p.BytesRead > p.BytesVerified
				last = p
			},
		})
		verified := report.Verification
		if err != nil || verified == nil || verified.State != "verified" ||
			!partial || last.BytesRead != verified.BytesVerified || last.BytesRead < 2*int64(len(body)) {
			t.Fatal("the scan did not report an in-progress payload and its verified end", report.Reason, verified, last, err)
		}
		if verified.FilesVerified != serial.Verification.FilesVerified || verified.BytesVerified != serial.Verification.BytesVerified {
			t.Fatal("serial and parallel verified totals differ", serial.Verification, verified)
		}
		minDuration := time.Duration(verified.BytesVerified-api.ObjectNodeBackupBufferBytes) * time.Second / time.Duration(limit)
		if elapsed := time.Duration(verified.ElapsedMS * float64(time.Millisecond)); elapsed < minDuration-50*time.Millisecond {
			t.Fatalf("verification exceeded %d bytes per second plus the burst, elapsed %v", limit, elapsed)
		}
	})

	t.Run("cancel during a paced scan", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		var timer *time.Timer
		var last objectnode.ReplicaVerificationProgress
		report, err := objectnode.ReplicaPreflightWithOptions(ctx, directory, source, objectnode.ReplicaPreflightOptions{
			VerifyData: true, VerifyBytesPerSecond: 1,
			VerifyProgress: func(p objectnode.ReplicaVerificationProgress) {
				if p.Phase == "payloads" && timer == nil {
					timer = time.AfterFunc(150*time.Millisecond, cancel)
				}
				last = p
			},
		})
		if timer != nil {
			timer.Stop()
		}
		verification := report.Verification
		if !errors.Is(err, context.Canceled) || report.Reason != "data_verification_canceled" ||
			verification == nil || verification.Phase != "payloads" || verification.BytesVerified != 0 ||
			last.BytesRead == 0 || last.ElapsedMS > 2000 {
			t.Fatal("the paced scan did not stop promptly with incomplete progress", report.Reason, verification, last, err)
		}
	})
}
