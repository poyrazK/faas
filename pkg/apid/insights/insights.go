// Package insights answers product analytics queries — event series,
// funnels, retention and requests by flag value — from the bounded
// primitives of state.AnalyticsStore (ADR 20261117084505 §3).
package insights

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
)

// Store is the analytics store the queries read.
type Store = state.AnalyticsStore

// ErrInvalid wraps every validation error; its message is safe to show.
var ErrInvalid = errors.New("invalid insights query")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// ErrArchived marks a query that reaches before the hot window (ADR
// 20261208165344) in a shape day summaries cannot answer; its message is
// safe to show.
var ErrArchived = errors.New("analytics range archived")

func archived(what string) error {
	return fmt.Errorf("%w: %s reads the last %d days of raw events; older days are archived. "+
		"Narrow from, or download them with gregale insight export", ErrArchived, what, api.AnalyticsHotDays)
}

// RequireHot refuses a range that starts before the hot window, for
// queries that read raw events only (funnels, retention).
func RequireHot(r Range, now time.Time, what string) error {
	if r.From.Before(api.AnalyticsHotStart(now)) {
		return archived(what)
	}
	return nil
}

// Archive reads the cold tier's day summaries.
type Archive interface {
	AnalyticsArchiveDays(ctx context.Context, environmentID string, from, until, archivedBefore time.Time) ([]state.AnalyticsArchivedDay, error)
	AnalyticsDailySeries(ctx context.Context, environmentID, name string, from, until time.Time) ([]state.AnalyticsDailyRow, error)
}

var propertyKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// ValidPropertyKey reports whether key names an event property.
func ValidPropertyKey(key string) bool { return propertyKeyPattern.MatchString(key) }

// Breakdown is a parsed "flag:KEY", "property:KEY" or "profile:KEY". The
// last two take "/N", which groups values by their first N path segments.
type Breakdown struct {
	Kind, Key string
	Depth     int
}

// breakdownProfile breaks down by the current profile of the unit's user
// (ADR-20261220100138 §4).
const breakdownProfile = "profile"

// ParseBreakdown parses a breakdown spec; empty is no breakdown.
func ParseBreakdown(spec string) (Breakdown, error) {
	if spec == "" {
		return Breakdown{}, nil
	}
	kind, key, ok := strings.Cut(spec, ":")
	if ok && kind == "flag" && flags.ValidKey(key) {
		return Breakdown{Kind: kind, Key: key}, nil
	}
	key, segments, grouped := strings.Cut(key, "/")
	depth := 0
	if grouped {
		var err error
		if depth, err = strconv.Atoi(segments); err != nil || depth < 1 || depth > api.AnalyticsBreakdownMaxDepth {
			return Breakdown{}, invalid("by %s:KEY/N groups values by their first 1 to %d path segments", kind, api.AnalyticsBreakdownMaxDepth)
		}
	}
	if ok && (kind == "property" || kind == breakdownProfile) && ValidPropertyKey(key) {
		return Breakdown{Kind: kind, Key: key, Depth: depth}, nil
	}
	return Breakdown{}, invalid("by is flag:KEY, property:KEY or profile:KEY")
}

// ParseUnitBreakdown parses a breakdown for a query that counts unit. Only
// subject queries break down by profile: profiles belong to users.
func ParseUnitBreakdown(spec, unit string) (Breakdown, error) {
	by, err := ParseBreakdown(spec)
	if err == nil && by.Kind == breakdownProfile && unit != state.AnalyticsUnitSubject {
		return Breakdown{}, invalid("by profile:%s needs unit subject", by.Key)
	}
	return by, err
}

// Unit validates a unit kind; empty is customer.
func Unit(unit string) (string, error) {
	switch unit {
	case "", state.AnalyticsUnitCustomer:
		return state.AnalyticsUnitCustomer, nil
	case state.AnalyticsUnitSubject:
		return unit, nil
	}
	return "", invalid("unit is customer or subject")
}

// Range bounds a query's [from, until) to the retention and to
// AnalyticsQueryMaxDays; unset bounds default to the last defaultDays days.
type Range struct{ From, Until time.Time }

// ResolveRange checks a requested range against now and a retention.
func ResolveRange(from, until *time.Time, now time.Time, retentionDays, defaultDays int) (Range, error) {
	if retentionDays <= 0 {
		return Range{}, invalid("the plan keeps no events for this query")
	}
	r := Range{Until: now.UTC()}
	if until != nil {
		r.Until = until.UTC()
	}
	if r.Until.After(now) {
		r.Until = now.UTC()
	}
	r.From = r.Until.AddDate(0, 0, -min(defaultDays, retentionDays))
	if from != nil {
		r.From = from.UTC()
	}
	oldest := now.UTC().AddDate(0, 0, -retentionDays)
	if r.From.Before(oldest) {
		r.From = oldest
	}
	switch {
	case !r.From.Before(r.Until):
		return Range{}, invalid("from must be before until")
	case r.Until.Sub(r.From) > time.Duration(api.AnalyticsQueryMaxDays)*24*time.Hour:
		return Range{}, invalid("a query covers at most %d days", api.AnalyticsQueryMaxDays)
	}
	return r, nil
}

// validUnitStep is validStep for a query that counts unit. A subject query
// also filters by its users' profiles: a where key "profile.<key>" keeps
// users whose current profile holds the value (ADR-20261220100138 §4).
func validUnitStep(s api.InsightStepRequest, unit string) error {
	event := api.InsightStepRequest{Event: s.Event, Where: make(map[string]string, len(s.Where))}
	for k, v := range s.Where {
		key, profile := strings.CutPrefix(k, state.AnalyticsProfilePrefix)
		switch {
		case !profile:
			event.Where[k] = v
		case unit != state.AnalyticsUnitSubject:
			return invalid("where.%s needs unit subject", k)
		case !ValidPropertyKey(key) || !ValidProfileValue(v):
			return invalid("where.%s is not a profile key with a UTF-8 value of at most %d bytes without NUL", k, api.AnalyticsPropertyValueMaxBytes)
		}
	}
	if len(s.Where) > api.AnalyticsEventMaxProperties {
		return invalid("where holds at most %d properties", api.AnalyticsEventMaxProperties)
	}
	return validStep(event)
}

func validStep(s api.InsightStepRequest) error {
	if !flags.ValidEventName(s.Event) {
		return invalid("event %q is not an event name (^[a-z][a-z0-9_.-]{0,63}$)", s.Event)
	}
	if len(s.Where) > api.AnalyticsEventMaxProperties {
		return invalid("where holds at most %d properties", api.AnalyticsEventMaxProperties)
	}
	for k, v := range s.Where {
		if !ValidPropertyKey(k) || len(v) > api.AnalyticsPropertyValueMaxBytes {
			return invalid("where.%s is not a property key with a value of at most %d bytes", k, api.AnalyticsPropertyValueMaxBytes)
		}
	}
	return nil
}

// topValues orders breakdown values by weight and keeps the first
// AnalyticsMaxBreakdownValues; the rest map to InsightsOther.
func topValues(weight map[string]int64) map[string]string {
	values := make([]string, 0, len(weight))
	for v := range weight {
		values = append(values, v)
	}
	slices.SortFunc(values, func(a, b string) int {
		if weight[a] != weight[b] {
			if weight[a] > weight[b] {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	out := make(map[string]string, len(values))
	for i, v := range values {
		if i < api.AnalyticsMaxBreakdownValues {
			out[v] = v
		} else {
			out[v] = api.InsightsOther
		}
	}
	return out
}

// unitBreakdowns returns each entry's breakdown value: the property or flag
// of its anchor event, or for a flag the unit's earliest event in the range
// that carries it, else InsightsNone.
func unitBreakdowns(ctx context.Context, store Store, env, unit string, by Breakdown, entries []state.AnalyticsEntry, r Range) (map[string]string, error) {
	out := make(map[string]string, len(entries))
	if by.Kind == "" {
		for _, e := range entries {
			out[e.Unit.Key()] = ""
		}
		return out, nil
	}
	var missing []state.AnalyticsUnitRef
	key := by.Key
	if by.Kind == breakdownProfile {
		// A subject entry carries its user's profile under prefixed keys.
		key = state.AnalyticsProfilePrefix + by.Key
	}
	for _, e := range entries {
		src := e.Properties
		if by.Kind == "flag" {
			src = e.Flags
		}
		if v, ok := src[key]; ok {
			out[e.Unit.Key()] = state.AnalyticsValueGroup(v, by.Depth)
			continue
		}
		out[e.Unit.Key()] = api.InsightsNone
		if by.Kind == "flag" {
			missing = append(missing, e.Unit)
		}
	}
	if len(missing) == 0 {
		return out, nil
	}
	found, err := store.AnalyticsUnitFlags(ctx, env, unit, by.Key, missing, r.From, r.Until)
	if err != nil {
		return nil, err
	}
	for k, v := range found {
		out[k] = v
	}
	return out, nil
}

func byString(by Breakdown) string {
	if by.Kind == "" {
		return ""
	}
	if by.Depth > 0 {
		return fmt.Sprintf("%s:%s/%d", by.Kind, by.Key, by.Depth)
	}
	return by.Kind + ":" + by.Key
}

// SeriesQuery is an event series request.
type SeriesQuery struct {
	EnvironmentID     string
	Event             string
	Where             map[string]string
	Interval          string
	Align             string // Calendar alignment is optional for day and hour buckets.
	Unit              string
	By                string
	IncludeProperties bool
	Property          string
	PropertyValues    []string
	Cohort            string
	Range             Range
	// Now places the hot window; Archive answers archived days before it.
	// A nil Archive reads raw events only.
	Now     time.Time
	Archive Archive
}

// Series returns an event's counts per day, hour or UTC week. A daily range
// that starts before the hot window is day-aligned, takes no breakdown or filter,
// and reads archived days from their summaries.
func Series(ctx context.Context, store Store, q SeriesQuery) (api.InsightEventSeries, error) {
	unit, err := Unit(q.Unit)
	if err != nil {
		return api.InsightEventSeries{}, err
	}
	if err := validUnitStep(api.InsightStepRequest{Event: q.Event, Where: q.Where}, unit); err != nil {
		return api.InsightEventSeries{}, err
	}
	if q.Cohort != "" && unit != state.AnalyticsUnitCustomer {
		return api.InsightEventSeries{}, invalid("trend cohorts require account units")
	}
	by, err := ParseUnitBreakdown(q.By, unit)
	if err != nil {
		return api.InsightEventSeries{}, err
	}
	if q.Align != "" && q.Align != "calendar" {
		return api.InsightEventSeries{}, invalid("align is calendar")
	}
	if err := validSeriesProperty(q.Property, q.PropertyValues, by.Kind); err != nil {
		return api.InsightEventSeries{}, err
	}
	bucket := 24 * time.Hour
	switch q.Interval {
	case "", "day":
		q.Interval = "day"
	case "hour":
		bucket = time.Hour
		if q.Range.Until.Sub(q.Range.From) > 7*24*time.Hour {
			return api.InsightEventSeries{}, invalid("an hourly series covers at most 7 days")
		}
	case "week":
		bucket = 7 * 24 * time.Hour
	default:
		return api.InsightEventSeries{}, invalid("interval is day, hour or week")
	}
	cold := !q.Now.IsZero() && q.Range.From.Before(api.AnalyticsHotStart(q.Now))
	if cold {
		if q.Cohort != "" {
			return api.InsightEventSeries{}, archived("an event trend filtered by a live cohort")
		}
		if q.Property != "" {
			return api.InsightEventSeries{}, archived("a property breakdown")
		}
		if q.Interval == "week" {
			// Daily archive counts cannot identify accounts that returned
			// on multiple days of the same week.
			return api.InsightEventSeries{}, archived("a weekly series")
		}
		if q.Interval != "day" || by.Kind != "" || len(q.Where) > 0 {
			return api.InsightEventSeries{}, archived("an hourly, filtered or broken-down series")
		}
		// Round up to a whole day, so the range never reaches past the
		// retention and query bounds ResolveRange applied.
		if day := state.AnalyticsDay(q.Range.From); !day.Equal(q.Range.From) {
			q.Range.From = day.AddDate(0, 0, 1)
		}
		if !q.Range.From.Before(q.Range.Until) {
			return api.InsightEventSeries{}, invalid("a series before the last %d days covers whole UTC days", api.AnalyticsHotDays)
		}
	}
	origin := q.Range.From
	switch {
	case q.Interval == "week":
		origin = periodStart(q.Range.From, true)
	case q.Align == "calendar":
		origin = origin.UTC().Truncate(bucket)
	}
	query := state.AnalyticsSeriesQuery{
		AnalyticsMatch: state.AnalyticsMatch{EnvironmentID: q.EnvironmentID, Name: q.Event, From: q.Range.From, Until: q.Range.Until, Properties: q.Where},
		Bucket:         bucket, Origin: origin, ByKind: by.Kind, ByKey: by.Key, ByDepth: by.Depth, Unit: unit,
	}
	out := api.InsightEventSeries{Event: q.Event, Unit: unit, Interval: q.Interval, By: byString(by), From: q.Range.From, Until: q.Range.Until,
		Points: []api.InsightEventPoint{}}
	cohort, err := liveAnalyticsCohort(ctx, store, q.EnvironmentID, q.Cohort)
	if err != nil {
		return api.InsightEventSeries{}, err
	}
	if cohort != nil {
		query.LiveCohortID = cohort.ID
		out.Cohort = liveAnalyticsCohortInfo(cohort)
	}
	if q.Property != "" || q.IncludeProperties && !cold {
		properties, ok := store.(state.AnalyticsPropertySeriesStore)
		if !ok {
			return api.InsightEventSeries{}, errors.New("analytics event properties unavailable")
		}
		if q.IncludeProperties {
			out.PropertyKeys, err = properties.AnalyticsEventPropertyKeys(ctx, query)
			if err != nil {
				return api.InsightEventSeries{}, err
			}
		}
		if q.Property != "" {
			rows, err := properties.AnalyticsEventPropertySeries(ctx, query, q.Property, q.PropertyValues, api.AnalyticsMaxBreakdownValues)
			if err != nil {
				return api.InsightEventSeries{}, err
			}
			addPropertySeries(&out, rows)
			return out, checkLiveAnalyticsCohort(ctx, store, cohort)
		}
	}
	rows, err := store.AnalyticsEventSeries(ctx, query)
	if err != nil {
		return api.InsightEventSeries{}, err
	}
	if cold && q.Archive != nil {
		if rows, err = withArchivedDays(ctx, q.Archive, q, unit, rows); err != nil {
			return api.InsightEventSeries{}, err
		}
	}
	weight := map[string]int64{}
	for _, r := range rows {
		weight[r.Breakdown] += r.Events
	}
	top := topValues(weight)
	type key struct {
		start     time.Time
		breakdown string
	}
	merged := map[key]*api.InsightEventPoint{}
	var order []key
	for _, r := range rows {
		k := key{r.BucketStart, top[r.Breakdown]}
		p := merged[k]
		if p == nil {
			p = &api.InsightEventPoint{Start: r.BucketStart, Breakdown: k.breakdown}
			merged[k] = p
			order = append(order, k)
		}
		p.Events += r.Events
		p.Units += r.Units
		p.Value += r.ValueSum
	}
	out.Points = make([]api.InsightEventPoint, 0, len(order))
	for _, k := range order {
		out.Points = append(out.Points, *merged[k])
	}
	slices.SortStableFunc(out.Points, func(a, b api.InsightEventPoint) int {
		if c := a.Start.Compare(b.Start); c != 0 {
			return c
		}
		return strings.Compare(a.Breakdown, b.Breakdown)
	})
	return out, checkLiveAnalyticsCohort(ctx, store, cohort)
}

func validSeriesProperty(property string, values []string, by string) error {
	if property != "" && (!ValidPropertyKey(property) || by != "") {
		return invalid("property is a property key and cannot be combined with by")
	}
	if len(values) == 0 {
		return nil
	}
	if property == "" || len(values) > api.AnalyticsTrendMaxValues {
		return invalid("select up to %d values for a property", api.AnalyticsTrendMaxValues)
	}
	for i, value := range values {
		if len(value) > api.AnalyticsPropertyValueMaxBytes || strings.ContainsRune(value, 0) || slices.Contains(values[:i], value) {
			return invalid("property values must be distinct text values of at most %d bytes", api.AnalyticsPropertyValueMaxBytes)
		}
	}
	return nil
}

func addPropertySeries(out *api.InsightEventSeries, rows []state.AnalyticsPropertySeriesRow) {
	points := map[string][]api.InsightEventPoint{}
	totals := map[string]int64{}
	for _, row := range rows {
		point := api.InsightEventPoint{Start: row.BucketStart, Events: row.Events, Units: row.Units, Value: row.ValueSum}
		if row.Overall {
			out.Points = append(out.Points, point)
			continue
		}
		points[row.Breakdown] = append(points[row.Breakdown], point)
		totals[row.Breakdown] += row.Events
	}
	for value, series := range points {
		out.PropertySeries = append(out.PropertySeries, api.InsightEventPropertySeries{Value: value, Points: series})
	}
	slices.SortFunc(out.PropertySeries, func(a, b api.InsightEventPropertySeries) int {
		if order := cmp.Compare(totals[b.Value], totals[a.Value]); order != 0 {
			return order
		}
		return strings.Compare(a.Value, b.Value)
	})
}

// withArchivedDays replaces the raw rows of archived days, which may still
// be part-deleted, with the days' summaries.
func withArchivedDays(ctx context.Context, archive Archive, q SeriesQuery, unit string, rows []state.AnalyticsSeriesRow) ([]state.AnalyticsSeriesRow, error) {
	// Every done day counts here: summaries never go stale.
	days, err := archive.AnalyticsArchiveDays(ctx, q.EnvironmentID, q.Range.From, q.Range.Until, q.Now.AddDate(1, 0, 0))
	if err != nil || len(days) == 0 {
		return rows, err
	}
	archivedDay := map[time.Time]bool{}
	for _, d := range days {
		archivedDay[d.Day] = true
	}
	out := make([]state.AnalyticsSeriesRow, 0, len(rows)+len(days))
	for _, r := range rows {
		if !archivedDay[state.AnalyticsDay(r.BucketStart)] {
			out = append(out, r)
		}
	}
	summaries, err := archive.AnalyticsDailySeries(ctx, q.EnvironmentID, q.Event, q.Range.From, q.Range.Until)
	if err != nil {
		return nil, err
	}
	for _, d := range summaries {
		row := state.AnalyticsSeriesRow{BucketStart: d.Day, Events: d.Events, Units: d.Customers, ValueSum: d.Values}
		if unit == state.AnalyticsUnitSubject {
			// A subject series counts only events that carry a subject,
			// as the raw query does.
			row.Events, row.Units, row.ValueSum = d.SubjectEvents, d.Subjects, d.SubjectValues
		}
		out = append(out, row)
	}
	return out, nil
}
