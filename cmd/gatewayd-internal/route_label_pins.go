package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

// routeLabelPinStore is the only control-plane read the pin cache needs.
type routeLabelPinStore interface {
	RouteLabelPins(ctx context.Context, appID, scope string) ([]state.RouteLabelPin, error)
}

// routeLabelPins caches route policy for each app and scope so the handler can
// prioritize budgeted labels in a full route set. The first request and each
// expiry start a background read. Requests keep using the last known pins
// during a refresh or after a failed read.
type routeLabelPins struct {
	store      routeLabelPinStore
	ttl, retry time.Duration
	timeout    time.Duration
	now        func() time.Time
	log        *slog.Logger

	mu      sync.RWMutex
	entries map[routeLabelPinKey]routeLabelPinEntry
	loading map[routeLabelPinKey]bool
	// reads tracks background reads so tests can wait for them.
	reads sync.WaitGroup
}

type routeLabelPinKey struct {
	appID, scope string
}

type routeLabelPinEntry struct {
	labels  map[string]gateway.RouteLabelPin
	expires time.Time
}

func newRouteLabelPins(store routeLabelPinStore, log *slog.Logger) *routeLabelPins {
	return &routeLabelPins{store: store, ttl: time.Minute, retry: 10 * time.Second, timeout: 2 * time.Second,
		now: time.Now, log: log, entries: make(map[routeLabelPinKey]routeLabelPinEntry), loading: make(map[routeLabelPinKey]bool)}
}

func (p *routeLabelPins) RouteLabelPin(ctx context.Context, app gateway.App, label string) gateway.RouteLabelPin {
	if p == nil || p.store == nil || app.ID == "" {
		return gateway.RouteLabelUnpinned
	}
	scope := app.Scope
	if app.PinnedDeploymentScope != "" {
		scope = app.PinnedDeploymentScope
	}
	if scope == "" {
		scope = api.DefaultEnvScope
	}
	// A project hostname can serve a legacy default deployment for Production.
	if scope == api.DefaultEnvScope && app.ProjectID != "" && !app.IsPreview &&
		(app.PinnedDeploymentID == "" || app.PublicEnvironmentID != "") {
		scope = "production"
	}
	key := routeLabelPinKey{appID: app.ID, scope: scope}
	now := p.now()
	p.mu.RLock()
	entry, ok := p.entries[key]
	p.mu.RUnlock()
	if !ok || !now.Before(entry.expires) {
		p.refresh(ctx, key, now)
	}
	return entry.labels[label]
}

// refresh starts one background read for the app and scope unless a read is
// already running or renewed the entry. The read keeps ctx's values but not its
// cancellation, so it outlives the request that started it.
func (p *routeLabelPins) refresh(ctx context.Context, key routeLabelPinKey, now time.Time) {
	p.mu.Lock()
	entry, ok := p.entries[key]
	if p.loading[key] || ok && now.Before(entry.expires) {
		p.mu.Unlock()
		return
	}
	p.loading[key] = true
	p.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	p.reads.Add(1)
	go func() {
		defer p.reads.Done()
		p.load(ctx, key)
	}()
}

func (p *routeLabelPins) load(ctx context.Context, key routeLabelPinKey) {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	labels, err := p.store.RouteLabelPins(ctx, key.appID, key.scope)
	if err != nil && p.log != nil {
		p.log.Warn("gateway: route label pins unavailable", "app_id", key.appID, "scope", key.scope, "err", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.loading, key)
	next := routeLabelPinEntry{labels: p.entries[key].labels, expires: p.now().Add(p.retry)}
	if err == nil {
		next.labels = make(map[string]gateway.RouteLabelPin, len(labels))
		for _, pin := range labels {
			if pin.AppPin {
				next.labels[pin.Label] = gateway.RouteLabelAppPin
			} else {
				next.labels[pin.Label] = gateway.RouteLabelBudgetPin
			}
		}
		next.expires = p.now().Add(p.ttl)
	}
	p.entries[key] = next
}
