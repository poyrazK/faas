package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

// Template warmup is an explicit release rollout switch. Cold Run admission
// never waits for it; absence of a ready catalog row remains a cold boot.
func startExecutionTemplates(ctx context.Context, log *slog.Logger, store *state.PgStore, backend storage.StorageBackend, checks *sched.RuntimeSnapshotVerificationCache, router *sched.VMMRouter, nodeID string, artifacts sched.ExecutionRuntimeArtifactsResolver, ops *wire.OpsMetrics) error {
	if os.Getenv("FAAS_EXECUTION_TEMPLATE_CAPTURE") != "1" {
		return nil
	}
	// Templates are node-local on every artifact backend (ADR-171 amendment
	// 2): vmmd publishes them into its private native tree and this node's
	// catalog rows name the node, so a remote shared backend is no obstacle.
	if strings.TrimSpace(nodeID) == "" {
		return errors.New("schedd: execution template capture requires this schedd to own a compute node")
	}
	accountID := strings.TrimSpace(os.Getenv("FAAS_EXECUTION_TEMPLATE_ACCOUNT_ID"))
	if uuid.Validate(accountID) != nil {
		return errors.New("schedd: template capture requires a dedicated platform account UUID")
	}
	shapes, err := executionTemplateShapes(os.Getenv("FAAS_EXECUTION_TEMPLATE_SHAPES"))
	if err != nil {
		return err
	}
	networked, err := networkedExecutionTemplateShapes(os.Getenv("FAAS_EXECUTION_NETWORKED_TEMPLATE_SHAPES"), len(shapes))
	if err != nil {
		return err
	}
	shapes = append(shapes, networked...)
	if account, err := store.AccountByID(ctx, accountID); err != nil || !account.Active() || account.Plan != api.PlanScale {
		return errors.New("schedd: execution template account must be an active platform Scale account")
	}
	// Specs resolve every tick: a release that republishes a runner base or
	// guest-init after schedd started must move templates to the new identity
	// rather than keep capturing the stale one. A runtime whose base is not
	// staged yet waits for a later tick instead of failing startup.
	resolveSpecs := func() []sched.ExecutionTemplateSpec {
		specs := make([]sched.ExecutionTemplateSpec, 0, len(shapes))
		for _, shape := range shapes {
			a, err := artifacts.ResolveExecutionArtifacts(ctx, shape.Runtime, shape)
			if err != nil {
				log.Warn("schedd: execution template release unresolved", "runtime", shape.Runtime, "err", err)
				continue
			}
			identity := sched.RuntimeSnapshotRequest{FCVersion: a.FCVersion, Shape: shape, Architecture: a.Architecture, KernelDigest: a.KernelDigest, GuestExecutorDigest: a.GuestExecutorDigest, BaseImageDigest: a.BaseImageDigest, FormatVersion: sched.RuntimeSnapshotFormat(shape), NodeID: nodeID}.Identity()
			if err := identity.Validate(); err != nil {
				log.Warn("schedd: execution template identity invalid", "runtime", shape.Runtime, "err", err)
				continue
			}
			specs = append(specs, sched.ExecutionTemplateSpec{AccountID: accountID, NodeID: nodeID, Identity: identity, Artifacts: a})
		}
		return specs
	}
	publisher := sched.NewExecutionTemplatePublisher(store, backend, router).WithVerificationCache(checks)
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			current := map[string]bool{}
			// A runtime is ready when one of its shapes holds a ready
			// template after this tick; unresolved or failed shapes and an
			// unavailable account leave it at 0 (FaasExecutionTemplate*).
			// Networked templates have a gauge of their own: plain Runs cannot
			// use them.
			ready := map[bool]map[string]bool{false: unreadyTemplateRuntimes(shapes, false), true: unreadyTemplateRuntimes(shapes, true)}
			for _, spec := range resolveSpecs() {
				if ctx.Err() != nil {
					return
				}
				account, err := store.AccountByID(ctx, accountID)
				if err != nil || !account.Active() || account.Plan != api.PlanScale {
					log.Warn("schedd: template platform account unavailable")
					break
				}
				entry, err := publisher.Ensure(ctx, spec)
				if err != nil {
					log.Warn("schedd: execution template publication failed", "runtime", spec.Identity.Runtime, "networked", spec.Identity.Networked(), "err", err)
					continue
				}
				ready[spec.Identity.Networked()][string(spec.Identity.Runtime)] = true
				log.Debug("schedd: execution template ready", "runtime", entry.Identity.Runtime, "snapshot_digest", entry.SnapshotDigest, "storage_key", entry.StorageKey)
				if key, err := entry.Identity.Key(); err == nil {
					current[key] = true
				}
			}
			for runtime, ok := range ready[false] {
				ops.SetExecutionTemplateReady(runtime, ok)
			}
			for runtime, ok := range ready[true] {
				ops.SetExecutionNetworkedTemplateReady(runtime, ok)
			}
			if retired, err := retireSupersededTemplates(ctx, store, nodeID, shapes, current, time.Now().UTC()); err != nil {
				log.Warn("schedd: retire superseded execution templates", "err", err)
			} else if len(retired) > 0 {
				log.Info("schedd: retired superseded execution templates", "catalog_keys", retired)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return nil
}

// unreadyTemplateRuntimes starts a tick's readiness at false for each runtime
// with a shape of that kind: networked, or plain.
func unreadyTemplateRuntimes(shapes []api.ExecutionSnapshotShape, networked bool) map[string]bool {
	ready := map[string]bool{}
	for _, shape := range shapes {
		if shape.Networked == networked {
			ready[string(shape.Runtime)] = false
		}
	}
	return ready
}

func executionTemplateShapes(raw string) ([]api.ExecutionSnapshotShape, error) {
	if len(raw) > api.ExecutionTemplateShapesMaxBytes {
		return nil, errors.New("schedd: template shape configuration is too large")
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	var shapes []api.ExecutionSnapshotShape
	if err := decoder.Decode(&shapes); err != nil {
		return nil, fmt.Errorf("schedd: decode template shapes: %w", err)
	}
	if len(shapes) == 0 || len(shapes) > api.ExecutionTemplateShapesMax {
		return nil, errors.New("schedd: template shape count is invalid")
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, errors.New("schedd: template shapes contain trailing data")
	}
	seen := map[api.ExecutionSnapshotShape]bool{}
	for _, shape := range shapes {
		shape.Profile = shape.Profile.Normalized()
		if err := shape.Profile.Validate(shape.Runtime); err != nil {
			return nil, err
		}
		if !shape.Runtime.Valid() || !api.ValidExecutionMemoryMB(shape.MemoryMB) || !api.ValidExecutionEphemeralDiskMB(shape.EphemeralDiskMB) || seen[shape] {
			return nil, errors.New("schedd: invalid or repeated template shape")
		}
		seen[shape] = true
	}
	return shapes, nil
}

// networkedExecutionTemplateShapes are the shapes also captured with a network
// device, for Runs that name hosts (ADR-20261224160000 amendment 1); unset is
// none. They have a variable of their own because a schedd from before them
// refuses to start on a shape field it does not know.
func networkedExecutionTemplateShapes(raw string, plain int) ([]api.ExecutionSnapshotShape, error) {
	if raw == "" || raw == "[]" {
		return nil, nil
	}
	shapes, err := executionTemplateShapes(raw)
	if err != nil {
		return nil, fmt.Errorf("schedd: networked templates: %w", err)
	}
	if plain+len(shapes) > api.ExecutionTemplateShapesMax {
		return nil, errors.New("schedd: template shape count is invalid")
	}
	for i := range shapes {
		shapes[i].Networked = true
	}
	return shapes, nil
}

type templateCatalog interface {
	RuntimeSnapshotRecords(context.Context) ([]state.RuntimeSnapshotRecord, error)
	RetireRuntimeSnapshot(context.Context, string, time.Time) error
}

// retireSupersededTemplates retires this node's ready templates that the
// current release no longer selects (ADR-171 amendment 2): a row whose shape
// is no longer configured, or one whose shape now has a different ready
// identity (current). A configured shape without a ready current row keeps its
// old row, which simply never matches a claim. imaged reclaims a retired row's
// objects once api.ExecutionTemplateRetiredGrace has passed.
func retireSupersededTemplates(ctx context.Context, store templateCatalog, nodeID string, shapes []api.ExecutionSnapshotShape, current map[string]bool, now time.Time) ([]string, error) {
	if nodeID == "" {
		return nil, nil
	}
	rows, err := store.RuntimeSnapshotRecords(ctx)
	if err != nil {
		return nil, err
	}
	type shapeKey struct {
		profile      api.ExecutionProfile
		runtime      api.ExecutionRuntime
		memory, disk int
		networked    bool
	}
	key := func(p api.ExecutionProfile, r api.ExecutionRuntime, m, d int, networked bool) shapeKey {
		return shapeKey{p.Normalized(), r, m, d, networked}
	}
	rowKey := func(row state.RuntimeSnapshotRecord) shapeKey {
		return key(row.Profile, row.Runtime, row.MemoryMB, row.EphemeralDiskMB, row.FormatVersion == sched.NetworkedRuntimeSnapshotFormatVersion)
	}
	configured := map[shapeKey]bool{}
	for _, shape := range shapes {
		configured[key(shape.Profile, shape.Runtime, shape.MemoryMB, shape.EphemeralDiskMB, shape.Networked)] = true
	}
	replaced := map[shapeKey]bool{}
	for _, row := range rows {
		if current[row.CatalogKey] && row.NodeID == nodeID && row.State == state.RuntimeSnapshotStateReady {
			replaced[rowKey(row)] = true
		}
	}
	var retired []string
	var errs error
	for _, row := range rows {
		if row.NodeID != nodeID || row.State != state.RuntimeSnapshotStateReady || current[row.CatalogKey] {
			continue
		}
		k := rowKey(row)
		if configured[k] && !replaced[k] {
			continue
		}
		if err := store.RetireRuntimeSnapshot(ctx, row.CatalogKey, now); err != nil {
			errs = errors.Join(errs, err)
			continue
		}
		retired = append(retired, row.CatalogKey)
	}
	return retired, errs
}
