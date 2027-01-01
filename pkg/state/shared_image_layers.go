package state

// adr: 20261225133000

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// SharedImageIdentity says which image a shared copy holds and how it was
// prepared. Repository is part of it, so a copy is only ever reused for the
// repository its bytes came from.
type SharedImageIdentity struct {
	Repository string
	Digest     string
	// Plan sets the copy's filesystem size and size limit.
	Plan   api.Plan
	Format int
	// GuestInitDigest is the guest-init inside the copy. A lookup prefers its
	// own and otherwise takes the newest copy.
	GuestInitDigest string
}

// SharedImageLayer is one prepared public image several accounts' runner
// jobs may point at.
type SharedImageLayer struct {
	SharedImageIdentity
	ID         string
	StorageKey string
	Entrypoint []string
	Cmd        []string
}

// SharedImageLayerStore keeps the shared copies (ADR-20261225133000). imaged
// is its only caller.
type SharedImageLayerStore interface {
	// SharedImageLayerFind returns a published copy, or ErrNotFound.
	SharedImageLayerFind(ctx context.Context, id SharedImageIdentity) (SharedImageLayer, error)
	// SharedImageLayerReserve allocates the key a copy is built under, before
	// anything is stored there, so an abandoned build is always collectible.
	SharedImageLayerReserve(ctx context.Context, id SharedImageIdentity, builderNode string) (SharedImageLayer, error)
	// SharedImageLayerPublish makes a reserved copy available. ErrConflict
	// means another worker published the same identity first.
	SharedImageLayerPublish(ctx context.Context, layer SharedImageLayer) error
	// SharedImageLayerDiscard gives up a reservation that will not be
	// published: its artifact is collectible at once.
	SharedImageLayerDiscard(ctx context.Context, storageKey string) error
	// SharedImageLayerForget drops a published copy whose artifact is gone
	// from storage, so the next lookup prepares a new one.
	SharedImageLayerForget(ctx context.Context, storageKey string) error
	// SharedImageLayerTouch marks a published copy used, or returns
	// ErrNotFound when it was collected.
	SharedImageLayerTouch(ctx context.Context, storageKey string) error
	// JobPublishSharedImage points a claimed runner job at a shared copy and
	// records the image's ENTRYPOINT and CMD, under the fence
	// JobPublishImageMaterialization uses. ErrLayerArtifactRetired means the
	// copy was collected since it was found.
	JobPublishSharedImage(ctx context.Context, jobID, sourceRef, owner string, attempt int, layer SharedImageLayer) (Job, error)
	// UnusedSharedImageLayers lists copies the collector may delete.
	// ClaimLayerArtifactDeletion re-checks each one.
	UnusedSharedImageLayers(ctx context.Context, limit int) ([]string, error)
	// TryAcquirePopularImageLock lets one imaged at a time prepare popular
	// images.
	TryAcquirePopularImageLock(ctx context.Context) (func(context.Context), bool, error)
}

var (
	_ SharedImageLayerStore = (*PgStore)(nil)
	_ SharedImageLayerStore = (*MemStore)(nil)
)

func newSharedImageLayer(id SharedImageIdentity) SharedImageLayer {
	layerID := uuid.NewString()
	return SharedImageLayer{SharedImageIdentity: id, ID: layerID, StorageKey: storagekey.SharedImageLayer(layerID)}
}

func (s *PgStore) SharedImageLayerFind(ctx context.Context, id SharedImageIdentity) (SharedImageLayer, error) {
	row, err := sqlc.New().FindSharedImageLayer(ctx, s.pool, sqlc.FindSharedImageLayerParams{
		Repository: id.Repository, ImageDigest: id.Digest, Plan: string(id.Plan), Format: int32(id.Format), GuestInitDigest: id.GuestInitDigest,
	})
	if err != nil {
		return SharedImageLayer{}, mapErr(err)
	}
	return SharedImageLayer{ID: row.ID, StorageKey: row.StorageKey, Entrypoint: row.ImageEntrypoint, Cmd: row.ImageCmd,
		SharedImageIdentity: SharedImageIdentity{Repository: row.Repository, Digest: row.ImageDigest, Plan: api.Plan(row.Plan),
			Format: int(row.Format), GuestInitDigest: row.GuestInitDigest}}, nil
}

func (s *PgStore) SharedImageLayerReserve(ctx context.Context, id SharedImageIdentity, builderNode string) (SharedImageLayer, error) {
	layer := newSharedImageLayer(id)
	err := sqlc.New().ReserveSharedImageLayer(ctx, s.pool, sqlc.ReserveSharedImageLayerParams{
		ID: layer.ID, StorageKey: layer.StorageKey, Repository: id.Repository, ImageDigest: id.Digest, Plan: string(id.Plan),
		Format: int32(id.Format), GuestInitDigest: id.GuestInitDigest, BuilderNode: builderNode,
	})
	if err != nil {
		return SharedImageLayer{}, fmt.Errorf("state: reserve shared image: %w", mapErr(err))
	}
	return layer, nil
}

func (s *PgStore) SharedImageLayerPublish(ctx context.Context, layer SharedImageLayer) error {
	n, err := sqlc.New().PublishSharedImageLayer(ctx, s.pool, sqlc.PublishSharedImageLayerParams{
		StorageKey: layer.StorageKey, ImageEntrypoint: nonNilArgs(layer.Entrypoint), ImageCmd: nonNilArgs(layer.Cmd),
	})
	if err != nil {
		return fmt.Errorf("state: publish shared image %s: %w", layer.ID, mapErr(err))
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) SharedImageLayerDiscard(ctx context.Context, storageKey string) error {
	return mapErr(sqlc.New().DiscardSharedImageReservation(ctx, s.pool, storageKey))
}

func (s *PgStore) SharedImageLayerForget(ctx context.Context, storageKey string) error {
	return mapErr(sqlc.New().DeleteSharedImageLayer(ctx, s.pool, storageKey))
}

func (s *PgStore) SharedImageLayerTouch(ctx context.Context, storageKey string) error {
	n, err := sqlc.New().TouchSharedImageLayer(ctx, s.pool, storageKey)
	if err != nil {
		return mapErr(err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) JobPublishSharedImage(ctx context.Context, jobID, sourceRef, owner string, attempt int, layer SharedImageLayer) (Job, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Job{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// ClaimLayerArtifactDeletion takes the same lock before it looks for
	// references, so the copy is either kept for this job or already gone.
	if err := requireLayerArtifactsRetainedTx(ctx, tx, []string{layer.StorageKey}); err != nil {
		return Job{}, err
	}
	n, err := sqlc.New().TouchSharedImageLayer(ctx, tx, layer.StorageKey)
	if err != nil {
		return Job{}, mapErr(err)
	}
	if n == 0 {
		return Job{}, ErrLayerArtifactRetired
	}
	if err := recordJobImageConfig(ctx, tx, jobID, sourceRef, owner, attempt, layer.Entrypoint, layer.Cmd); err != nil {
		return Job{}, err
	}
	job, err := publishJobImageTx(ctx, tx, jobID, sourceRef, owner, attempt, layer.Digest, layer.StorageKey)
	if err != nil {
		return Job{}, err
	}
	return job, tx.Commit(ctx)
}

func (s *PgStore) UnusedSharedImageLayers(ctx context.Context, limit int) ([]string, error) {
	keys, err := sqlc.New().UnusedSharedImageLayers(ctx, s.pool, sqlc.UnusedSharedImageLayersParams{
		IdleSeconds: api.SharedImageIdleRetention.Seconds(), BuildSeconds: api.SharedImageBuildTTL.Seconds(), MaxRows: int32(limit),
	})
	return keys, mapErr(err)
}

func (s *PgStore) TryAcquirePopularImageLock(ctx context.Context) (func(context.Context), bool, error) {
	return s.tryAcquireSessionAdvisoryLock(ctx, sessionAdvisoryLock{
		what:    "popular sandbox images",
		tryLock: `select pg_try_advisory_lock(hashtextextended($1, 0))`,
		unlock:  `select pg_advisory_unlock(hashtextextended($1, 0))`,
		keyArg:  "popular-sandbox-images",
	})
}

func sharedImageLayerInUse(ctx context.Context, db sqlc.DBTX, key string) (bool, error) {
	inUse, err := sqlc.New().SharedImageLayerInUse(ctx, db, sqlc.SharedImageLayerInUseParams{
		StorageKey: key, IdleSeconds: api.SharedImageIdleRetention.Seconds(), BuildSeconds: api.SharedImageBuildTTL.Seconds(),
	})
	if err != nil {
		return true, fmt.Errorf("state: shared image references: %w", mapErr(err))
	}
	return inUse, nil
}

type memSharedImageLayer struct {
	SharedImageLayer
	ready     bool
	createdAt time.Time
	readyAt   time.Time
	lastUsed  time.Time
}

func (m *MemStore) SharedImageLayerFind(_ context.Context, id SharedImageIdentity) (SharedImageLayer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best memSharedImageLayer
	for _, l := range m.sharedImageLayers {
		want := id
		want.GuestInitDigest = l.GuestInitDigest
		if !l.ready || l.SharedImageIdentity != want {
			continue
		}
		own, bestOwn := l.GuestInitDigest == id.GuestInitDigest, best.GuestInitDigest == id.GuestInitDigest
		if !best.ready || own && !bestOwn || own == bestOwn && l.readyAt.After(best.readyAt) {
			best = l
		}
	}
	if !best.ready {
		return SharedImageLayer{}, ErrNotFound
	}
	return best.SharedImageLayer, nil
}

func (m *MemStore) SharedImageLayerReserve(_ context.Context, id SharedImageIdentity, _ string) (SharedImageLayer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sharedImageLayers == nil {
		m.sharedImageLayers = make(map[string]memSharedImageLayer)
	}
	layer := newSharedImageLayer(id)
	m.sharedImageLayers[layer.StorageKey] = memSharedImageLayer{SharedImageLayer: layer, createdAt: time.Now()}
	return layer, nil
}

func (m *MemStore) SharedImageLayerPublish(_ context.Context, layer SharedImageLayer) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	row, ok := m.sharedImageLayers[layer.StorageKey]
	if !ok || row.ready {
		return ErrNotFound
	}
	for _, other := range m.sharedImageLayers {
		if other.ready && other.SharedImageIdentity == row.SharedImageIdentity {
			return ErrConflict
		}
	}
	now := time.Now()
	row.Entrypoint, row.Cmd = nonNilArgs(layer.Entrypoint), nonNilArgs(layer.Cmd)
	row.ready, row.readyAt, row.lastUsed = true, now, now
	m.sharedImageLayers[layer.StorageKey] = row
	return nil
}

func (m *MemStore) SharedImageLayerDiscard(_ context.Context, storageKey string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if row, ok := m.sharedImageLayers[storageKey]; ok && !row.ready {
		row.createdAt = time.Time{}
		m.sharedImageLayers[storageKey] = row
	}
	return nil
}

func (m *MemStore) SharedImageLayerForget(_ context.Context, storageKey string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sharedImageLayers, storageKey)
	return nil
}

func (m *MemStore) SharedImageLayerTouch(_ context.Context, storageKey string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.touchSharedImageLayerLocked(storageKey) {
		return ErrNotFound
	}
	return nil
}

func (m *MemStore) touchSharedImageLayerLocked(storageKey string) bool {
	row, ok := m.sharedImageLayers[storageKey]
	if !ok || !row.ready {
		return false
	}
	row.lastUsed = time.Now()
	m.sharedImageLayers[storageKey] = row
	return true
}

func (m *MemStore) JobPublishSharedImage(ctx context.Context, jobID, sourceRef, owner string, attempt int, layer SharedImageLayer) (Job, error) {
	m.mu.Lock()
	kept := m.touchSharedImageLayerLocked(layer.StorageKey)
	m.mu.Unlock()
	if !kept {
		return Job{}, ErrLayerArtifactRetired
	}
	if err := m.JobRecordImageConfig(ctx, jobID, sourceRef, owner, attempt, layer.Entrypoint, layer.Cmd); err != nil {
		return Job{}, err
	}
	return m.JobPublishImageMaterialization(ctx, jobID, sourceRef, owner, attempt, layer.Digest, layer.StorageKey)
}

func (m *MemStore) UnusedSharedImageLayers(_ context.Context, limit int) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var keys []string
	for key := range m.sharedImageLayers {
		if !m.sharedImageLayerInUseLocked(key) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys[:min(len(keys), limit)], nil
}

// sharedImageLayerInUseLocked mirrors shared_image_layer_in_use. MemStore
// keeps no sandbox sessions, so it has no session rule.
func (m *MemStore) sharedImageLayerInUseLocked(key string) bool {
	if !storagekey.IsSharedImageLayer(key) {
		return false
	}
	if row, ok := m.sharedImageLayers[key]; ok {
		if row.ready && time.Since(row.lastUsed) < api.SharedImageIdleRetention || !row.ready && time.Since(row.createdAt) < api.SharedImageBuildTTL {
			return true
		}
	}
	for _, job := range m.jobs {
		if job.ImageStorageKey == key && job.Status != "deleted" {
			return true
		}
	}
	for _, run := range m.jobRuns {
		if run.ImageStorageKeySnapshot == key && (run.AggregateStatus == "queued" || run.AggregateStatus == "running") {
			return true
		}
	}
	return false
}

func (m *MemStore) TryAcquirePopularImageLock(context.Context) (func(context.Context), bool, error) {
	return func(context.Context) {}, true, nil
}
