package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// RouteTraffic is the settled, exact-route telemetry for the effective window.
// Counts are omitted unless telemetry delivery for the window was confirmed.
type RouteTraffic struct {
	AppID             string              `json:"app_id"`
	Scope             string              `json:"scope,omitempty"`
	EnvironmentID     string              `json:"environment_id,omitempty"`
	Method            string              `json:"method"`
	Path              string              `json:"path"`
	From              time.Time           `json:"from"`
	Until             time.Time           `json:"until"`
	TelemetryComplete *bool               `json:"telemetry_complete,omitempty"`
	TelemetryGaps     []string            `json:"telemetry_gaps,omitempty"`
	Requests          *int64              `json:"requests,omitempty"`
	ErrorRatePct      *float64            `json:"error_rate_pct,omitempty"`
	P95MS             *int32              `json:"p95_ms,omitempty"`
	LastObservedAt    *time.Time          `json:"last_observed_at,omitempty"`
	Previous          *RouteTrafficWindow `json:"previous,omitempty"`
}

// RouteTrafficWindow contains evidence for one half-open comparison window.
type RouteTrafficWindow struct {
	From              time.Time `json:"from"`
	Until             time.Time `json:"until"`
	TelemetryComplete *bool     `json:"telemetry_complete,omitempty"`
	TelemetryGaps     []string  `json:"telemetry_gaps,omitempty"`
	Requests          *int64    `json:"requests,omitempty"`
	ErrorRatePct      *float64  `json:"error_rate_pct,omitempty"`
	P95MS             *int32    `json:"p95_ms,omitempty"`
}

type RouteTrafficOptions struct {
	Method, Path, Since, Until, Scope, Environment string
	ComparePrevious                                bool
}

func (c *Client) GetAppRouteTraffic(ctx context.Context, slug string, opts RouteTrafficOptions) (RouteTraffic, error) {
	query := routeTrafficQueryValues(opts)
	if opts.ComparePrevious {
		query.Set("compare", "previous")
	}
	var out RouteTraffic
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/routes/traffic?"+query.Encode(), nil, &out)
	return out, err
}

func routeTrafficQueryValues(opts RouteTrafficOptions) url.Values {
	query := url.Values{"method": {opts.Method}, "path": {opts.Path}}
	for key, value := range map[string]string{"since": opts.Since, "until": opts.Until, "scope": opts.Scope, "environment": opts.Environment} {
		if value != "" {
			query.Set(key, value)
		}
	}
	return query
}
