// Package agentguard holds an agent connection's runaway guardrails
// (ADR-20261213183141): its effective caps, the write rate and the failure
// breaker. apid keeps one Guard; the auth middleware asks it before an
// agent's write and tells it how the write ended.
package agentguard

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Limits are a connection's caps: the plan's defaults and ceilings, the
// connection's own settings, and the values in force.
type Limits struct {
	Sandboxes       int
	RunSandboxes    int
	WritesPerMinute int

	DefaultSandboxes       int
	DefaultRunSandboxes    int
	DefaultWritesPerMinute int

	MaxSandboxes       int
	MaxWritesPerMinute int

	Own state.AgentConnectionLimits
}

// Resolve applies a connection's own settings to the plan's defaults,
// within the ceilings: a stored value above a ceiling the plan lowered since
// is held at the ceiling, and the run cap never exceeds the connection's.
func Resolve(plan api.Plan, own state.AgentConnectionLimits) Limits {
	idx := plan.PlanIndex()
	l := Limits{
		DefaultSandboxes:       api.AgentConnectionSandboxesDefault[idx],
		DefaultRunSandboxes:    api.KeylessRunSandboxesDefault[idx],
		DefaultWritesPerMinute: api.AgentConnectionWritesPerMinuteDefault[idx],
		MaxSandboxes:           api.AgentConnectionSandboxesMax[idx],
		MaxWritesPerMinute:     api.AgentConnectionWritesPerMinuteMax[idx],
		Own:                    own,
	}
	l.Sandboxes = pick(own.Sandboxes, l.DefaultSandboxes, l.MaxSandboxes)
	l.RunSandboxes = min(pick(own.RunSandboxes, l.DefaultRunSandboxes, l.MaxSandboxes), l.Sandboxes)
	l.WritesPerMinute = max(pick(own.WritesPerMinute, l.DefaultWritesPerMinute, l.MaxWritesPerMinute), 1)
	return l
}

func pick(own *int, def, ceiling int) int {
	v := def
	if own != nil {
		v = *own
	}
	return min(max(v, 0), ceiling)
}

// Guard is apid's guardrail state. Its zero value with a Store set works.
type Guard struct {
	Store state.AgentGuardrailStore
	Log   *slog.Logger
	Now   func() time.Time

	mu       sync.Mutex
	limits   map[string]cachedLimits
	pauses   map[string]cachedPause
	buckets  map[string]*bucket
	failures map[string]*failureRun
	sweptAt  time.Time
}

type cachedLimits struct {
	own state.AgentConnectionLimits
	at  time.Time
}

type cachedPause struct {
	pause  state.AgentConnectionPause
	paused bool
	at     time.Time
}

// bucket is a token bucket that holds perMinute tokens and refills at
// perMinute a minute (§3).
type bucket struct {
	tokens    float64
	perMinute int
	at        time.Time
}

// failureRun counts a connection's failed writes in a row (§4).
type failureRun struct {
	count int
	last  time.Time
}

func (g *Guard) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

// Limits returns the connection's caps, read through a short cache.
func (g *Guard) Limits(ctx context.Context, keyID string, plan api.Plan) (Limits, error) {
	now := g.now()
	g.mu.Lock()
	c, ok := g.limits[keyID]
	g.mu.Unlock()
	if ok && now.Sub(c.at) < api.AgentLimitsCacheTTL {
		return Resolve(plan, c.own), nil
	}
	own, _, err := g.Store.AgentConnectionLimits(ctx, keyID)
	if err != nil {
		return Limits{}, err
	}
	g.mu.Lock()
	if g.limits == nil {
		g.limits = map[string]cachedLimits{}
	}
	g.limits[keyID] = cachedLimits{own: own, at: now}
	g.mu.Unlock()
	return Resolve(plan, own), nil
}

// Pause returns the connection's pause, read through a short cache.
func (g *Guard) Pause(ctx context.Context, keyID string) (state.AgentConnectionPause, bool, error) {
	now := g.now()
	g.mu.Lock()
	c, ok := g.pauses[keyID]
	g.mu.Unlock()
	if ok && now.Sub(c.at) < api.AgentLimitsCacheTTL {
		return c.pause, c.paused && c.pause.PausedUntil.After(now), nil
	}
	p, paused, err := g.Store.AgentConnectionPause(ctx, keyID)
	if err != nil {
		return state.AgentConnectionPause{}, false, err
	}
	g.cachePause(keyID, p, paused, now)
	return p, paused, nil
}

func (g *Guard) cachePause(keyID string, p state.AgentConnectionPause, paused bool, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pauses == nil {
		g.pauses = map[string]cachedPause{}
	}
	g.pauses[keyID] = cachedPause{pause: p, paused: paused, at: now}
}

// Forget drops what the guard cached for the connection, after a person
// changed its settings or resumed it.
func (g *Guard) Forget(keyID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.limits, keyID)
	delete(g.pauses, keyID)
	delete(g.buckets, keyID)
	delete(g.failures, keyID)
}

// AdmitWrite decides an agent connection's write before the approval gate
// and the handler: a paused connection, or one past its rate, gets a 429.
// A store error lets the write through: the guardrails limit runaways, they
// are not an outage of their own.
func (g *Guard) AdmitWrite(ctx context.Context, acct state.Account, key state.APIKey) *api.Problem {
	now := g.now()
	if p, paused, err := g.Pause(ctx, key.ID); err != nil {
		g.warn("agent_guard.pause_read", key.ID, err)
	} else if paused {
		return api.ErrAgentPaused(p.Failures, p.PausedUntil, now)
	}
	limits, err := g.Limits(ctx, key.ID, acct.Plan)
	if err != nil {
		g.warn("agent_guard.limits_read", key.ID, err)
		limits = Resolve(acct.Plan, state.AgentConnectionLimits{})
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweepLocked(now)
	if g.buckets == nil {
		g.buckets = map[string]*bucket{}
	}
	b, ok := g.buckets[key.ID]
	if !ok || b.perMinute != limits.WritesPerMinute {
		b = &bucket{tokens: float64(limits.WritesPerMinute), perMinute: limits.WritesPerMinute, at: now}
		g.buckets[key.ID] = b
	}
	rate := float64(b.perMinute) / float64(time.Minute)
	b.tokens = min(float64(b.perMinute), b.tokens+float64(now.Sub(b.at))*rate)
	b.at = now
	if b.tokens < 1 {
		wait := time.Duration((1 - b.tokens) / rate)
		return api.ErrAgentWriteRateLimited(b.perMinute, wait)
	}
	b.tokens--
	return nil
}

// Failed reports whether a write's status counts toward the breaker: a
// 4xx the agent caused, or a 500. 429 is a limit, not a failure. 502, 503
// and 504 are Gregale unavailable or out of capacity: a platform outage must
// not pause every busy agent and email its owner.
func Failed(status int) bool {
	switch {
	case status == http.StatusTooManyRequests:
		return false
	case status >= 400 && status <= 499, status == http.StatusInternalServerError:
		return true
	}
	return false
}

// WriteOutcome is how one agent write ended.
type WriteOutcome struct {
	Account   state.Account
	Key       state.APIKey
	AgentName string
	Method    string
	Path      string
	Status    int
}

// RecordWrite counts the write toward the connection's breaker and trips it
// at AgentFailureBreakerThreshold failures in a row. It returns whether it
// tripped. The trip is stored, so every apid instance refuses the
// connection's writes, and it notifies once per notify cooldown.
func (g *Guard) RecordWrite(ctx context.Context, o WriteOutcome) bool {
	if o.Status == 0 {
		return false
	}
	now := g.now()
	g.mu.Lock()
	if g.failures == nil {
		g.failures = map[string]*failureRun{}
	}
	if !Failed(o.Status) {
		if o.Status != 429 {
			delete(g.failures, o.Key.ID)
		}
		g.mu.Unlock()
		return false
	}
	run, ok := g.failures[o.Key.ID]
	if !ok || now.Sub(run.last) > api.AgentFailureBreakerWindow {
		run = &failureRun{}
		g.failures[o.Key.ID] = run
	}
	run.count++
	run.last = now
	count := run.count
	if count >= api.AgentFailureBreakerThreshold {
		delete(g.failures, o.Key.ID)
	}
	g.mu.Unlock()
	if count < api.AgentFailureBreakerThreshold {
		return false
	}
	g.trip(ctx, o, count, now)
	return true
}

func (g *Guard) trip(ctx context.Context, o WriteOutcome, failures int, now time.Time) {
	pause := state.AgentConnectionPause{
		KeyID: o.Key.ID, AccountID: o.Account.ID, PausedAt: now, PausedUntil: now.Add(api.AgentFailureBreakerCooldown),
		Failures: failures, LastMethod: o.Method, LastPath: o.Path, LastStatus: o.Status,
	}
	// The pause holds on this instance even when the store write fails.
	g.cachePause(o.Key.ID, pause, true, now)
	payload, err := json.Marshal(api.AgentConnectionPausedWebhookPayload{
		KeyID: o.Key.ID, OrgID: o.Key.OrgID, AgentName: o.AgentName, Failures: failures,
		LastMethod: o.Method, LastPath: pause.LastPath, LastStatus: o.Status,
		PausedUntil: pause.PausedUntil.UTC().Format(time.RFC3339),
	})
	if err != nil {
		payload = nil
	}
	notified, err := g.Store.PauseAgentConnection(ctx, pause, state.AgentPauseNotice{
		AgentName: o.AgentName, NotifyCooldown: api.AgentFailureBreakerNotifyCooldown,
		EventID: uuid.NewString(), WebhookPayload: payload,
	})
	if err != nil {
		g.warn("agent_guard.pause_write", o.Key.ID, err)
		return
	}
	if g.Log != nil {
		g.Log.Warn("agent_guard.paused", "key_id", o.Key.ID, "account_id", o.Account.ID, "failures", failures,
			"last_status", o.Status, "paused_until", pause.PausedUntil, "notified", notified)
	}
}

// sweepLocked drops idle buckets and stale failure runs once a minute, so
// the maps hold only connections that wrote recently.
func (g *Guard) sweepLocked(now time.Time) {
	if now.Sub(g.sweptAt) < time.Minute {
		return
	}
	g.sweptAt = now
	for id, b := range g.buckets {
		if now.Sub(b.at) > time.Minute {
			delete(g.buckets, id) // a full bucket is the same as none
		}
	}
	for id, f := range g.failures {
		if now.Sub(f.last) > api.AgentFailureBreakerWindow {
			delete(g.failures, id)
		}
	}
	for id, c := range g.limits {
		if now.Sub(c.at) > api.AgentLimitsCacheTTL {
			delete(g.limits, id)
		}
	}
	for id, c := range g.pauses {
		if now.Sub(c.at) > api.AgentLimitsCacheTTL {
			delete(g.pauses, id)
		}
	}
}

func (g *Guard) warn(msg, keyID string, err error) {
	if g.Log != nil {
		g.Log.Warn(msg, "key_id", keyID, "err", err)
	}
}
