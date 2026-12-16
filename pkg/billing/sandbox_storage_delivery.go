package billing

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// SandboxStorageLineItemPolicy is the rollout boundary for paused sandbox
// storage charges (ADR-20261122132055 §8 amendment 2). EffectiveFrom must be
// a UTC month boundary; months before it are never sent. Off is a sink
// returning ok=false.
type SandboxStorageLineItemPolicy struct {
	Provider      string
	Mode          MeterDeliveryMode
	EffectiveFrom time.Time
}

// Valid reports a shadow or live policy with a provider and a UTC-month
// EffectiveFrom.
func (p SandboxStorageLineItemPolicy) Valid() bool {
	_, utcOffset := p.EffectiveFrom.Zone()
	return p.Provider != "" &&
		(p.Mode == MeterDeliveryShadow || p.Mode == MeterDeliveryLive) &&
		!p.EffectiveFrom.IsZero() && utcOffset == 0 &&
		p.EffectiveFrom.Equal(state.ObjectStoragePeriod(p.EffectiveFrom))
}

// SandboxStorageChargeStep raises an account's delivered sandbox storage
// charge for one UTC month from DeliveredMillicents to TargetMillicents, as
// ObjectStorageChargeStep does for object storage. A sink bills
// TargetMillicents − DeliveredMillicents and keys its idempotency on the
// account, the month and TargetMillicents. The month-close step carries the
// closed month's record.
type SandboxStorageChargeStep struct {
	AccountID           string
	PeriodStart         time.Time
	DeliveredMillicents int64
	TargetMillicents    int64
	At                  time.Time
	Record              *SandboxStorageMonthRecord
}

// SandboxStorageMonthRecord is the closed month a final step finishes: the
// stored and included byte-hours, the rate, and the uncapped charge.
type SandboxStorageMonthRecord struct {
	StoredByteHours       int64
	IncludedByteHours     int64
	MillicentsPerGiBMonth int64
	StorageMillicents     int64
}

// SandboxStorageLineItemSink is the provider seam for paused sandbox storage
// charges. Steps are already held under the account's overage cap.
type SandboxStorageLineItemSink interface {
	SandboxStorageLineItemPolicy() (SandboxStorageLineItemPolicy, bool)
	PublishSandboxStorageCharge(ctx context.Context, step SandboxStorageChargeStep) error
}
