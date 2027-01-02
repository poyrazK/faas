package sandboxproto

import (
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

// BucketHostPort is the guest-initiated port the bucket mounts read through
// (ADR-20261231182920 §3). Each stream carries plain HTTP/1.1 from its first
// byte; the host adds who is asking.
const BucketHostPort uint32 = 1046

// BucketMount is one bucket folder of a session. The guest learns its number
// and its path, never the bucket.
type BucketMount struct {
	Position  int    `json:"position"`
	MountPath string `json:"mount_path"`
}

// ValidBucketMounts checks buckets_mount's list.
func ValidBucketMounts(mounts []BucketMount) error {
	if len(mounts) == 0 || len(mounts) > api.SandboxBucketMountsPerSession {
		return fmt.Errorf("bucket_mounts must hold 1 to %d mounts", api.SandboxBucketMountsPerSession)
	}
	for i, m := range mounts {
		if m.Position < 0 || m.Position >= api.SandboxBucketMountsPerSession {
			return errors.New("a bucket mount's position is out of range")
		}
		if detail := api.SandboxVolumeMountPathProblem(m.MountPath); detail != "" {
			return errors.New(detail)
		}
		for _, other := range mounts[:i] {
			if other.Position == m.Position || api.SandboxVolumeMountsNest(other.MountPath, m.MountPath) {
				return errors.New("bucket mounts must not share a position or nest")
			}
		}
	}
	return nil
}
