package state

// adr: 435

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/imagechain"
)

func (m *MemStore) PublishBaseImageProducer(ctx context.Context, input BaseImageProducerInput) (BaseImageProducer, error) {
	in, hash, err := prepareBaseImageProducer(input)
	if err != nil {
		return BaseImageProducer{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return BaseImageProducer{}, err
	}
	if old, exists := m.baseImageProducers[in.ID]; exists {
		if old.InputHash != hash || m.baseImageProducerCurrent[in.Artifact.StorageKey] != in.ID {
			return BaseImageProducer{}, ErrConflict
		}
		return cloneBaseImageProducer(old), nil
	}
	if in.ParentProducerID != "" {
		parent, ok := m.baseImageProducers[in.ParentProducerID]
		if !ok {
			return BaseImageProducer{}, ErrNotFound
		}
		if m.baseImageProducerCurrent[parent.Input.Artifact.StorageKey] != parent.ID {
			return BaseImageProducer{}, ErrApplicationStandardRuntimeStale
		}
		if err := checkBaseImageProducerParent(in, parent); err != nil {
			return BaseImageProducer{}, err
		}
	}
	if m.baseImageProducers == nil {
		m.baseImageProducers = map[string]BaseImageProducer{}
	}
	if m.baseImageProducerCurrent == nil {
		m.baseImageProducerCurrent = map[string]string{}
	}
	value := BaseImageProducer{ID: in.ID, InputHash: hash, Input: in, PublishedAt: time.Now().UTC()}
	m.baseImageProducers[value.ID] = value
	m.baseImageProducerCurrent[in.Artifact.StorageKey] = value.ID
	return cloneBaseImageProducer(value), nil
}
func (m *MemStore) GetCurrentBaseImageProducer(ctx context.Context, key string) (BaseImageProducer, error) {
	if !imagechain.ValidBaseKey(key) {
		return BaseImageProducer{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return BaseImageProducer{}, err
	}
	value, ok := m.baseImageProducers[m.baseImageProducerCurrent[key]]
	if !ok {
		return BaseImageProducer{}, ErrNotFound
	}
	if err := validateBaseImageProducer(value); err != nil {
		return BaseImageProducer{}, err
	}
	return cloneBaseImageProducer(value), nil
}

func (m *MemStore) LatestBaseImageProducer(ctx context.Context, key, sourceReference, guestInitDigest string) (BaseImageProducer, error) {
	if !imagechain.ValidBaseKey(key) || sourceReference == "" {
		return BaseImageProducer{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return BaseImageProducer{}, err
	}
	latest := m.latestBaseImageProducerLocked(key, sourceReference, guestInitDigest)
	if latest.ID == "" {
		return BaseImageProducer{}, ErrNotFound
	}
	if err := validateBaseImageProducer(latest); err != nil {
		return BaseImageProducer{}, err
	}
	return cloneBaseImageProducer(latest), nil
}

func (m *MemStore) latestBaseImageProducerLocked(key, sourceReference, guestInitDigest string) BaseImageProducer {
	var latest BaseImageProducer
	for _, p := range m.baseImageProducers {
		if p.Input.Artifact.StorageKey != key || p.Input.SourceReference != sourceReference || p.Input.GuestInitDigest != guestInitDigest {
			continue
		}
		if latest.ID == "" || p.PublishedAt.After(latest.PublishedAt) || p.PublishedAt.Equal(latest.PublishedAt) && p.ID > latest.ID {
			latest = p
		}
	}
	return latest
}

func (m *MemStore) SelectBaseImageProducer(ctx context.Context, id, replacedID string) (BaseImageProducer, error) {
	if !validStandardResourceRead(id, id) || !validStandardResourceRead(replacedID, replacedID) {
		return BaseImageProducer{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return BaseImageProducer{}, err
	}
	value, ok := m.baseImageProducers[canonicalStandardUUID(id)]
	if !ok {
		return BaseImageProducer{}, ErrNotFound
	}
	if err := validateBaseImageProducer(value); err != nil {
		return BaseImageProducer{}, err
	}
	key := value.Input.Artifact.StorageKey
	latestProducer := m.latestBaseImageProducerLocked(key, value.Input.SourceReference, value.Input.GuestInitDigest)
	if !selectsBaseImageProducer(value.ID, replacedID, m.baseImageProducerCurrent[key], latestProducer.ID) {
		return BaseImageProducer{}, ErrApplicationStandardRuntimeStale
	}
	m.baseImageProducerCurrent[key] = value.ID
	var latest BaseImageScan
	for _, scan := range m.baseImageScans {
		if scan.Input.BaseProducerID == value.ID && (latest.ID == "" || scan.ScannedAt.After(latest.ScannedAt)) {
			latest = scan
		}
	}
	if latest.ID != "" {
		m.baseImageScanCurrent[key] = latest.ID
	}
	return cloneBaseImageProducer(value), nil
}

func (m *MemStore) GetBaseImageProducerByID(ctx context.Context, id string) (BaseImageProducer, error) {
	if !validStandardResourceRead(id, id) {
		return BaseImageProducer{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return BaseImageProducer{}, err
	}
	value, ok := m.baseImageProducers[canonicalStandardUUID(id)]
	if !ok {
		return BaseImageProducer{}, ErrNotFound
	}
	if err := validateBaseImageProducer(value); err != nil {
		return BaseImageProducer{}, err
	}
	return cloneBaseImageProducer(value), nil
}
