package polar

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/state"
)

// GPU endpoint billing modes (ADR-20261224103256).
const (
	GPUEndpointBillingOff  = "off"
	GPUEndpointBillingLive = "live"

	DefaultGPUEndpointUsageEventName = "faas_gpu_endpoint_usage"
)

var _ billing.GPUEndpointChargeSink = (*Provider)(nil)

func validateGPUEndpointConfig(cfg Config) error {
	switch cfg.GPUEndpointBillingMode {
	case GPUEndpointBillingOff:
		return nil
	case GPUEndpointBillingLive:
	default:
		return fmt.Errorf("polar: invalid GPU endpoint billing mode %q (want off or live)", cfg.GPUEndpointBillingMode)
	}
	from, err := time.Parse(time.RFC3339, cfg.GPUEndpointBillingFrom)
	if err != nil {
		return errors.New("polar: GPU endpoint billing from must be an RFC3339 UTC-month boundary")
	}
	if _, offset := from.Zone(); offset != 0 || !from.Equal(state.ObjectStoragePeriod(from)) {
		return errors.New("polar: GPU endpoint billing from must be an RFC3339 UTC-month boundary")
	}
	if strings.TrimSpace(cfg.GPUEndpointMeterID) == "" {
		return errors.New("polar: GPU endpoint meter id missing")
	}
	if slices.Contains([]string{cfg.MeterID, cfg.EgressMeterID, cfg.ObjectStorageMeterID, cfg.ManagedPostgresMeterID, cfg.SandboxStorageMeterID}, cfg.GPUEndpointMeterID) {
		return errors.New("polar: GPU endpoint meter must be separate from the other meters")
	}
	if slices.Contains([]string{cfg.UsageEventName, cfg.EgressUsageEventName, cfg.ObjectStorageUsageEventName, cfg.ManagedPostgresUsageEventName, cfg.SandboxStorageUsageEventName}, cfg.GPUEndpointUsageEventName) {
		return errors.New("polar: GPU endpoint usage event must be separate from the other usage events")
	}
	return nil
}

// GPUEndpointBillingFrom reports the first month charged; false means off.
func (p *Provider) GPUEndpointBillingFrom() (time.Time, bool) {
	if p == nil || !p.gpuLive {
		return time.Time{}, false
	}
	return p.gpuFrom, true
}

// PublishGPUEndpointCharge sends one charge. Polar keeps the first event with
// an ID, so a retry never charges twice.
func (p *Provider) PublishGPUEndpointCharge(ctx context.Context, charge billing.GPUEndpointCharge) error {
	if p == nil || !p.gpuLive {
		return errors.New("polar: GPU endpoint billing is not live")
	}
	if charge.ID == "" || charge.AccountID == "" || charge.Month.Before(p.gpuFrom) || charge.At.IsZero() ||
		charge.DeliveredMillicents < 0 || charge.TargetMillicents <= charge.DeliveredMillicents {
		return errors.New("polar: invalid GPU endpoint charge")
	}
	month := charge.Month.UTC()
	body := ingestRequest{Events: []usageEvent{{
		ExternalID: charge.ID, Name: p.gpuEvent, ExternalCustomerID: charge.AccountID, Timestamp: charge.At.UTC().Format(time.RFC3339),
		Metadata: map[string]any{
			"faas_account_id":       charge.AccountID,
			"period_start":          month.Format(time.RFC3339),
			"period_end":            month.AddDate(0, 1, 0).Format(time.RFC3339),
			"previous_millicents":   charge.DeliveredMillicents,
			"cumulative_millicents": charge.TargetMillicents,
			"charge_millicents":     charge.TargetMillicents - charge.DeliveredMillicents,
		},
	}}}
	var result ingestResponse
	if err := p.doJSON(ctx, http.MethodPost, "/v1/events/ingest", body, &result, charge.ID); err != nil {
		return fmt.Errorf("polar: ingest GPU endpoint charge %s: %w", charge.ID, err)
	}
	if result.Inserted == 0 && result.Duplicates == 0 {
		return fmt.Errorf("polar: ingest GPU endpoint charge %s returned no inserted or duplicate events", charge.ID)
	}
	return nil
}
