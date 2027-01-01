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
	"slices"
	"sync"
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
	streams := newBucketStreams(perSession, api.SandboxBucketConnsPerAccount)
	return v.registerGuestVsockLeaseHandler(sandboxproto.BucketHostPort, api.SandboxBucketConnsPerNode, func(lease Lease, conn net.Conn) (string, error) {
		return m.relaySandboxBucket(ctx, nodeID, dial, streams, lease, conn)
	})
}

// relaySandboxBucket relays one guest stream. A refusal closes it; the guest
// tries again.
func (m *Manager) relaySandboxBucket(ctx context.Context, nodeID string, dial SandboxPrivateDialer, streams *bucketStreams, lease Lease, conn net.Conn) (string, error) {
	if lease.AccountID == "" || !m.ownsSandboxCLILease(lease) || !lease.sandboxCLI.bucketDials.Allow() {
		return "", nil
	}
	done, ok := streams.add(lease.AccountID, lease.Instance, func() { _ = conn.Close() })
	if !ok {
		return "", nil
	}
	defer done()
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

// bucketStreams shares an account's streams on a node between its sessions.
// Streams are kept-alive connections, so a busy session would never give one
// back: past the account's cap, a session with fewer streams gets one of the
// session that has the most. The guest's helper repeats the read that loses
// its stream from where it was.
type bucketStreams struct {
	perSession, perAccount int

	mu       sync.Mutex
	accounts map[string]map[string][]*bucketStream // account, instance; oldest first
}

type bucketStream struct{ end func() }

func newBucketStreams(perSession, perAccount int) *bucketStreams {
	return &bucketStreams{perSession: perSession, perAccount: perAccount, accounts: map[string]map[string][]*bucketStream{}}
}

// add counts a stream until done is called. end closes it for another session.
func (b *bucketStreams) add(account, instance string, end func()) (done func(), ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	sessions := b.accounts[account]
	total, most := 0, ""
	for id, streams := range sessions {
		total += len(streams)
		if len(streams) > len(sessions[most]) {
			most = id
		}
	}
	held := len(sessions[instance])
	if held >= b.perSession {
		return nil, false
	}
	if total >= b.perAccount {
		// Taking one must leave the other with no fewer than this one gets.
		if len(sessions[most]) < held+2 {
			return nil, false
		}
		oldest := sessions[most][0]
		b.removeLocked(account, most, oldest)
		go oldest.end()
	}
	if b.accounts[account] == nil {
		b.accounts[account] = map[string][]*bucketStream{}
	}
	s := &bucketStream{end: end}
	b.accounts[account][instance] = append(b.accounts[account][instance], s)
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.removeLocked(account, instance, s)
	}, true
}

func (b *bucketStreams) removeLocked(account, instance string, s *bucketStream) {
	sessions := b.accounts[account]
	i := slices.Index(sessions[instance], s)
	if i < 0 {
		return
	}
	sessions[instance] = slices.Delete(sessions[instance], i, i+1)
	if len(sessions[instance]) == 0 {
		delete(sessions, instance)
	}
	if len(sessions) == 0 {
		delete(b.accounts, account)
	}
}
