package main

import (
	"encoding/json"
	"flag"
	"io"

	"github.com/onebox-faas/faas/pkg/objectnode"
)

func bindReplicaVerificationFlags(flags *flag.FlagSet, options *objectnode.ReplicaPreflightOptions, progress *bool) {
	flags.BoolVar(&options.VerifyData, "verify-data", false, "read-only full catalog and payload verification")
	flags.StringVar(&options.VerifyCheckpoint, "verify-checkpoint", "", "resume completed checksums from a file outside the follower directory (requires --verify-data)")
	flags.IntVar(&options.VerifyWorkers, "verify-workers", 0, "concurrent checksum workers (0 uses one; requires --verify-data)")
	flags.IntVar(&options.VerifyMaxIssues, "verify-max-issues", 0, "payload failure limit (0 stops at the first failure; requires --verify-data)")
	flags.BoolVar(progress, "verify-progress", false, "print verification progress as JSON lines on stderr")
	flags.Int64Var(&options.VerifyBytesPerSecond, "verify-bytes-per-second", 0, "checksum read rate in bytes per second (0 is unlimited)")
}

func replicaVerificationProgressWriter(output io.Writer) func(objectnode.ReplicaVerificationProgress) {
	stream := json.NewEncoder(output)
	return func(progress objectnode.ReplicaVerificationProgress) {
		_ = stream.Encode(struct {
			Event string `json:"event"`
			objectnode.ReplicaVerificationProgress
		}{Event: "replica_verification_progress", ReplicaVerificationProgress: progress})
	}
}
