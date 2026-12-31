package fcvm

// adr: 20261218142233 §8 — a new tool version's ready capture is copied to
// the other agent nodes, so the first burst of calls restores from local
// files everywhere. No VM is started and nothing on the node depends on the
// copy: it is an ordinary cache entry that eviction may take.

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"golang.org/x/sync/errgroup"

	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// ErrNotSandboxCapture: the key names no session capture of the account.
var ErrNotSandboxCapture = errors.New("fcvm: not a session capture of the account")

// CopySandboxCapture fetches the capture memKey names into this node's cache
// and returns how many of its objects it had to fetch. The backing identity
// is optional, as it is at the capture.
func (m *Manager) CopySandboxCapture(ctx context.Context, accountID, memKey string) (int, error) {
	if !storagekey.IsSandboxSessionSnapshotKey(memKey, accountID) {
		return 0, ErrNotSandboxCapture
	}
	if m == nil || m.storage == nil {
		return 0, errors.New("fcvm: this node has no artifact store")
	}
	backing := state.SnapshotBackingKey(state.Snapshot{StorageKey: memKey})
	var fetched atomic.Int32
	g, ctx := errgroup.WithContext(ctx)
	for _, key := range sandboxCaptureKeys(memKey) {
		if key == "" {
			continue
		}
		g.Go(func() error {
			did, err := storage.CopyAhead(ctx, m.storage, key)
			if key == backing && storage.IsNotFound(err) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("fcvm: copy capture: %w", err)
			}
			if did {
				fetched.Add(1)
			}
			return nil
		})
	}
	err := g.Wait()
	return int(fetched.Load()), err
}
