package agentd

// adr: 20261117190000

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/storage"
)

// contextImageSweepEvery and contextImageSweepBatch pace the retention sweep
// as builderd's own is paced.
const (
	contextImageSweepEvery = 10 * time.Minute
	contextImageSweepBatch = 200
)

// ContextImageSweeper is the retention sweep of context versions and images
// (ADR-20261027090019 §5); *agentcontexts.Store implements it. builderd runs
// it too on nodes that delete for themselves; each image is deleted once,
// in a transaction of its own.
type ContextImageSweeper interface {
	RetireVersions(ctx context.Context, limit int) (int64, error)
	SweepImages(ctx context.Context, limit int, deleteObject func(ctx context.Context, storageKey string) error) (int, error)
}

// SweepImages retires versions retention no longer keeps and deletes images
// no ready version uses.
func (b *ContextBuilds) SweepImages(ctx context.Context) error {
	if b.Images == nil || b.Archives == nil {
		return nil
	}
	_, retireErr := b.Images.RetireVersions(ctx, contextImageSweepBatch)
	n, err := b.Images.SweepImages(ctx, contextImageSweepBatch, func(ctx context.Context, key string) error {
		if err := b.Archives.Storage.Delete(ctx, key); err != nil && !errors.Is(err, storage.ErrNotFound) && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	})
	if n > 0 {
		b.Log.Info("agentd: deleted unused agent context images", "count", n)
	}
	return errors.Join(retireErr, err)
}
