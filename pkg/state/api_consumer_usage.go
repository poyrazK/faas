package state

import (
	"context"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

const AnonymousConsumerKey = "__anonymous__"

// ConsumerUsageStore is intentionally narrower than Store. The usage ledger
// is an additive capability used by the apid gRPC receiver and the owner read
// surface; keeping it separate avoids forcing every Store test double to
// implement billing-specific methods during the rollout.
type ConsumerUsageStore interface {
	RecordAPIConsumerUsage(context.Context, APIConsumerUsageEvent) (bool, error)
	ListAPIConsumerUsage(context.Context, string, string, string, time.Time, time.Time) ([]APIConsumerUsageBucket, error)
}

// ConsumerRouteUsageStore reads route-level billable minutes for rate-card
// route weights (ADR-952). Optional, like ConsumerUsageStore.
type ConsumerRouteUsageStore interface {
	ListAPIConsumerRouteUsage(ctx context.Context, accountID, appID, consumerKey string, since, until time.Time) ([]APIConsumerRouteUsageBucket, error)
}

// PlatformTenantSourceRouteUsageStore reads the per-route counts of a
// tenant's surface and JWT-rule requests (ADR-1310).
type PlatformTenantSourceRouteUsageStore interface {
	ListPlatformTenantSourceRouteUsage(ctx context.Context, accountID, tenantID string, since, until time.Time) ([]PlatformTenantSourceRouteUsageBucket, error)
}

var (
	_ PlatformTenantSourceRouteUsageStore = (*MemStore)(nil)
	_ PlatformTenantSourceRouteUsageStore = (*PgStore)(nil)
)

func (m *MemStore) ListPlatformTenantSourceRouteUsage(_ context.Context, accountID, tenantID string, since, until time.Time) ([]PlatformTenantSourceRouteUsageBucket, error) {
	if !until.After(since) {
		return nil, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	prefix := accountID + "\x00" + tenantID + "\x00"
	var out []PlatformTenantSourceRouteUsageBucket
	for key, bucket := range m.platformTenantSourceRouteUsage {
		if strings.HasPrefix(key, prefix) && !bucket.WindowStart.Before(since) && bucket.WindowStart.Before(until) {
			out = append(out, bucket)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if !a.WindowStart.Equal(b.WindowStart) {
			return a.WindowStart.Before(b.WindowStart)
		}
		return a.AppID+a.SourceKind+a.SourceID+a.Route < b.AppID+b.SourceKind+b.SourceID+b.Route
	})
	return out, nil
}

// billingRouteFor returns the route label to keep for an event: consumer
// traffic with a well-formed label and billable units. A malformed label is
// dropped rather than rejected so a replayed financial fact never wedges the
// gateway outbox; its units then count at weight 1.
func billingRouteFor(event APIConsumerUsageEvent) string {
	if event.ConsumerKey == AnonymousConsumerKey || event.BillableUnits <= 0 || !ValidBillingRoute(event.BillingRoute) {
		return ""
	}
	return event.BillingRoute
}

// tenantSourceRouteFor is the billing route of a billable request through a
// tenant surface or JWT authorization rule, which tenant route weights
// price (ADR-1310), or "".
func tenantSourceRouteFor(event APIConsumerUsageEvent) (kind, sourceID, route string) {
	if event.PlatformTenantID == "" || event.BillableUnits <= 0 || !ValidBillingRoute(event.BillingRoute) {
		return "", "", ""
	}
	switch {
	case event.PlatformTenantSurfaceID != "":
		return "surface", event.PlatformTenantSurfaceID, event.BillingRoute
	case event.PlatformTenantJWTAuthorizationRuleID != "":
		return "jwt", event.PlatformTenantJWTAuthorizationRuleID, event.BillingRoute
	}
	return "", "", ""
}

func consumerRouteUsageKey(accountID, appID, consumerKey, route string, minute time.Time) string {
	return accountID + "\x00" + appID + "\x00" + consumerKey + "\x00" + route + "\x00" + minute.UTC().Format(time.RFC3339)
}

// ValidateAPIConsumerUsageEvent checks the wire-independent financial fact.
// The apid receiver uses it to reject malformed replay records permanently,
// while storage failures remain retryable.
func ValidateAPIConsumerUsageEvent(event APIConsumerUsageEvent) error {
	if _, err := uuid.Parse(event.EventID); err != nil {
		return fmt.Errorf("consumer usage: event_id must be a UUID: %w", err)
	}
	if _, err := uuid.Parse(event.AccountID); err != nil {
		return fmt.Errorf("consumer usage: account_id must be a UUID: %w", err)
	}
	if _, err := uuid.Parse(event.AppID); err != nil {
		return fmt.Errorf("consumer usage: app_id must be a UUID: %w", err)
	}
	if event.ConsumerKey != AnonymousConsumerKey {
		if _, err := uuid.Parse(event.ConsumerKey); err != nil {
			return fmt.Errorf("consumer usage: consumer_key must be a UUID or %q: %w", AnonymousConsumerKey, err)
		}
	}
	if event.PlatformTenantID != "" {
		if _, err := uuid.Parse(event.PlatformTenantID); err != nil {
			return fmt.Errorf("consumer usage: platform_tenant_id must be a UUID: %w", err)
		}
	}
	if event.PlatformTenantSurfaceID != "" {
		if _, err := uuid.Parse(event.PlatformTenantSurfaceID); err != nil {
			return fmt.Errorf("consumer usage: platform_tenant_surface_id must be a UUID: %w", err)
		}
	}
	if event.PlatformTenantJWTAuthorizationRuleID != "" {
		if _, err := uuid.Parse(event.PlatformTenantJWTAuthorizationRuleID); err != nil {
			return fmt.Errorf("consumer usage: platform_tenant_jwt_authorization_rule_id must be a UUID: %w", err)
		}
	}
	if event.ConsumerKey == AnonymousConsumerKey {
		if event.PlatformTenantID == "" {
			if event.PlatformTenantSurfaceID != "" || event.PlatformTenantJWTAuthorizationRuleID != "" {
				return fmt.Errorf("consumer usage: anonymous source attribution requires a tenant")
			}
		} else if (event.PlatformTenantSurfaceID == "") == (event.PlatformTenantJWTAuthorizationRuleID == "") {
			return fmt.Errorf("consumer usage: anonymous tenant attribution requires exactly one surface or JWT rule")
		}
	} else if event.PlatformTenantSurfaceID != "" || event.PlatformTenantJWTAuthorizationRuleID != "" {
		return fmt.Errorf("consumer usage: consumer events cannot claim an anonymous tenant source")
	}
	if event.WindowStart.IsZero() {
		return fmt.Errorf("consumer usage: window_start is required")
	}
	if !event.WindowStart.Equal(event.WindowStart.UTC().Truncate(time.Minute)) {
		return fmt.Errorf("consumer usage: window_start must be a UTC minute")
	}
	if event.RequestCount <= 0 {
		return fmt.Errorf("consumer usage: request_count must be positive")
	}
	if event.ErrorCount < 0 || event.ErrorCount > event.RequestCount {
		return fmt.Errorf("consumer usage: error_count must be between zero and request_count")
	}
	if event.BillableUnits < 0 || event.BillableUnits > event.RequestCount {
		return fmt.Errorf("consumer usage: billable_units must be between zero and request_count")
	}
	if event.ComputeMS < 0 || event.ComputeMS > event.RequestCount*MaxUsageComputeMSPerRequest ||
		event.ResponseBytes < 0 || event.ResponseBytes > event.RequestCount*MaxUsageResponseBytesPerRequest {
		return fmt.Errorf("consumer usage: compute_ms and response_bytes must be non-negative and bounded per request")
	}
	if event.UnbilledComputeMS < 0 || event.UnbilledComputeMS > event.RequestCount*MaxUsageComputeMSPerRequest ||
		(event.UnbilledComputeMS > 0 && (event.BillableUnits > 0 || event.PlatformTenantID == "")) {
		return fmt.Errorf("consumer usage: unbilled_compute_ms belongs to unbilled tenant requests and is bounded per request")
	}
	if err := validateMeterUnits(event); err != nil {
		return err
	}
	tenantSource := event.PlatformTenantSurfaceID != "" || event.PlatformTenantJWTAuthorizationRuleID != ""
	if (event.ComputeMS > 0 || event.ResponseBytes > 0) && ((event.ConsumerKey == AnonymousConsumerKey && !tenantSource) || event.BillableUnits == 0) {
		return fmt.Errorf("consumer usage: compute and response size belong to billable consumer or tenant-source requests")
	}
	if audit := event.Audit; audit != nil {
		if event.RequestCount != 1 {
			return fmt.Errorf("request audit: one event must describe exactly one request")
		}
		if audit.RouteTemplate == "" || len(audit.RouteTemplate) > 256 || strings.ContainsAny(audit.RouteTemplate, "?#\x00\r\n\t") || audit.Method == "" || len(audit.Method) > 16 || audit.HTTPStatus < 100 || audit.HTTPStatus > 599 {
			return fmt.Errorf("request audit: invalid route, method, or status")
		}
		if audit.LatencyMS < 0 || audit.LatencyMS > 86_400_000 || audit.OccurredAt.IsZero() || audit.OccurredAt.After(time.Now().Add(5*time.Minute)) {
			return fmt.Errorf("request audit: invalid latency or occurrence time")
		}
		if len(audit.TraceID) != 0 && len(audit.TraceID) != 32 {
			return fmt.Errorf("request audit: invalid trace ID")
		}
		if audit.DeploymentID != "" {
			if _, err := uuid.Parse(audit.DeploymentID); err != nil {
				return fmt.Errorf("request audit: invalid deployment ID: %w", err)
			}
		}
		if len(audit.CommitSHA) > 64 || len(audit.RequestID) > 128 {
			return fmt.Errorf("request audit: oversized revision or request ID")
		}
		if audit.SourceIP != "" {
			if _, err := netip.ParseAddr(audit.SourceIP); err != nil {
				return fmt.Errorf("request audit: invalid source IP: %w", err)
			}
		}
	}
	if route := discoveredRouteFor(event); route != "" {
		if route == discoveredRouteOverflow {
			return fmt.Errorf("api discovery: overflow label is reserved")
		}
		if event.RequestCount != 1 || len(route) > 256 || strings.ContainsAny(route, "?#\x00\r\n\t") {
			return fmt.Errorf("api discovery: invalid request count or route")
		}
		method, path, ok := strings.Cut(route, " ")
		if !ok || len(method) == 0 || len(method) > 16 || !strings.HasPrefix(path, "/") || len(path) == 0 {
			return fmt.Errorf("api discovery: invalid method/template")
		}
		if event.Audit != nil && event.DiscoveredRoute != "" && event.Audit.RouteTemplate != event.DiscoveredRoute {
			return fmt.Errorf("api discovery: route conflicts with audit evidence")
		}
	}
	return nil
}

func consumerUsageBucketKey(accountID, appID, consumerKey string, minute time.Time) string {
	return accountID + "\x00" + appID + "\x00" + consumerKey + "\x00" + minute.UTC().Format(time.RFC3339)
}

func platformTenantUsageBucketKey(accountID, tenantID, appID, consumerKey string, minute time.Time) string {
	return accountID + "\x00" + tenantID + "\x00" + consumerUsageBucketKey(accountID, appID, consumerKey, minute)
}

// RecordAPIConsumerUsage applies one event exactly once and returns true when
// the event changed the aggregate. The MemStore implementation mirrors the
// Postgres event-ledger transaction and is used by handler tests.
func (m *MemStore) RecordAPIConsumerUsage(_ context.Context, event APIConsumerUsageEvent) (bool, error) {
	if err := ValidateAPIConsumerUsageEvent(event); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.apiConsumerUsageEvents[event.EventID]; exists {
		identity := m.apiConsumerUsageEvents[event.EventID]
		if identity.accountID != event.AccountID || identity.appID != event.AppID {
			return false, fmt.Errorf("consumer usage: event ID belongs to another account or app")
		}
		if event.Audit != nil {
			m.recordRequestAuditLocked(event)
		}
		if payload := m.recordDiscoveredRouteLocked(event); len(payload) > 0 {
			if err := m.appendEventLocked("apid", "event.published", &event.AccountID, payload, nil, time.Now().UTC()); err != nil {
				return false, err
			}
		}
		return false, nil
	}
	if event.PlatformTenantID != "" {
		tenant, ok := m.platformTenants[event.PlatformTenantID]
		if !ok || tenant.AccountID != event.AccountID {
			return false, ErrNotFound
		}
	}
	key := consumerUsageBucketKey(event.AccountID, event.AppID, event.ConsumerKey, event.WindowStart)
	bucket := m.apiConsumerUsage[key]
	if bucket.AppID == "" {
		bucket = APIConsumerUsageBucket{
			AccountID: event.AccountID, AppID: event.AppID, ConsumerKey: event.ConsumerKey,
			WindowStart: event.WindowStart.UTC(),
		}
	}
	bucket.RequestCount += event.RequestCount
	bucket.ErrorCount += event.ErrorCount
	bucket.BillableUnits += event.BillableUnits
	bucket.ComputeMS += event.ComputeMS
	bucket.ResponseBytes += event.ResponseBytes
	m.apiConsumerUsage[key] = bucket
	recordedAt := time.Now().UTC()
	m.apiConsumerUsageRecordedAt[event.AccountID+"\x00"+event.AppID+"\x00"+event.ConsumerKey] = recordedAt
	if event.PlatformTenantID != "" {
		m.platformTenantUsageRecordedAt[event.AccountID+"\x00"+event.PlatformTenantID] = recordedAt
	}
	m.recordMeterUnitsLocked(event)
	if route := billingRouteFor(event); route != "" {
		routeKey := consumerRouteUsageKey(event.AccountID, event.AppID, event.ConsumerKey, route, event.WindowStart)
		routeBucket := m.apiConsumerRouteUsage[routeKey]
		routeBucket.WindowStart, routeBucket.Route = event.WindowStart.UTC(), route
		routeBucket.BillableUnits += event.BillableUnits
		m.apiConsumerRouteUsage[routeKey] = routeBucket
	}
	if event.PlatformTenantID != "" {
		subject := event.ConsumerKey
		if event.PlatformTenantSurfaceID != "" {
			subject = "surface:" + event.PlatformTenantSurfaceID
		} else if event.PlatformTenantJWTAuthorizationRuleID != "" {
			subject = "jwt:" + event.PlatformTenantJWTAuthorizationRuleID
		}
		tenantKey := platformTenantUsageBucketKey(event.AccountID, event.PlatformTenantID, event.AppID, subject, event.WindowStart)
		tenantBucket := m.platformTenantUsage[tenantKey]
		if tenantBucket.AppID == "" {
			tenantBucket = APIConsumerUsageBucket{AccountID: event.AccountID, AppID: event.AppID,
				WindowStart: event.WindowStart.UTC()}
			if event.PlatformTenantSurfaceID != "" {
				tenantBucket.SurfaceID = event.PlatformTenantSurfaceID
			} else if event.PlatformTenantJWTAuthorizationRuleID != "" {
				tenantBucket.JWTAuthorizationRuleID = event.PlatformTenantJWTAuthorizationRuleID
			} else {
				tenantBucket.ConsumerKey = event.ConsumerKey
			}
		}
		tenantBucket.RequestCount += event.RequestCount
		tenantBucket.ErrorCount += event.ErrorCount
		tenantBucket.BillableUnits += event.BillableUnits
		tenantBucket.ComputeMS += event.ComputeMS
		tenantBucket.ResponseBytes += event.ResponseBytes
		m.platformTenantUsage[tenantKey] = tenantBucket
		if kind, sourceID, route := tenantSourceRouteFor(event); route != "" {
			routeKey := platformTenantUsageBucketKey(event.AccountID, event.PlatformTenantID, event.AppID, kind+":"+sourceID, event.WindowStart) + "\x00" + route
			routeBucket := m.platformTenantSourceRouteUsage[routeKey]
			routeBucket.AppID, routeBucket.SourceKind, routeBucket.SourceID = event.AppID, kind, sourceID
			routeBucket.WindowStart, routeBucket.Route = event.WindowStart.UTC(), route
			routeBucket.BillableUnits += event.BillableUnits
			if m.platformTenantSourceRouteUsage == nil {
				m.platformTenantSourceRouteUsage = map[string]PlatformTenantSourceRouteUsageBucket{}
			}
			m.platformTenantSourceRouteUsage[routeKey] = routeBucket
		}
	}
	m.apiConsumerUsageEvents[event.EventID] = usageEventIdentity{accountID: event.AccountID, appID: event.AppID}
	if event.Audit != nil {
		m.recordRequestAuditLocked(event)
	}
	if payload := m.recordDiscoveredRouteLocked(event); len(payload) > 0 {
		if err := m.appendEventLocked("apid", "event.published", &event.AccountID, payload, nil, time.Now().UTC()); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (m *MemStore) ListAPIConsumerRouteUsage(_ context.Context, accountID, appID, consumerKey string, since, until time.Time) ([]APIConsumerRouteUsageBucket, error) {
	if accountID == "" || appID == "" || consumerKey == "" || !until.After(since) {
		return nil, ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	prefix := accountID + "\x00" + appID + "\x00" + consumerKey + "\x00"
	var out []APIConsumerRouteUsageBucket
	for key, bucket := range m.apiConsumerRouteUsage {
		if strings.HasPrefix(key, prefix) && !bucket.WindowStart.Before(since) && bucket.WindowStart.Before(until) {
			out = append(out, bucket)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].WindowStart.Equal(out[j].WindowStart) {
			return out[i].Route < out[j].Route
		}
		return out[i].WindowStart.Before(out[j].WindowStart)
	})
	return out, nil
}

func (m *MemStore) ListAPIConsumerUsage(_ context.Context, accountID, appID, consumerKey string, since, until time.Time) ([]APIConsumerUsageBucket, error) {
	if accountID == "" || appID == "" || consumerKey == "" || !until.After(since) {
		return nil, ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []APIConsumerUsageBucket
	for _, bucket := range m.apiConsumerUsage {
		if bucket.AccountID != accountID || bucket.AppID != appID || bucket.ConsumerKey != consumerKey {
			continue
		}
		if bucket.WindowStart.Before(since) || !bucket.WindowStart.Before(until) {
			continue
		}
		out = append(out, bucket)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].WindowStart.Before(out[j].WindowStart) })
	return out, nil
}
