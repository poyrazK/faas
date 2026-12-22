package customers_test

import (
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/customers"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestHealthEvents(t *testing.T) {
	now := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
	today := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	yesterday := today.AddDate(0, 0, -1)
	stored := func(score int, band string) state.PlatformTenantHealth {
		return state.PlatformTenantHealth{Owner: api.CustomerHealth{Score: score, Band: band}}
	}
	day := func(d time.Time, score int) state.PlatformTenantHealthDay {
		return state.PlatformTenantHealthDay{Day: d, Score: score, Band: api.CustomerHealthBand(score)}
	}
	usageDown := api.CustomerHealth{Score: 60, Band: api.CustomerHealthAtRisk,
		Reasons: []api.CustomerHealthReason{{Code: api.CustomerHealthReasonUsageDown, Points: 40}}}
	for _, tc := range []struct {
		name           string
		prev           state.PlatformTenantHealth
		days           []state.PlatformTenantHealthDay
		owner          api.CustomerHealth
		types          []string
		bandDay, dropD bool
		published      string // the band to store; "" keeps the stored one
	}{
		{name: "same band, small move", prev: stored(80, api.CustomerHealthHealthy),
			owner: api.CustomerHealth{Score: 75, Band: api.CustomerHealthHealthy}},
		{name: "band changes and drops", prev: stored(100, api.CustomerHealthHealthy), owner: usageDown,
			types: []string{api.CustomerEventHealthBandChanged, api.CustomerEventHealthDropped}, bandDay: true, dropD: true,
			published: api.CustomerHealthAtRisk},
		{name: "band changed already today", owner: usageDown,
			prev: func() state.PlatformTenantHealth {
				h := stored(75, api.CustomerHealthHealthy)
				h.BandEventDay = &today
				return h
			}()},
		{name: "band changed yesterday publishes again", owner: usageDown,
			prev: func() state.PlatformTenantHealth {
				h := stored(75, api.CustomerHealthHealthy)
				h.BandEventDay = &yesterday
				return h
			}(),
			types: []string{api.CustomerEventHealthBandChanged}, bandDay: true, published: api.CustomerHealthAtRisk},
		{name: "a change held back yesterday publishes today", owner: usageDown,
			prev: func() state.PlatformTenantHealth {
				h := stored(60, api.CustomerHealthAtRisk)
				h.PublishedBand, h.BandEventDay = api.CustomerHealthHealthy, &yesterday
				return h
			}(),
			types: []string{api.CustomerEventHealthBandChanged}, bandDay: true, published: api.CustomerHealthAtRisk},
		{name: "back to the published band is quiet", owner: usageDown,
			prev: func() state.PlatformTenantHealth {
				h := stored(45, api.CustomerHealthCritical)
				h.PublishedBand, h.BandEventDay = api.CustomerHealthAtRisk, &yesterday
				return h
			}()},
		{name: "from unknown publishes no band change", prev: stored(100, api.CustomerHealthUnknown), owner: usageDown,
			published: api.CustomerHealthAtRisk},
		{name: "to unknown publishes nothing", prev: stored(30, api.CustomerHealthCritical),
			owner: api.CustomerHealth{Score: 100, Band: api.CustomerHealthUnknown}},
		{name: "drop against the week's high", prev: stored(65, api.CustomerHealthAtRisk),
			days:  []state.PlatformTenantHealthDay{day(today.AddDate(0, 0, -3), 85), day(yesterday, 65)},
			owner: usageDown, types: []string{api.CustomerEventHealthDropped}, dropD: true},
		{name: "a high older than the window is ignored", prev: stored(65, api.CustomerHealthAtRisk),
			days:  []state.PlatformTenantHealthDay{day(today.AddDate(0, 0, -9), 100)},
			owner: usageDown},
		{name: "drop already today", owner: usageDown,
			prev: func() state.PlatformTenantHealth {
				h := stored(65, api.CustomerHealthAtRisk)
				h.DropEventDay = &today
				return h
			}(),
			days: []state.PlatformTenantHealthDay{day(yesterday, 95)}},
		{name: "a drop publishes once", owner: usageDown,
			prev: func() state.PlatformTenantHealth {
				h := stored(60, api.CustomerHealthAtRisk)
				h.DropEventDay = &yesterday
				return h
			}(),
			days: []state.PlatformTenantHealthDay{day(today.AddDate(0, 0, -3), 95), day(yesterday, 60)}},
		{name: "a new fall after a drop publishes", owner: api.CustomerHealth{Score: 35, Band: api.CustomerHealthCritical},
			prev: func() state.PlatformTenantHealth {
				h := stored(60, api.CustomerHealthAtRisk)
				h.PublishedBand, h.BandEventDay, h.DropEventDay = api.CustomerHealthCritical, &yesterday, &yesterday
				return h
			}(),
			days:  []state.PlatformTenantHealthDay{day(today.AddDate(0, 0, -3), 95), day(yesterday, 60)},
			types: []string{api.CustomerEventHealthDropped}, dropD: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := customers.HealthEvents(tc.prev, tc.days, state.PlatformTenantHealth{TenantID: "tenant-1", Owner: tc.owner, ComputedAt: now})
			events, bandDay, dropDay := h.Events, h.BandEventDay, h.DropEventDay
			if h.PublishedBand != tc.published {
				t.Fatalf("published band = %q, want %q", h.PublishedBand, tc.published)
			}
			if len(events) != len(tc.types) {
				t.Fatalf("events = %+v, want types %v", events, tc.types)
			}
			for i, e := range events {
				if e.Type != tc.types[i] {
					t.Fatalf("event %d = %s, want %s", i, e.Type, tc.types[i])
				}
			}
			if (bandDay != nil) != tc.bandDay || (dropDay != nil) != tc.dropD {
				t.Fatalf("band day %v, drop day %v; want %v, %v", bandDay, dropDay, tc.bandDay, tc.dropD)
			}
			if bandDay != nil && !bandDay.Equal(today) || dropDay != nil && !dropDay.Equal(today) {
				t.Fatalf("event days %v %v, want %v", bandDay, dropDay, today)
			}
		})
	}
}

func TestHealthEventsData(t *testing.T) {
	now := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
	owner := api.CustomerHealth{Score: 35, Band: api.CustomerHealthCritical, Reasons: []api.CustomerHealthReason{
		{Code: api.CustomerHealthReasonUsageDown, Points: 40}, {Code: api.CustomerHealthReasonOverdue, Points: 25}}}
	prev := state.PlatformTenantHealth{Owner: api.CustomerHealth{Score: 90, Band: api.CustomerHealthHealthy}}
	events := customers.HealthEvents(prev, nil, state.PlatformTenantHealth{TenantID: "t1", Owner: owner, ComputedAt: now}).Events
	if len(events) != 2 {
		t.Fatalf("events = %+v", events)
	}
	band := events[0].Data.(api.CustomerHealthBandChangedEvent)
	want := api.CustomerHealthBandChangedEvent{TenantID: "t1", Band: api.CustomerHealthCritical, PreviousBand: api.CustomerHealthHealthy,
		Score: 35, Reasons: []string{api.CustomerHealthReasonUsageDown, api.CustomerHealthReasonOverdue}}
	if band.TenantID != want.TenantID || band.Band != want.Band || band.PreviousBand != want.PreviousBand || band.Score != want.Score ||
		len(band.Reasons) != 2 || band.Reasons[1] != api.CustomerHealthReasonOverdue {
		t.Fatalf("band event = %+v, want %+v", band, want)
	}
	drop := events[1].Data.(api.CustomerHealthDroppedEvent)
	if drop.FromScore != 90 || drop.Score != 35 {
		t.Fatalf("drop event = %+v", drop)
	}
}

// adr: 20261220191127 — §2: a pass scores tenants already scored and active
// ones, oldest score first; inactive tenants never scored are dropped before
// the per-pass cap, and a trial with a plan after it is no billing signal.
func TestPickHealthTenants(t *testing.T) {
	now := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
	tenant := func(id string) state.PlatformTenant { return state.PlatformTenant{ID: id} }
	tenants := []state.PlatformTenant{tenant("dormant"), tenant("planned-trial"), tenant("trial"), tenant("busy"),
		tenant("old"), tenant("recent")}
	stored := map[string]state.PlatformTenantHealth{
		"old":    {ComputedAt: now.Add(-3 * time.Hour)},
		"recent": {ComputedAt: now.Add(-time.Hour)},
	}
	signals := state.PlatformTenantHealthSignals{TrialsEnding: map[string]state.PlatformTenantTrialEnding{
		"planned-trial": {EndsAt: now.Add(48 * time.Hour), PlanAfter: true},
		"trial":         {EndsAt: now.Add(48 * time.Hour)},
	}}
	got := customers.PickHealthTenants(tenants, stored, map[string]int64{"busy": 10}, signals)
	want := []string{"trial", "busy", "old", "recent"}
	if !slices.Equal(got, want) {
		t.Fatalf("picked %v, want %v", got, want)
	}
}
