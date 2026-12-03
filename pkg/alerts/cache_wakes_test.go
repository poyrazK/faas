package alerts_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/alerts"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/webhookout"
)

type cacheWakePromQL struct {
	query   string
	at      time.Time
	samples []promql.VectorSample
}

func (p *cacheWakePromQL) QueryScalar(context.Context, string) (float64, error) {
	return 0, errors.New("cache wake alerts require a strict vector read")
}

func (p *cacheWakePromQL) QueryVectorStrictAt(_ context.Context, query string, at time.Time) ([]promql.VectorSample, error) {
	p.query, p.at = query, at
	return p.samples, nil
}

func TestEvaluatorCacheWakeAlertFiresAndResolves(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	base, ident, _ := seedRule(t, store, state.AlertMetricCacheRefreshWakes, state.AlertGte, 3)
	edge, err := store.CreateEdgeRule(ctx, state.CreateEdgeRuleParams{
		AccountID: base.AccountID, AppID: base.AppID, MatchHost: "@app", MatchPath: "/api/pricing",
		Kind: state.EdgeRuleKindCache, Enabled: true, Priority: 100, MatchMethods: []string{"GET"},
		Action: state.EdgeRuleAction{
			Kind: state.EdgeRuleKindCache, Cache: &state.EdgeRuleCacheAction{MaxAgeSeconds: 60},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteAlertRule(ctx, base.ID); err != nil {
		t.Fatal(err)
	}
	base.ID, base.EdgeRuleID, base.WindowSpec = "", edge.ID, state.AlertWindow1h
	base.NotifyResolved = true
	rule, err := store.CreateAlertRule(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	channel, err := store.CreateNotificationChannel(ctx, state.NotificationChannel{
		AccountID: base.AccountID, Name: "Ops", Kind: "email", Email: "ops@example.test",
	}, api.MaxNotificationChannelsPerAccount)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetAlertRuleChannels(ctx, rule.ID, []string{channel.ID}); err != nil {
		t.Fatal(err)
	}
	channels := &recordingChannels{}
	dispatch := &recordingDispatcher{result: webhookout.Result{StatusCode: 200, Attempts: 1}}
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	prom := &cacheWakePromQL{samples: []promql.VectorSample{{Value: 2.6}}}
	eval := alerts.NewEvaluator(alerts.EvaluatorOptions{
		Store: store, PromQL: prom, Dispatcher: dispatch, Channels: channels, Log: discardLog(),
		Identity: func() *age.X25519Identity { return ident }, Now: func() time.Time { return now },
		DashboardBaseURL: "https://gregale.dev",
	})
	run := func() alerts.Stats {
		t.Helper()
		stats, err := eval.RunOnce(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return stats
	}
	if result := run(); result.Fired != 1 || len(channels.sent) != 1 || dispatch.callCount() != 1 {
		t.Fatalf("first evaluation = %+v, channel messages = %d, webhooks = %d", result, len(channels.sent), dispatch.callCount())
	}
	series := fmt.Sprintf(`gateway_response_cache_rule_activity_total{app=%q,rule=%q,outcome="automatic_refresh_wake"}`, base.AppID, edge.ID)
	created := fmt.Sprintf(`gateway_response_cache_rule_activity_created_timestamp_seconds{app=%q,rule=%q}`, base.AppID, edge.ID)
	wantQuery := fmt.Sprintf(`sum((max_over_time(%[1]s[1h]) and ignoring(outcome) (last_over_time(%[2]s[1h]) > %[3]f) unless (resets(%[1]s[1h]) > 0)) or increase(%[1]s[1h]))`,
		series, created, float64(now.Add(-time.Hour).Unix()))
	wantQuery += ` and on() (((min(up{job="gatewayd-internal",gateway_topology!="single-box"}) == 1 and on() (faas_compute_metrics_scrape_coverage:by_job{job="gatewayd-internal"} >= 1))` +
		` or on() (min(up{job="gatewayd-internal",gateway_topology="single-box"}) == 1 unless on() up{job="gatewayd-internal",gateway_topology!="single-box"}))` +
		` unless on() ((up{job="gatewayd-internal"} unless (gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal"} == 1))` +
		` or on() (sum(sum_over_time(up{job="gatewayd-internal"}[1h])) > (sum(sum_over_time(gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal"}[1h])) or on() vector(0)))))`
	if prom.query != wantQuery || !prom.at.Equal(now) {
		t.Fatalf("query = %q at %v", prom.query, prom.at)
	}
	path := "/dashboard/apps/alert-app?tab=Wakes&cacheRule=" + url.QueryEscape(edge.ID)
	msg := channels.sent[0].msg
	if msg.Event != alertchannels.EventFire || msg.Observed != 3 || msg.Window != "1h" ||
		msg.DashboardURL != "https://gregale.dev"+path || len(msg.Notes) == 0 || msg.Notes[0] != "Cache rule /api/pricing · @app" {
		t.Fatalf("notification = %+v", msg)
	}
	payload := dispatch.calls[0].Payload
	if payload["edge_rule_id"] != edge.ID || payload["cache_rule_path"] != "/api/pricing" || payload["dashboard_path"] != path {
		t.Fatalf("webhook payload = %+v", payload)
	}

	prom.samples = nil
	if result := run(); result.SkippedDegraded != 1 || len(channels.sent) != 1 || dispatch.callCount() != 1 {
		t.Fatalf("missing telemetry = %+v, sent = %d, webhooks = %d", result, len(channels.sent), dispatch.callCount())
	}
	prom.samples = []promql.VectorSample{{Value: 5}}
	if result := run(); result.Fired != 0 || len(channels.sent) != 1 || dispatch.callCount() != 1 {
		t.Fatalf("breach within cooldown = %+v, sent = %d, webhooks = %d", result, len(channels.sent), dispatch.callCount())
	}
	prom.samples = []promql.VectorSample{{Value: 1}}
	run()
	if len(channels.sent) != 2 || channels.sent[1].msg.Event != alertchannels.EventResolve || dispatch.callCount() != 2 {
		t.Fatalf("recovery notifications = %+v, webhooks = %d", channels.sent, dispatch.callCount())
	}
}
