package imaged

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/state"
)

// Only direct, unsigned, single-container images have a known independent
// minimal boot drive. Signed conversions bind a specific producer, and
// sidecars may also need that producer during assembly.
func canStageMinimalBase(app state.App, dep state.Deployment) bool {
	if !isDirectOCIImage(app, dep) || app.Runtime != "" || dep.RuntimeBase != "" ||
		app.RequireSigned || app.SecurityPolicy.RequiresSignedImage() {
		return false
	}
	switch string(dep.Sidecars) {
	case "", "null", "[]":
		return true
	}
	return false
}

// One attempt owns this work. Only the staging goroutine writes result,
// err and elapsed, and the caller reads them after done closes.
type minimalBaseStage struct {
	done    chan struct{}
	cancel  context.CancelFunc
	result  BaseStageResult
	err     error
	elapsed time.Duration
	used    bool
}

func (h *Handler) startMinimalBase(ctx context.Context, deploymentID string) {
	claim, _ := ctx.Value(imagePreparationClaimKey{}).(imagePreparationClaim)
	s := claim.base
	// A busy node keeps the ordinary post-layer path. Never queue work on
	// the staging mutex that could outlive a failed or cancelled layer.
	if s == nil || claim.id != deploymentID || s.done != nil || ctx.Err() != nil || !h.runtimeBaseMu.TryLock() {
		return
	}
	stageCtx, cancel := context.WithCancel(ctx)
	s.done, s.cancel = make(chan struct{}), cancel
	started := time.Now()
	go func() {
		defer close(s.done)
		defer h.runtimeBaseMu.Unlock()
		s.result, s.err = h.ensureMinimalBaseLocked(stageCtx, oci.ImageArchitecture, os.Getenv)
		s.elapsed = time.Since(started)
	}()
}

func (s *minimalBaseStage) stop() {
	if s.done != nil {
		s.cancel()
		<-s.done
	}
}

func (s *minimalBaseStage) wait(ctx context.Context, h *Handler) error {
	<-s.done
	s.used = true
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.err != nil {
		return fmt.Errorf("imaged: ensure minimal base: %w", runtimeBaseStagingError(s.err))
	}
	// The layer can outlast the producer or its scan. Check the cached
	// bytes first, then ask the store to check both the current producer
	// and the scan lease using its own clock. A stale result retains the
	// published app layer for a retry. Legacy pullers have no producer.
	if producer := s.result.Producer; producer.ID != "" {
		store, ok := h.store.(state.BaseImageScanStore)
		if !ok {
			return errors.New("imaged: base image scan store unavailable")
		}
		be, err := h.storageFor()
		if err != nil {
			return err
		}
		if err := h.checkCachedBaseArtifact(ctx, be, producer.Input.Artifact); err != nil {
			return fmt.Errorf("%w: recheck minimal base bytes: %w", errRuntimeBaseStale, err)
		}
		if _, err := store.GetFreshBaseImageScan(ctx, producer.ID, producer.InputHash); err != nil {
			if errors.Is(err, state.ErrApplicationStandardRuntimeStale) {
				return runtimeBaseStagingError(err)
			}
			return imageRecoveryError(err)
		}
	}
	return nil
}
