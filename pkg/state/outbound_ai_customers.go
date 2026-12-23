package state

import (
	"context"
	"errors"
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
		parsed, ok := parseOutboundAICustomer(customer)
		if !ok {
			return "", filter, false
		}
		filter = parsed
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

// ErrOutboundAICustomerLimitsFull refuses a new customer limit on an
// integration that already has OutboundAICustomerLimitsPerIntegration.
var ErrOutboundAICustomerLimitsFull = errors.New("state: outbound AI customer limits are full")

// OutboundAICustomerLimitStore owns an integration's per-customer AI
// limits (ADR-20261212122309 slice 4). customer is a tenant UUID or
// ref:EXTERNAL_REF of the account. Each returns ErrNotFound for an
// integration that is not one of the account's managed ones or a customer
// that names no tenant, and ErrInvalidArgument for a bad customer value, a
// bad limit, or an integration without AI handling.
type OutboundAICustomerLimitStore interface {
	ListOutboundAICustomerLimits(ctx context.Context, accountID, integrationID string) (api.OutboundAICustomerLimits, error)
	SetOutboundAICustomerLimit(ctx context.Context, accountID, integrationID, customer string,
		req api.PutOutboundAICustomerLimitRequest) (api.OutboundAICustomerLimit, error)
	DeleteOutboundAICustomerLimit(ctx context.Context, accountID, integrationID, customer string) error
}

// parseOutboundAICustomer validates a customer value.
func parseOutboundAICustomer(customer string) (outboundAICustomerFilter, bool) {
	var filter outboundAICustomerFilter
	if api.ValidateIssueCustomerName(customer) != nil {
		return filter, false
	}
	if ref, ok := strings.CutPrefix(customer, api.IssueCustomerRefPrefix); ok {
		filter.externalRef = ref
	} else {
		filter.tenantID = uuid.MustParse(customer).String()
	}
	return filter, true
}
