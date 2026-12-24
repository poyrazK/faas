package billing

import (
	"context"
	"time"
)

// GPUEndpointCharge raises one account's GPU endpoint charge for a UTC month
// from DeliveredMillicents to TargetMillicents (ADR-20261224103256).
type GPUEndpointCharge struct {
	ID                  string // idempotency key
	AccountID           string
	Month               time.Time
	At                  time.Time
	DeliveredMillicents int64
	TargetMillicents    int64
}

// GPUEndpointChargeSink is a billing provider that can charge GPU endpoint
// usage. GPUEndpointBillingFrom answers false while charging is off, otherwise
// the first UTC month to charge.
type GPUEndpointChargeSink interface {
	GPUEndpointBillingFrom() (time.Time, bool)
	PublishGPUEndpointCharge(ctx context.Context, charge GPUEndpointCharge) error
}
