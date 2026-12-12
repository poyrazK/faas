package outbound

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// ErrAICustomerUnknown is a customer value that names no active platform
// tenant of the account.
var ErrAICustomerUnknown = errors.New("outbound: AI customer names no active tenant")

// AICustomerResolver resolves an X-Gregale-AI-Customer value, a tenant UUID
// or ref:EXTERNAL_REF, to the ID of an active platform tenant of the
// account (ADR-20261212122309). It returns ErrAICustomerUnknown when there
// is none.
type AICustomerResolver interface {
	ResolveAICustomer(ctx context.Context, accountID, customer string) (string, error)
}

// aiCustomerProblem is why a call's customer header was refused.
type aiCustomerProblem struct {
	status int
	code   string
	title  string
}

var (
	errAICustomerUnknownProblem = &aiCustomerProblem{status: http.StatusBadRequest, code: "outbound_ai_customer_unknown",
		title: "X-Gregale-AI-Customer must be one active platform tenant of the account: its UUID or ref:EXTERNAL_REF"}
	errAICustomerUnavailableProblem = &aiCustomerProblem{status: http.StatusServiceUnavailable, code: "outbound_ai_customer_unavailable",
		title: "The AI call's customer could not be resolved"}
)

// aiCallCustomer reads an AI call's optional X-Gregale-AI-Customer header
// and resolves it to a platform tenant of the integration's account. Only
// customer-owned AI integrations attribute calls to tenants; on others the
// header is ignored. The gateway never forwards X-Gregale-* headers, so it
// does not reach the provider.
func (h *Handler) aiCallCustomer(ctx context.Context, r *http.Request, integration Integration) (string, *aiCustomerProblem) {
	if integration.AIProvider == "" || integration.OwnerKind != IntegrationOwnerCustomer {
		return "", nil
	}
	values := r.Header.Values(api.OutboundAICustomerHeader)
	if len(values) == 0 {
		return "", nil
	}
	if len(values) > 1 || api.ValidateIssueCustomerName(values[0]) != nil {
		return "", errAICustomerUnknownProblem
	}
	if tenantID, ok := h.aiCustomers.get(integration.AccountID, values[0], time.Now()); ok {
		return tenantID, nil
	}
	resolver, ok := h.Backend.(AICustomerResolver)
	if !ok {
		return "", errAICustomerUnavailableProblem
	}
	tenantID, err := resolver.ResolveAICustomer(ctx, integration.AccountID, values[0])
	switch {
	case errors.Is(err, ErrAICustomerUnknown):
		return "", errAICustomerUnknownProblem
	case err != nil:
		if h.Log != nil {
			h.Log.Warn("outbound: resolve AI customer failed", "integration_id", integration.ID, "err", err)
		}
		return "", errAICustomerUnavailableProblem
	}
	h.aiCustomers.put(integration.AccountID, values[0], tenantID, time.Now())
	return tenantID, nil
}

// aiCustomerCache keeps resolved customer values for
// OutboundAICustomerCacheSeconds, so a busy app does not look its tenant
// up on every call. Unknown values are not cached: a tenant created a
// moment ago resolves on its first call.
type aiCustomerCache struct {
	mu      sync.Mutex
	entries map[aiCustomerKey]aiCustomerEntry
}

type aiCustomerKey struct{ accountID, customer string }

type aiCustomerEntry struct {
	tenantID string
	expires  time.Time
}

func (c *aiCustomerCache) get(accountID, customer string, now time.Time) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[aiCustomerKey{accountID, customer}]
	if !ok || !now.Before(entry.expires) {
		return "", false
	}
	return entry.tenantID, true
}

func (c *aiCustomerCache) put(accountID, customer, tenantID string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[aiCustomerKey]aiCustomerEntry)
	}
	if len(c.entries) >= api.OutboundAICustomerCacheEntries {
		for key, entry := range c.entries {
			if !now.Before(entry.expires) {
				delete(c.entries, key)
			}
		}
		if len(c.entries) >= api.OutboundAICustomerCacheEntries {
			clear(c.entries)
		}
	}
	c.entries[aiCustomerKey{accountID, customer}] = aiCustomerEntry{tenantID: tenantID,
		expires: now.Add(api.OutboundAICustomerCacheSeconds * time.Second)}
}
