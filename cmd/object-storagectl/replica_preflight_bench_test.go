package main

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectnode"
)

func BenchmarkReplicaPreflightVerification(b *testing.B) {
	primary, directory, source := followFixture(b, false)
	sizes := []int{64 << 10, 256 << 10, 1 << 20, 4 << 20}
	payload := make([]byte, sizes[len(sizes)-1])
	for i := range 32 {
		body := payload[:sizes[i%len(sizes)]]
		body[0] = byte(i)
		if _, err := primary.Put(b.Context(), "test-bucket", fmt.Sprintf("object-%02d", i), bytes.NewReader(body), int64(len(body)), objectnode.PutOptions{}); err != nil {
			b.Fatal(err)
		}
	}
	caughtUp, err := objectnode.CatchUpReplica(b.Context(), directory, source, objectnode.CatchUpOptions{
		MaxEntries: api.ObjectNodeReplicationBatch, MaxBytes: api.ObjectNodeReplicationStepBytes,
	})
	if err != nil || !caughtUp.CaughtUp {
		b.Fatal(caughtUp, err)
	}
	for _, workers := range []int{1, 2, 4, 8} {
		b.Run(fmt.Sprintf("workers=%d", workers), func(b *testing.B) {
			options := objectnode.ReplicaPreflightOptions{VerifyData: true, VerifyWorkers: workers}
			var bytesVerified int64
			for b.Loop() {
				report, err := objectnode.ReplicaPreflightWithOptions(b.Context(), directory, source, options)
				if err != nil || report.Verification == nil || report.Verification.State != "verified" {
					b.Fatal(report.Reason, report.Verification, err)
				}
				bytesVerified = report.Verification.BytesVerified
			}
			b.SetBytes(bytesVerified)
		})
	}
}
