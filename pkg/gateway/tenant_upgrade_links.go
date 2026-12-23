package gateway

import (
	"context"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Tenant upgrade links (ADR-20261219084814 §5): a platform tenant refused
// by its request budget gets its plan page in the problem's upgrade_url
// when it can move to a bigger plan. apid mints the link; the gateway
// reuses one per tenant for a while and leaves the field out when apid
// cannot answer quickly, as with consumer links.

// TenantUpgradeLinker asks apid for a tenant's plan page link:
// apidgrpc.TenantUpgradeLinks. "" means no bigger plan.
type TenantUpgradeLinker interface {
	TenantUpgradeLink(ctx context.Context, accountID, tenantID string) (string, time.Time, error)
	// TenantFeatureUpgradeLink is "" unless a bigger plan the tenant can
	// pick includes every feature (ADR-20261221215854 §5).
	TenantFeatureUpgradeLink(ctx context.Context, accountID, tenantID string, features []string) (string, time.Time, error)
}

// WithTenantUpgradeLinks adds plan page links to tenant budget refusals.
func (h *Handler) WithTenantUpgradeLinks(l TenantUpgradeLinker) *Handler {
	h.tenantUpgradeLinks, h.tenantUpgradeLinkCache = l, &upgradeLinkCache{}
	return h
}

// tenantUpgradeURL returns the tenant's plan page link, or "".
func (h *Handler) tenantUpgradeURL(ctx context.Context, accountID, tenantID string) string {
	return h.tenantFeatureUpgradeURL(ctx, accountID, tenantID, nil)
}

// tenantFeatureUpgradeURL returns the tenant's plan page link when a bigger
// plan includes features, or "". No features: any bigger plan.
func (h *Handler) tenantFeatureUpgradeURL(ctx context.Context, accountID, tenantID string, features []string) string {
	if h.tenantUpgradeLinks == nil || tenantID == "" {
		return ""
	}
	key := tenantID
	if len(features) > 0 {
		key += "\x00" + strings.Join(features, ",")
	}
	return h.tenantUpgradeLinkCache.lookup(ctx, key, api.PlatformTenantUpgradeLinkCacheTTL, func(ctx context.Context) (string, time.Time, error) {
		if len(features) > 0 {
			return h.tenantUpgradeLinks.TenantFeatureUpgradeLink(ctx, accountID, tenantID, features)
		}
		return h.tenantUpgradeLinks.TenantUpgradeLink(ctx, accountID, tenantID)
	}, func(err error) {
		if h.log != nil {
			h.log.Warn("tenant upgrade link unavailable", "err", err, "tenant_id", tenantID)
		}
	})
}

// lookup returns key's cached link, or mints one with mint within
// upgradeLinkTimeout, keeping it for ttl and always well inside its own
// life. A failure leaves the field out for upgradeLinkFailureTTL.
func (c *upgradeLinkCache) lookup(ctx context.Context, key string, ttl time.Duration,
	mint func(context.Context) (string, time.Time, error), warn func(error)) string {
	now := time.Now()
	c.mu.Lock()
	e, ok := c.entries[key]
	down := now.Before(c.downUntil)
	c.mu.Unlock()
	if ok && now.Before(e.expires) {
		return e.url
	}
	if down {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), upgradeLinkTimeout)
	defer cancel()
	link, linkExpires, err := mint(ctx)
	if err != nil {
		warn(err)
		c.mu.Lock()
		c.downUntil = now.Add(upgradeLinkFailureTTL)
		c.mu.Unlock()
		return ""
	}
	expires := now.Add(ttl)
	if link != "" && !linkExpires.IsZero() && linkExpires.Add(-time.Hour).Before(expires) {
		expires = linkExpires.Add(-time.Hour)
	}
	c.mu.Lock()
	if c.entries == nil || len(c.entries) >= oauthConsumerCacheMax {
		c.entries = map[string]upgradeLinkEntry{}
	}
	c.entries[key] = upgradeLinkEntry{url: link, expires: expires}
	c.mu.Unlock()
	return link
}
