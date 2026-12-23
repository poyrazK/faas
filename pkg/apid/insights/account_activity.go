package insights

import (
	"context"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
)

const accountActivityPageSize = 50

func AccountActivityRange(from, until *time.Time, now time.Time, retentionDays int, coldTier bool) (Range, error) {
	if from == nil || until == nil || !from.Before(*until) {
		return Range{}, invalid("select an activity window with from before until")
	}
	rng, err := ResolveRange(from, until, now, retentionDays, 0)
	if err != nil || !coldTier {
		return rng, err
	}
	hotStart := api.AnalyticsHotStart(now)
	if !rng.Until.After(hotStart) {
		return Range{}, archived("account activity")
	}
	if rng.From.Before(hotStart) {
		rng.From = hotStart
	}
	return rng, nil
}

func AccountActivity(ctx context.Context, store Store, accountID, environmentID, customerID, event, cursor string, r Range) (api.InsightAccountActivityPage, error) {
	customer, err := accountCursor(customerID)
	if err != nil || customer == "" {
		return api.InsightAccountActivityPage{}, invalid("customer must be an account UUID")
	}
	if event != "" && !flags.ValidEventName(event) {
		return api.InsightAccountActivityPage{}, invalid("choose a valid event name")
	}
	beforeAt, beforeID, err := decodeActivityCursor(cursor)
	if err != nil {
		return api.InsightAccountActivityPage{}, err
	}
	activityStore, ok := store.(state.AnalyticsAccountActivityStore)
	if !ok {
		return api.InsightAccountActivityPage{}, errors.New("analytics account activity unavailable")
	}
	rows, err := activityStore.AnalyticsAccountActivityPage(ctx, state.AnalyticsAccountActivityQuery{
		AccountID: accountID, EnvironmentID: environmentID, CustomerID: customer, Event: event,
		From: r.From, Until: r.Until, BeforeAt: beforeAt, BeforeID: beforeID, Limit: accountActivityPageSize + 1,
	})
	if err != nil {
		return api.InsightAccountActivityPage{}, err
	}
	out := api.InsightAccountActivityPage{
		From: r.From, Until: r.Until, Events: make([]api.InsightAccountActivityEvent, 0, min(len(rows), accountActivityPageSize)),
	}
	for _, row := range rows[:min(len(rows), accountActivityPageSize)] {
		out.Events = append(out.Events, api.InsightAccountActivityEvent{
			ID: strconv.FormatInt(row.ID, 10), Event: row.Event, At: row.At, Properties: row.Properties,
		})
	}
	if len(rows) > accountActivityPageSize {
		last := rows[accountActivityPageSize-1]
		out.NextCursor = base64.RawURLEncoding.EncodeToString([]byte(last.At.UTC().Format(time.RFC3339Nano) + "/" + strconv.FormatInt(last.ID, 10)))
	}
	return out, nil
}

func decodeActivityCursor(raw string) (time.Time, int64, error) {
	if raw == "" {
		return time.Time{}, 0, nil
	}
	if len(raw) > 100 {
		return time.Time{}, 0, invalid("cursor must be an account activity cursor")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return time.Time{}, 0, invalid("cursor must be an account activity cursor")
	}
	stamp, rawID, _ := strings.Cut(string(decoded), "/")
	at, timeErr := time.Parse(time.RFC3339Nano, stamp)
	id, idErr := strconv.ParseInt(rawID, 10, 64)
	if timeErr != nil || at.IsZero() || idErr != nil || id <= 0 {
		return time.Time{}, 0, invalid("cursor must be an account activity cursor")
	}
	return at, id, nil
}
