package outbound

import (
	"context"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Tenant upgrade links (ADR-20261219084814 §5): a customer refused by a
// daily AI limit its tenant plan set gets its plan page in the problem's
// upgrade_url when it can move to a bigger plan. apid mints the link over
// its Auth service; outboundd keeps one per tenant for a while, waits at
// most a second, and leaves the field out when apid cannot answer.

// TenantUpgradeLinker asks apid for a tenant's plan page link:
// apidgrpc.TenantUpgradeLinks. "" means no bigger plan.
type TenantUpgradeLinker interface {
	TenantUpgradeLink(ctx context.Context, accountID, tenantID string) (string, time.Time, error)
}

const (
	tenantLinkTimeout    = time.Second
	tenantLinkFailureTTL = 30 * time.Second
	tenantLinkCacheMax   = 10000
)

type tenantLinkEntry struct {
	url     string
	expires time.Time
}

// tenantLinkCache keeps links per tenant; its zero value is ready.
type tenantLinkCache struct {
	mu        sync.Mutex
	entries   map[string]tenantLinkEntry
	downUntil time.Time
}

// tenantUpgradeURL returns the refused customer's plan page link, or "".
func (h *Handler) tenantUpgradeURL(ctx context.Context, accountID, tenantID string) string {
	if h.TenantUpgradeLinks == nil || accountID == "" || tenantID == "" {
		return ""
	}
	c := &h.tenantLinks
	now := time.Now()
	c.mu.Lock()
	e, ok := c.entries[tenantID]
	down := now.Before(c.downUntil)
	c.mu.Unlock()
	if ok && now.Before(e.expires) {
		return e.url
	}
	if down {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), tenantLinkTimeout)
	defer cancel()
	link, linkExpires, err := h.TenantUpgradeLinks.TenantUpgradeLink(ctx, accountID, tenantID)
	if err != nil {
		if h.Log != nil {
			h.Log.Warn("tenant upgrade link unavailable", "err", err, "tenant_id", tenantID)
		}
		c.mu.Lock()
		c.downUntil = now.Add(tenantLinkFailureTTL)
		c.mu.Unlock()
		return ""
	}
	expires := now.Add(api.PlatformTenantUpgradeLinkCacheTTL)
	// Keep a link well inside its own lifetime, so a cached one always opens.
	if link != "" && !linkExpires.IsZero() && linkExpires.Add(-time.Hour).Before(expires) {
		expires = linkExpires.Add(-time.Hour)
	}
	c.mu.Lock()
	if c.entries == nil || len(c.entries) >= tenantLinkCacheMax {
		c.entries = map[string]tenantLinkEntry{}
	}
	c.entries[tenantID] = tenantLinkEntry{url: link, expires: expires}
	c.mu.Unlock()
	return link
}
