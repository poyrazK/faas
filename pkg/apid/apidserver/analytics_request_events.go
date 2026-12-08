package apidserver

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Automatic request events (ADR 20261205221000 §4): an environment that
// turns request events on gets one gregale.request event per request its
// apps served to a verified customer, folded from request telemetry.

// analyticsRequestFoldRows bounds the telemetry rows one pass folds per
// environment; the cursor carries the rest to the next pass.
const analyticsRequestFoldRows = 500

// foldRequestEvents folds each opted-in environment's new request
// telemetry into analytics events and advances its cursor.
func (s *server) foldRequestEvents(ctx context.Context, now time.Time) {
	sources, ok := s.store.(state.AnalyticsSourceStore)
	events, ok2 := s.store.(state.FlagEventStore)
	if !ok || !ok2 {
		return
	}
	folds, err := sources.AnalyticsRequestFolds(ctx)
	if err != nil {
		s.log.WarnContext(ctx, "analytics request events: list environments", "err", err)
		return
	}
	for _, fold := range folds {
		if err := s.foldRequestEventsFor(ctx, sources, events, fold, now); err != nil {
			s.log.WarnContext(ctx, "analytics request events: fold", "err", err, "environment", fold.Scope.EnvironmentID)
		}
	}
}

func (s *server) foldRequestEventsFor(ctx context.Context, sources state.AnalyticsSourceStore, store state.FlagEventStore, fold state.AnalyticsRequestFold, now time.Time) error {
	acct, err := s.store.AccountByID(ctx, fold.Scope.AccountID)
	if err != nil || acct.Status != state.AccountActive || !s.productAnalyticsOn(acct.ID, string(acct.Plan)) {
		return err
	}
	rows, err := sources.RequestTelemetryForAnalytics(ctx, fold, now.Add(-flagExperimentSettle), analyticsRequestFoldRows)
	if err != nil || len(rows) == 0 {
		return err
	}
	_, err = store.IngestFlagEvents(ctx, state.FlagEventIngest{Scope: fold.Scope, Quota: api.Plan(acct.Plan).FlagEventsPerMonth(),
		MaxNames: api.FlagEventNamesMaxPerEnvironment, Events: requestEvents(rows), Now: now, Analytics: true,
		MaxPropertyKeys: api.AnalyticsPropertyKeysMaxPerEnvironment, Source: state.AnalyticsSourceRequest})
	if err != nil {
		return err
	}
	last := rows[len(rows)-1]
	return sources.AdvanceAnalyticsRequestCursor(ctx, fold.Scope.EnvironmentID, last.ReceivedAt, last.ID)
}

// requestEvents turns telemetry rows into gregale.request events: one per
// request, at most api.AnalyticsRequestEventsPerRow per row, the latency as
// the value and the row's flag decisions as the flags.
func requestEvents(rows []state.AnalyticsTelemetryRow) []state.FlagConversionEvent {
	var out []state.FlagConversionEvent
	for _, row := range rows {
		props := map[string]string{"route": row.Route, "method": row.Method, "status": strconv.Itoa(row.Status)}
		flagValues := requestEventFlags(row.FlagEvidence)
		for range min(max(row.Count, 0), api.AnalyticsRequestEventsPerRow) {
			out = append(out, state.FlagConversionEvent{Name: api.AnalyticsRequestEvent, CustomerID: row.CustomerID,
				Value: int64(row.LatencyMS), At: row.ReceivedAt, Properties: props, Flags: flagValues})
		}
	}
	return out
}

// requestEventFlags reads a telemetry row's flag decisions
// ([{"flag":..,"value":..}]); a row it cannot read carries none.
func requestEventFlags(raw []byte) map[string]string {
	var decisions []struct {
		Flag  string          `json:"flag"`
		Value json.RawMessage `json:"value"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &decisions) != nil {
		return nil
	}
	out := map[string]string{}
	for _, d := range decisions {
		if d.Flag == "" || len(d.Value) == 0 {
			continue
		}
		var v string
		if json.Unmarshal(d.Value, &v) != nil {
			v = string(d.Value)
		}
		out[d.Flag] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
