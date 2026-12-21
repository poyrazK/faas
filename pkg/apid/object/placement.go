package object

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/prometheus/client_golang/prometheus"
)

// reservePlacedBucket reserves b on one of its region's pool backends
// (ADR-20261029174627). The store picks the backend under its region lock,
// so concurrent creations never pass a backend's ceiling.
func (s *Service) reservePlacedBucket(ctx context.Context, st state.ObjectBucketStore, b state.ObjectBucket) (state.ObjectBucket, error) {
	placer, ok := st.(state.ObjectBucketPlacementStore)
	if !ok {
		return state.ObjectBucket{}, objectstorage.ErrUnavailable
	}
	backends, err := s.Host.ObjectStorage().Placements(b.Region)
	if err != nil {
		return state.ObjectBucket{}, err
	}
	reserved, _, err := placer.ReserveObjectBucketPlaced(ctx, b, s.Host.ObjectStorage().MaxBucketsPerApp, placementCandidates(backends))
	if errors.Is(err, state.ErrObjectStorageRegionFull) {
		s.Host.Logger().Warn("object storage region has no backend with room for a new bucket", "region", b.Region)
	}
	return reserved, err
}

// versionedPlacement returns the always-versioned backends a new bucket is
// placed on (ADR-20261220081023): a bucket created with versioning, or with
// Object Lock when the region's versioned backends offer it. It returns none
// for every other bucket, and refuses versioning in a region without them.
//
// Object Lock counts only when the versioned backends can create a locked
// bucket. A request for both versioning and Object Lock that they cannot
// create is refused as unsupported rather than placed without the lock.
func (s *Service) versionedPlacement(req CreateBucketRequest) ([]objectstorage.Backend, error) {
	if !req.Versioning && !req.ObjectLock {
		return nil, nil
	}
	region := req.Region
	if region == "" {
		region = s.Host.ObjectStorage().DefaultRegion
	}
	backends := s.Host.ObjectStorage().VersionedPlacements(region)
	if len(backends) == 0 {
		if req.Versioning {
			return nil, objectstorage.ErrVersioningUnavailable
		}
		return nil, nil
	}
	if req.ObjectLock && !backends[0].ObjectLock.CreationCapable(backends[0].Provider) {
		if req.Versioning {
			return nil, objectstorage.ErrUnsupported
		}
		return nil, nil
	}
	return backends, nil
}

// reserveVersionedBucket reserves want on one of its region's
// always-versioned backends, under the same per-backend ceilings as any
// placement.
func (s *Service) reserveVersionedBucket(ctx context.Context, st state.ObjectBucketStore, want state.ObjectBucket, backends []objectstorage.Backend) (state.ObjectBucket, error) {
	if !s.Host.ObjectStorage().CanProvisionAllRegions() || !s.Host.ObjectStorage().CanProvisionVersioned(want.Region) {
		return state.ObjectBucket{}, state.ErrObjectUsageStale
	}
	ids := make([]string, len(backends))
	for i, b := range backends {
		ids[i] = b.ID
	}
	// The create path checked only the ordinary pool's credentials.
	if s.health.anyFailing(ids, time.Now()) {
		return state.ObjectBucket{}, ErrObjectStorageProviderRefused
	}
	placer, ok := st.(state.ObjectBucketPlacementStore)
	if !ok {
		return state.ObjectBucket{}, objectstorage.ErrUnavailable
	}
	b, _, err := placer.ReserveObjectBucketPlaced(ctx, want, s.Host.ObjectStorage().MaxBucketsPerApp, placementCandidates(backends))
	if errors.Is(err, state.ErrObjectStorageRegionFull) {
		s.Host.Logger().Warn("object storage region has no versioned backend with room for a new bucket", "region", want.Region)
	}
	if err == nil && b.Region != want.Region {
		return b, state.ErrConflict
	}
	return b, err
}

// alwaysVersioned reports a bucket placed on an always-versioned backend.
func (s *Service) alwaysVersioned(b state.ObjectBucket) bool {
	backend, err := s.Host.ObjectStorage().Resolve(b.BackendID, b.BackendFingerprint)
	return err == nil && backend.AlwaysVersioned()
}

func placementCandidates(backends []objectstorage.Backend) []state.ObjectBucketPlacement {
	out := make([]state.ObjectBucketPlacement, len(backends))
	for i, b := range backends {
		out[i] = state.ObjectBucketPlacement{BackendID: b.ID, BackendFingerprint: b.Fingerprint, MaxBuckets: b.MaxBuckets}
	}
	return out
}

// placementMetrics show how full each region's placement pool is
// (ADR-20261029174627).
type placementMetrics struct {
	buckets *prometheus.GaugeVec
	limits  *prometheus.GaugeVec
	full    *prometheus.GaugeVec
	// The versioned pool's gauges are separate, so the ordinary pool's
	// capacity alerts keep summing only the backends plain buckets use
	// (ADR-20261220081023).
	versionedLimits *prometheus.GaugeVec
	versionedFull   *prometheus.GaugeVec
}

func newPlacementMetrics() placementMetrics {
	return placementMetrics{
		buckets:         prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "faas_object_storage_backend_buckets", Help: "Live buckets on each configured object storage backend."}, []string{"region", "backend"}),
		limits:          prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "faas_object_storage_backend_bucket_limit", Help: "max_buckets of each backend that receives new buckets, when it has one."}, []string{"region", "backend"}),
		full:            prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "faas_object_storage_region_full", Help: "1 while no backend in the region's pool has room for a new bucket, so bucket creation is refused."}, []string{"region"}),
		versionedLimits: prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "faas_object_storage_versioned_backend_bucket_limit", Help: "max_buckets of each always-versioned backend that receives new versioned buckets, when it has one."}, []string{"region", "backend"}),
		versionedFull:   prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "faas_object_storage_versioned_pool_full", Help: "1 while no backend in the region's versioned pool has room for a new bucket, so versioned bucket creation is refused."}, []string{"region"}),
	}
}

func (m placementMetrics) collectors() []prometheus.Collector {
	return []prometheus.Collector{m.buckets, m.limits, m.full, m.versionedLimits, m.versionedFull}
}

// observePlacement refreshes the placement gauges from the bucket catalog.
func (s *Service) observePlacement(parent context.Context, m placementMetrics) error {
	registry := s.Host.ObjectStorage()
	placer, ok := s.Host.Store().(state.ObjectBucketPlacementStore)
	if registry == nil || !ok {
		return nil
	}
	backends := registry.Backends()
	ids := make([]string, len(backends))
	for i, b := range backends {
		ids[i] = b.ID
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	counts, err := placer.ObjectBucketPlacementCounts(ctx, "", ids)
	if err != nil {
		return err
	}
	for _, b := range backends {
		m.buckets.WithLabelValues(b.Region, b.ID).Set(float64(counts[b.ID].Buckets))
	}
	for _, region := range registry.Regions() {
		placements, err := registry.Placements(region)
		if err != nil {
			return err
		}
		for _, b := range placements {
			if b.MaxBuckets > 0 {
				m.limits.WithLabelValues(region, b.ID).Set(float64(b.MaxBuckets))
			}
		}
		full := 0.0
		if _, room := state.ChooseObjectBucketPlacement(placementCandidates(placements), counts); !room {
			full = 1
		}
		m.full.WithLabelValues(region).Set(full)
		if versioned := registry.VersionedPlacements(region); len(versioned) > 0 {
			for _, b := range versioned {
				if b.MaxBuckets > 0 {
					m.versionedLimits.WithLabelValues(region, b.ID).Set(float64(b.MaxBuckets))
				}
			}
			full = 0
			if _, room := state.ChooseObjectBucketPlacement(placementCandidates(versioned), counts); !room {
				full = 1
			}
			m.versionedFull.WithLabelValues(region).Set(full)
		}
	}
	return nil
}
