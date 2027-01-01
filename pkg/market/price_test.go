package market_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/market"
)

func TestPriceValidate(t *testing.T) {
	for name, tc := range map[string]struct {
		kind  string
		price market.Price
		ok    bool
	}{
		"per call":                 {market.KindRoute, market.Price{Model: "call", Millicents: 2000}, true},
		"free":                     {market.KindRoute, market.Price{Model: "call"}, true},
		"per unit":                 {market.KindRoute, market.Price{Model: "unit", Millicents: 50, Unit: "pages", MaxUnitsPerCall: 500}, true},
		"tools":                    {market.KindMCP, market.Price{Model: "call", Tools: map[string]int64{"search": 10}}, true},
		"no model":                 {market.KindRoute, market.Price{Millicents: 1}, false},
		"negative":                 {market.KindRoute, market.Price{Model: "call", Millicents: -1}, false},
		"unit on a call price":     {market.KindRoute, market.Price{Model: "call", Unit: "pages"}, false},
		"no maximum":               {market.KindRoute, market.Price{Model: "unit", Millicents: 1, Unit: "pages"}, false},
		"bad unit name":            {market.KindRoute, market.Price{Model: "unit", Millicents: 1, Unit: "Pages", MaxUnitsPerCall: 1}, false},
		"tools on a route":         {market.KindRoute, market.Price{Model: "call", Tools: map[string]int64{"a": 1}}, false},
		"tools per unit":           {market.KindMCP, market.Price{Model: "unit", Unit: "x", MaxUnitsPerCall: 1, Tools: map[string]int64{"a": 1}}, false},
		"negative tool":            {market.KindMCP, market.Price{Model: "call", Tools: map[string]int64{"a": -1}}, false},
		"call over the maximum":    {market.KindRoute, market.Price{Model: "call", Millicents: api.MarketMaxCallMillicents + 1}, false},
		"units over the maximum":   {market.KindRoute, market.Price{Model: "unit", Unit: "x", Millicents: api.MarketMaxCallMillicents, MaxUnitsPerCall: 2}, false},
		"a product that overflows": {market.KindRoute, market.Price{Model: "unit", Unit: "x", Millicents: math.MaxInt64 / 2, MaxUnitsPerCall: api.MarketMaxUnitsPerCall}, false},
	} {
		t.Run(name, func(t *testing.T) {
			err := tc.price.Validate(tc.kind)
			if (err == nil) != tc.ok || (err != nil && !errors.Is(err, market.ErrPrice)) {
				t.Fatalf("Validate = %v, want ok %t", err, tc.ok)
			}
		})
	}
}

func TestCharge(t *testing.T) {
	call := market.Price{Model: "call", Millicents: 2000, Tools: map[string]int64{"deep": 9000}}
	unit := market.Price{Model: "unit", Millicents: 50, Unit: "pages", MaxUnitsPerCall: 100}
	for name, tc := range map[string]struct {
		price         market.Price
		outcome       market.Outcome
		tool          string
		reported      int64
		metered       bool
		amount, units int64
	}{
		"call":                    {call, market.Succeeded, "", 0, false, 2000, 1},
		"tool with its own price": {call, market.Succeeded, "deep", 0, false, 9000, 1},
		"failed call":             {call, market.Failed, "", 0, false, 0, 0},
		"platform failure":        {call, market.Platform, "", 0, false, 0, 0},
		"left during a call":      {call, market.Disconnected, "", 0, false, 2000, 1},
		"units":                   {unit, market.Succeeded, "", 7, true, 350, 7},
		"units past the maximum":  {unit, market.Succeeded, "", 101, true, 5000, 100},
		"negative units":          {unit, market.Succeeded, "", -3, true, 0, 0},
		"no units reported":       {unit, market.Succeeded, "", 0, false, 0, 0},
		"units of a failed call":  {unit, market.Failed, "", 7, true, 0, 0},
		"left before the units":   {unit, market.Disconnected, "", 0, false, 50, 1},
		"left after the units":    {unit, market.Disconnected, "", 3, true, 150, 3},
	} {
		t.Run(name, func(t *testing.T) {
			amount, units := tc.price.Charge(tc.outcome, tc.tool, tc.reported, tc.metered)
			if amount != tc.amount || units != tc.units {
				t.Fatalf("Charge = %d for %d units, want %d for %d", amount, units, tc.amount, tc.units)
			}
			if amount > tc.price.Most(tc.tool) {
				t.Fatalf("charge %d passes the reserved %d", amount, tc.price.Most(tc.tool))
			}
		})
	}
}

func TestFee(t *testing.T) {
	for _, tc := range []struct{ amount, bps, want int64 }{
		{2000, 1500, 300}, {1, 1500, 0}, {7, 1500, 1}, {2000, 0, 0}, {2000, 10_000, 2000},
		{math.MaxInt64, 10_000, math.MaxInt64},
	} {
		if got := market.Fee(tc.amount, tc.bps); got != tc.want {
			t.Errorf("Fee(%d, %d) = %d, want %d", tc.amount, tc.bps, got, tc.want)
		}
	}
}

func TestPriceRisesWaitForExistingBuyers(t *testing.T) {
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	base := market.Price{Model: "call", Millicents: 100, Tools: map[string]int64{"a": 10}}
	unit := market.Price{Model: "unit", Unit: "pages", Millicents: 10, MaxUnitsPerCall: 10}
	for name, tc := range map[string]struct {
		from, to market.Price
		waits    bool
	}{
		"same":                       {base, base, false},
		"cut":                        {base, market.Price{Model: "call", Millicents: 90, Tools: map[string]int64{"a": 10}}, false},
		"rise":                       {base, market.Price{Model: "call", Millicents: 101, Tools: map[string]int64{"a": 10}}, true},
		"tool rise":                  {base, market.Price{Model: "call", Millicents: 100, Tools: map[string]int64{"a": 11}}, true},
		"cheap tool loses its price": {base, market.Price{Model: "call", Millicents: 100}, true},
		"new tool above the base":    {base, market.Price{Model: "call", Millicents: 100, Tools: map[string]int64{"a": 10, "b": 101}}, true},
		"new tool below the base":    {base, market.Price{Model: "call", Millicents: 100, Tools: map[string]int64{"a": 10, "b": 5}}, false},
		"another model":              {base, unit, true},
		"another unit":               {unit, market.Price{Model: "unit", Unit: "words", Millicents: 1, MaxUnitsPerCall: 1}, true},
		"more units in one call":     {unit, market.Price{Model: "unit", Unit: "pages", Millicents: 10, MaxUnitsPerCall: 11}, true},
		"fewer units in one call":    {unit, market.Price{Model: "unit", Unit: "pages", Millicents: 10, MaxUnitsPerCall: 9}, false},
	} {
		t.Run(name, func(t *testing.T) {
			want := now
			if tc.waits {
				want = now.Add(api.MarketPriceRiseNotice)
			}
			if got := tc.from.ExistingFrom(tc.to, now); !got.Equal(want) {
				t.Fatalf("existing buyers pay from %s, want %s", got, want)
			}
		})
	}
}
