package gateway

import (
	"context"
	"crypto/subtle"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routeprobe"
)

// Route probes (ADR-847) are a separate challenge kind from the hosting smoke.
// A probe token pins one live deployment of one app. It passes the platform's
// own auth gates (ADR-847 amendment 2) but never an auth check the app runs itself,
// and the request writes no usage. Saved preview comparisons can retain
// the exact response from a failed confirmation request.

type routeProbeValidator interface {
	ValidateRouteProbe(appID, deploymentID, token string) bool
}

type routeProbeKey struct{}
type comparisonProbeResponseKey struct{}

type comparisonProbeObservation struct {
	path   string
	served atomic.Bool
}

func comparisonProbeResponse(ctx context.Context) *comparisonProbeObservation {
	response, _ := ctx.Value(comparisonProbeResponseKey{}).(*comparisonProbeObservation)
	return response
}

func (h *Handler) captureComparisonProbe(r *http.Request, app App, deploymentID, token string) bool {
	if r.Method != http.MethodGet || r.URL.RawQuery != "" || !api.MustLimitsFor(app.Plan).DebugTelemetryEnabled {
		return false
	}
	resolver, ok := h.backend.(interface {
		RouteProbeComparisonPath(string, string, string) string
	})
	return ok && resolver.RouteProbeComparisonPath(app.ID, deploymentID, token) == r.URL.EscapedPath()
}

type routeProbeRequest struct {
	deploymentID, token string
	// unbilled marks a protection-baseline health probe
	// (ADR-20261116120000 §3): a wake it alone causes is not billed.
	unbilled bool
}

func withRouteProbe(ctx context.Context, deploymentID, token string, unbilled bool) context.Context {
	return context.WithValue(ctx, routeProbeKey{}, routeProbeRequest{deploymentID, token, unbilled})
}

// isRouteProbe reports whether the request is an authenticated route probe.
func isRouteProbe(ctx context.Context) bool {
	probe, ok := ctx.Value(routeProbeKey{}).(routeProbeRequest)
	return ok && probe.deploymentID != ""
}

// isUnbilledRouteProbe reports an authenticated protection-baseline health
// probe.
func isUnbilledRouteProbe(ctx context.Context) bool {
	probe, ok := ctx.Value(routeProbeKey{}).(routeProbeRequest)
	return ok && probe.deploymentID != "" && probe.unbilled
}

// routeProbeUnbilled reports whether the probe's challenge was issued as an
// unbilled health probe.
func (h *Handler) routeProbeUnbilled(app App, deploymentID, token string) bool {
	resolver, ok := h.backend.(interface {
		RouteProbeUnbilled(string, string, string) bool
	})
	return ok && resolver.RouteProbeUnbilled(app.ID, deploymentID, token)
}

// PlatformProbeWakeRecorder records a wake caused only by an unbilled
// health probe; gatewayd wires it to the state store.
type PlatformProbeWakeRecorder func(ctx context.Context, appID, instanceID string, wokeAt, probeDoneAt time.Time)

// WithPlatformProbeWakeRecorder installs the probe wake ledger writer.
func (b *PGBackend) WithPlatformProbeWakeRecorder(fn PlatformProbeWakeRecorder) *PGBackend {
	if b != nil {
		b.probeWakeRecorder = fn
	}
	return b
}

// RecordPlatformProbeWake forwards to the installed recorder, if any.
func (b *PGBackend) RecordPlatformProbeWake(ctx context.Context, appID, instanceID string, wokeAt, probeDoneAt time.Time) {
	if b == nil || b.probeWakeRecorder == nil {
		return
	}
	b.probeWakeRecorder(ctx, appID, instanceID, wokeAt, probeDoneAt)
}

// recordPlatformProbeWake records that an unbilled health probe alone woke
// the instance that served it, so meterd leaves the wake unbilled and
// schedd parks it once the probe is done (ADR-20261116120000 §3). Only an
// admitted wake counts: a request that joined someone else's wake did not
// cause it.
func (h *Handler) recordPlatformProbeWake(r *http.Request, appID, instanceID string, wokeAt time.Time) {
	if !isUnbilledRouteProbe(r.Context()) || instanceID == "" || wokeAt.IsZero() {
		return
	}
	recorder, ok := h.backend.(interface {
		RecordPlatformProbeWake(context.Context, string, string, time.Time, time.Time)
	})
	if !ok {
		return
	}
	recorder.RecordPlatformProbeWake(context.WithoutCancel(r.Context()), appID, instanceID, wokeAt, time.Now())
}

// routeProbePassesPlatformAuth reports whether a request is a validated route
// probe that may pass the platform's own auth gates (require_authn and
// public_auth). The challenge binds it to one live deployment of this app and
// expires in seconds; it reads with GET or HEAD only, carries no customer
// credential, and still meets every gate the app enforces itself. Without it
// a protected app's canary answered no probe and rolled out on no evidence
// (ADR-847 amendment 2).
func routeProbePassesPlatformAuth(r *http.Request) bool {
	return r != nil && isRouteProbe(r.Context()) && (r.Method == http.MethodGet || r.Method == http.MethodHead)
}

// authorizedRouteProbe validates and strips the probe headers. Headers that
// fail validation are stripped too, so they never reach the customer app.
// present reports whether any probe header was sent: the handler refuses an
// unauthorized probe instead of serving it as customer traffic, so a probe
// that races its challenge delivery never reaches telemetry or usage.
func (h *Handler) authorizedRouteProbe(r *http.Request, app App) (deploymentID, token string, ok, present bool) {
	deploymentID = strings.TrimSpace(r.Header.Get(routeprobe.DeploymentHeader))
	token = strings.TrimSpace(r.Header.Get(routeprobe.TokenHeader))
	present = r.Header.Get(routeprobe.DeploymentHeader) != "" || r.Header.Get(routeprobe.TokenHeader) != ""
	r.Header.Del(routeprobe.DeploymentHeader)
	r.Header.Del(routeprobe.TokenHeader)
	if h == nil || h.backend == nil || deploymentID == "" || token == "" {
		return "", "", false, present
	}
	validator, valid := h.backend.(routeProbeValidator)
	if !valid || !validator.ValidateRouteProbe(app.ID, deploymentID, token) {
		return "", "", false, present
	}
	return deploymentID, token, true, present
}

// AuthorizeRouteProbe installs a short-lived probe challenge delivered over
// the private notification channel. Probe tokens live in their own map so a
// probe token can never authorize the hosting smoke bypass.
type routeProbeChallenge struct {
	token          string
	expiresAt      time.Time
	scope          string
	unbilled       bool
	comparisonPath string
}

func (b *PGBackend) AuthorizeRouteProbe(appID, deploymentID, token string, expiresAt time.Time) {
	b.authorizeRouteProbe(appID, deploymentID, routeProbeChallenge{token: token, expiresAt: expiresAt})
}

// AuthorizeComparisonRouteProbe binds evidence capture to the original GET.
func (b *PGBackend) AuthorizeComparisonRouteProbe(appID, deploymentID, token, path string, expiresAt time.Time) {
	if !api.ValidPreviewReviewPath(path) {
		return
	}
	route, err := url.Parse(path)
	if err != nil {
		return
	}
	b.authorizeRouteProbe(appID, deploymentID, routeProbeChallenge{
		token: token, expiresAt: expiresAt, scope: api.DefaultEnvScope, comparisonPath: route.EscapedPath(),
	})
}

// AuthorizeUnbilledRouteProbe installs a protection-baseline health probe
// challenge: a wake the probe alone causes is not billed
// (ADR-20261116120000 §3).
func (b *PGBackend) AuthorizeUnbilledRouteProbe(appID, deploymentID, token string, expiresAt time.Time) {
	b.authorizeRouteProbe(appID, deploymentID, routeProbeChallenge{token: token, expiresAt: expiresAt, unbilled: true})
}

// RouteProbeUnbilled reports whether an authenticated live challenge was
// issued as an unbilled health probe.
func (b *PGBackend) RouteProbeUnbilled(appID, deploymentID, token string) bool {
	return b.routeProbeOptions(appID, deploymentID, token).unbilled
}

func (b *PGBackend) RouteProbeComparisonPath(appID, deploymentID, token string) string {
	return b.routeProbeOptions(appID, deploymentID, token).comparisonPath
}

func (b *PGBackend) routeProbeOptions(appID, deploymentID, token string) routeProbeChallenge {
	if b == nil || token == "" {
		return routeProbeChallenge{}
	}
	b.probeMu.Lock()
	defer b.probeMu.Unlock()
	for _, c := range b.probeChallenges[smokeChallengeKey(appID, deploymentID)] {
		if c.expiresAt.After(time.Now()) && subtle.ConstantTimeCompare([]byte(c.token), []byte(token)) == 1 {
			return c
		}
	}
	return routeProbeChallenge{}
}

// AuthorizeRouteProbeForScope binds the private challenge to a named release scope.
func (b *PGBackend) AuthorizeRouteProbeForScope(appID, deploymentID, token, scope string, expiresAt time.Time) {
	b.authorizeRouteProbe(appID, deploymentID, routeProbeChallenge{token: token, expiresAt: expiresAt, scope: scope})
}

func (b *PGBackend) authorizeRouteProbe(appID, deploymentID string, challenge routeProbeChallenge) {
	if b == nil || appID == "" || deploymentID == "" || challenge.token == "" || !challenge.expiresAt.After(time.Now()) {
		return
	}
	b.probeMu.Lock()
	defer b.probeMu.Unlock()
	if b.probeChallenges == nil {
		b.probeChallenges = map[string][]routeProbeChallenge{}
	}
	now := time.Now()
	for key, challenges := range b.probeChallenges {
		live := challenges[:0]
		for _, c := range challenges {
			if c.expiresAt.After(now) {
				live = append(live, c)
			}
		}
		if len(live) == 0 {
			delete(b.probeChallenges, key)
		} else {
			b.probeChallenges[key] = live
		}
	}
	key := smokeChallengeKey(appID, deploymentID)
	b.probeChallenges[key] = append(b.probeChallenges[key], challenge)
}

// ValidateRouteProbe authenticates a probe token bound to app and deployment.
func (b *PGBackend) ValidateRouteProbe(appID, deploymentID, token string) bool {
	return deploymentID != servingProbeBucket && b.validateProbeChallenge(appID, deploymentID, token)
}

func (b *PGBackend) validateProbeChallenge(appID, deploymentID, token string) bool {
	if b == nil || token == "" {
		return false
	}
	b.probeMu.Lock()
	defer b.probeMu.Unlock()
	key := smokeChallengeKey(appID, deploymentID)
	now := time.Now()
	matched := 0
	live := b.probeChallenges[key][:0]
	for _, c := range b.probeChallenges[key] {
		if !c.expiresAt.After(now) {
			continue
		}
		live = append(live, c)
		matched |= subtle.ConstantTimeCompare([]byte(c.token), []byte(token))
	}
	if len(live) == 0 {
		delete(b.probeChallenges, key)
	} else {
		b.probeChallenges[key] = live
	}
	return matched == 1
}

// RouteProbeScope returns only the scope bound to an authenticated live challenge.
func (b *PGBackend) RouteProbeScope(appID, deploymentID, token string) string {
	return b.routeProbeOptions(appID, deploymentID, token).scope
}
func (h *Handler) routeProbeScope(app App, deploymentID, token string) string {
	if resolver, ok := h.backend.(interface {
		RouteProbeScope(string, string, string) string
	}); ok {
		if scope := resolver.RouteProbeScope(app.ID, deploymentID, token); scope != "" {
			return scope
		}
	}
	return app.Scope
}
