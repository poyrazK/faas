package receivers

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ratelimit/peraccount"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

// customerStages decides which apps on a plan without request telemetry have
// a canary in its customer stage, whose rows apid keeps to judge it
// (ADR-20261224150000). Answers are cached, so an app's steady traffic costs
// one small read per api.CanaryAudienceStageCacheTTL.
type customerStages struct {
	// limiter bounds the kept rows per app, apart from the plans' buckets.
	limiter *peraccount.Limiter
	now     func() time.Time

	mu      sync.Mutex
	entries map[uuid.UUID]customerStageEntry
}

type customerStageEntry struct {
	active bool
	at     time.Time
}

func newCustomerStages() *customerStages {
	return &customerStages{limiter: peraccount.NewLimiter(), now: time.Now, entries: map[uuid.UUID]customerStageEntry{}}
}

func (c *customerStages) active(ctx context.Context, store any, appID uuid.UUID) (bool, error) {
	if c == nil {
		return false, nil
	}
	reader, ok := optional.As[state.CanaryAudienceStageReader](store)
	if !ok {
		return false, nil
	}
	now := c.now()
	c.mu.Lock()
	entry, hit := c.entries[appID]
	c.mu.Unlock()
	if hit && now.Sub(entry.at) < api.CanaryAudienceStageCacheTTL {
		return entry.active, nil
	}
	active, err := reader.AppInCanaryAudienceStage(ctx, appID.String())
	if err != nil {
		return false, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= telemetryPlanMaxEntries {
		c.entries = map[uuid.UUID]customerStageEntry{}
	}
	c.entries[appID] = customerStageEntry{active: active, at: now}
	return active, nil
}
