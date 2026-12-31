package fcvm

// adr: 20261231182920 — a session's buckets are folders in its guest, and
// their reads go to gatewayd-internal with the identity vmmd attests.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxprivate"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// sandboxBucketsMountTimeout bounds buckets_mount: a process and a mount for
// each folder, and no request to the bucket.
const sandboxBucketsMountTimeout = 40 * time.Second

// sandboxBucketsBootPath is sandbox-buckets.json in the optimized layout.
const sandboxBucketsBootPath = "upper/etc/faas/sandbox-buckets.json"

// SandboxBucketError is a session whose bucket folders were not mounted.
type SandboxBucketError struct {
	Instance string
	Detail   string
}

func (e *SandboxBucketError) Error() string {
	return fmt.Sprintf("fcvm: sandbox %s bucket folders: %s", e.Instance, e.Detail)
}

// sandboxBucketsBoot encodes sandbox-buckets.json for a session that boots
// with template commands; "" when buckets_mount comes soon enough.
func sandboxBucketsBoot(mounts []sandboxproto.BucketMount, commands bool) (string, error) {
	if len(mounts) == 0 || !commands {
		return "", nil
	}
	b, err := json.Marshal(mounts)
	return string(b), err
}

func (v *JailerVMM) stageSandboxBucketsBootForOwner(ctx context.Context, owner nativeLaunchRecord, instance string, body []byte) error {
	if v.chrootBase == "" {
		return errors.New("vmm: stageSandboxBucketsBoot: chrootBase not configured")
	}
	drive1Img := filepath.Join(v.chrootRoot(instance), layerImageName)
	return v.stageDriveFile(ctx, owner, instance, drive1Img, driveFile{what: "vmm: stageSandboxBucketsBoot", path: sandboxBucketsBootPath,
		want: body, mode: 0o644})
}

// mountSandboxBuckets has the guest show the session's buckets.
func mountSandboxBuckets(ctx context.Context, dialer SandboxDialer, instance string, mounts []sandboxproto.BucketMount) error {
	ctx, cancel := context.WithTimeout(ctx, sandboxBucketsMountTimeout)
	defer cancel()
	conn, err := dialer.DialSandbox(ctx, instance)
	if err != nil {
		return fmt.Errorf("fcvm: sandbox %s bucket folders: %w", instance, err)
	}
	defer func() { _ = conn.Close() }()
	err = sandboxproto.Do(ctx, conn, sandboxproto.Request{Op: sandboxproto.OpBucketsMount, BucketMounts: mounts},
		func(uint32, []byte) error { return nil }, &struct{}{})
	var guest *sandboxproto.GuestError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &guest) && guest.Code == sandboxproto.CodeInvalidRequest:
		// A guest-init from before buckets_mount refuses the op as unknown.
		return &SandboxBucketError{Instance: instance, Detail: "this node's sandbox guest cannot show buckets yet"}
	case errors.As(err, &guest):
		return &SandboxBucketError{Instance: instance, Detail: guest.Message}
	}
	return fmt.Errorf("fcvm: sandbox %s bucket folders: %w", instance, err)
}

// RegisterSandboxBucketRelay sends each stream of a guest's bucket mounts to
// the gateway. NOT safe to call concurrently with Wake; production wires it
// before serving traffic.
func (m *Manager) RegisterSandboxBucketRelay(ctx context.Context, v *JailerVMM, nodeID string, dial SandboxPrivateDialer) error {
	perSession := api.SandboxBucketMountsPerSession * api.SandboxBucketReadsInFlight
	budget := newMirrorBudget(perSession, api.SandboxBucketConnsPerAccount)
	return v.registerGuestVsockLeaseHandler(sandboxproto.BucketHostPort, api.SandboxBucketConnsPerNode, func(lease Lease, conn net.Conn) (string, error) {
		return m.relaySandboxBucket(ctx, nodeID, dial, budget, lease, conn)
	})
}

// relaySandboxBucket relays one guest stream. A refusal closes it; the guest
// tries again.
func (m *Manager) relaySandboxBucket(ctx context.Context, nodeID string, dial SandboxPrivateDialer, budget *mirrorBudget, lease Lease, conn net.Conn) (string, error) {
	if lease.AccountID == "" || !m.ownsSandboxCLILease(lease) || !lease.sandboxCLI.bucketDials.Allow() || !budget.take(lease.Instance, lease.AccountID) {
		return "", nil
	}
	defer budget.give(lease.Instance, lease.AccountID)
	dialCtx, cancel := context.WithTimeout(ctx, api.SandboxPrivateConnectTimeoutSec*time.Second)
	defer cancel()
	up, err := dial(dialCtx)
	if err != nil {
		return "connect", fmt.Errorf("fcvm: sandbox bucket relay: %w", err)
	}
	defer func() { _ = up.Close() }()
	if err := sandboxprivate.WriteHeader(up, sandboxprivate.Header{SandboxID: lease.sandboxCLI.sessionID, AccountID: lease.AccountID,
		NodeID: nodeID, Instance: lease.Instance, Bucket: true}); err != nil {
		return "write", err
	}
	sandboxprivate.Splice(conn, up)
	return "", nil
}
