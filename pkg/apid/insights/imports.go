package insights

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
)

var importDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ImportRange checks an import's start request and returns its range
// (ADR-20270101182500 §3).
func ImportRange(req api.StartInsightImportRequest, now time.Time, retentionDays int) (from, until time.Time, err error) {
	if !importDigest.MatchString(req.Fingerprint) || !importDigest.MatchString(req.Settings) {
		return from, until, fmt.Errorf("%w: fingerprint and settings are SHA-256 digests in lowercase hex", ErrInvalid)
	}
	if n := utf8.RuneCountInString(req.Name); n < 1 || n > api.AnalyticsImportNameMax || !utf8.ValidString(req.Name) || strings.ContainsRune(req.Name, 0) {
		return from, until, fmt.Errorf("%w: name is 1 to %d characters", ErrInvalid, api.AnalyticsImportNameMax)
	}
	from, until = api.AnalyticsImportEarliest(now, retentionDays), now.UTC()
	if req.From != nil && req.From.After(from) {
		from = req.From.UTC()
	}
	if req.Until != nil && req.Until.Before(until) {
		until = req.Until.UTC()
	}
	if !from.Before(until) {
		return from, until, fmt.Errorf("%w: nothing in the range can be imported: the plan keeps events since %s", ErrInvalid,
			api.AnalyticsImportEarliest(now, retentionDays).Format(time.RFC3339))
	}
	return from, until, nil
}

// ImportEvents returns a batch's valid events and how many were not. ids maps
// customer references to customers. Events must lie in [from, until).
func ImportEvents(in []api.InsightImportEvent, ids map[string]string, from, until time.Time) (events []state.FlagConversionEvent, invalid int) {
	events = make([]state.FlagConversionEvent, 0, len(in))
	for _, e := range in {
		if !validImportEvent(e) || e.At.Before(from) || !e.At.Before(until) {
			invalid++
			continue
		}
		customer := e.CustomerID
		if customer == "" {
			customer = ids[e.CustomerRef]
		}
		events = append(events, state.FlagConversionEvent{Name: e.Name, CustomerID: customer, Value: e.Value, At: e.At.UTC(),
			Subject: e.Subject, Properties: e.Properties})
	}
	return events, invalid
}

func validImportEvent(e api.InsightImportEvent) bool {
	if !flags.ValidEventName(e.Name) || strings.HasPrefix(e.Name, api.AnalyticsPlatformEventPrefix) ||
		e.Value > api.FlagEventMaxAbsValue || e.Value < -api.FlagEventMaxAbsValue || len(e.Properties) > api.AnalyticsEventMaxProperties {
		return false
	}
	if e.Subject != "" && (len(e.Subject) > api.AnalyticsSubjectMaxBytes || !flags.ValidSubjectID(e.Subject)) {
		return false
	}
	for k, v := range e.Properties {
		if !ValidPropertyKey(k) || !ValidPropertyValue(v) {
			return false
		}
	}
	return true
}

// ValidPropertyValue: a NUL character would fail the whole batch in Postgres.
func ValidPropertyValue(v string) bool {
	return len(v) <= api.AnalyticsPropertyValueMaxBytes && utf8.ValidString(v) && !strings.ContainsRune(v, 0)
}
