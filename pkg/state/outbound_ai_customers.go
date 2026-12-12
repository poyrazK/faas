package state

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// OutboundAICustomerUsageItem is one platform tenant's UTC-day AI usage on
// an integration, written by outboundd (ADR-20261212122309). ExternalRef
// and Name are empty for a tenant deleted since.
type OutboundAICustomerUsageItem struct {
	PlatformTenantID  string
	ExternalRef       string
	Name              string
	Requests          int64
	ErrorRequests     int64
	InputTokens       int64
	OutputTokens      int64
	CachedInputTokens int64
	CacheWriteTokens  int64
	CostMillicents    int64
}

// OutboundAICustomerUsage is one UTC day of per-customer usage, most
// expensive first. TrackedCustomers counts the day's rows.
type OutboundAICustomerUsage struct {
	UsageDate        string
	TrackedCustomers int64
	Items            []OutboundAICustomerUsageItem
}

// OutboundAICustomerStore reads the per-customer rollups outboundd writes.
// An empty customer lists the day's top customers; otherwise customer, a
// tenant UUID or ref:EXTERNAL_REF, reads that one. It returns ErrNotFound
// for an integration that is not one of the account's managed ones and
// ErrInvalidArgument for a bad day or customer.
type OutboundAICustomerStore interface {
	GetOutboundAICustomerUsage(ctx context.Context, accountID, integrationID, usageDate, customer string, limit int) (OutboundAICustomerUsage, error)
}

// outboundAICustomerFilter is a validated customer filter: at most one of
// tenantID and externalRef is set.
type outboundAICustomerFilter struct {
	tenantID, externalRef string
}

// outboundAICustomerUsageQuery validates a per-customer usage read and
// defaults the day to today. The day must be inside the rollup retention.
func outboundAICustomerUsageQuery(usageDate, customer string, now time.Time) (string, outboundAICustomerFilter, bool) {
	var filter outboundAICustomerFilter
	if customer != "" {
		if api.ValidateIssueCustomerName(customer) != nil {
			return "", filter, false
		}
		if ref, ok := strings.CutPrefix(customer, api.IssueCustomerRefPrefix); ok {
			filter.externalRef = ref
		} else {
			filter.tenantID = uuid.MustParse(customer).String()
		}
	}
	utcNow := now.UTC()
	if usageDate == "" {
		usageDate = utcNow.Format("2006-01-02")
	}
	day, err := time.Parse("2006-01-02", usageDate)
	if err != nil {
		return "", filter, false
	}
	today := time.Date(utcNow.Year(), utcNow.Month(), utcNow.Day(), 0, 0, 0, 0, time.UTC)
	oldest := today.AddDate(0, 0, -api.OutboundAICustomerUsageRetentionDays)
	return usageDate, filter, !day.Before(oldest) && !day.After(today)
}
