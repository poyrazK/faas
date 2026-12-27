// Package market holds the service marketplace's pricing and ledger rules
// (ADR-20261224104108). It does no I/O. Amounts are integer USD millicents:
// 100,000 is $1.00.
package market

import (
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Kinds of listing.
const (
	KindRoute = "route"
	KindMCP   = "mcp"
	KindAgent = "agent"
)

// Pricing models.
const (
	PerCall = "call"
	PerUnit = "unit"
)

// Price is what one listing charges. A revision of it never changes.
type Price struct {
	// Model is PerCall or PerUnit.
	Model string `json:"model"`
	// Millicents is the price of one successful call, or of one unit.
	Millicents int64 `json:"millicents"`
	// Unit names the meter the app reports, and MaxUnitsPerCall bounds what
	// one call can cost. Both belong to PerUnit only.
	Unit            string `json:"unit,omitempty"`
	MaxUnitsPerCall int64  `json:"max_units_per_call,omitempty"`
	// Tools prices single tools of an MCP listing; the others cost
	// Millicents. It belongs to PerCall only.
	Tools map[string]int64 `json:"tools,omitempty"`
}

// ErrPrice marks a price a publisher may not set.
var ErrPrice = errors.New("invalid marketplace price")

func priceError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrPrice, fmt.Sprintf(format, args...))
}

// Validate checks a publisher's price for a listing of kind.
func (p Price) Validate(kind string) error {
	if p.Millicents < 0 {
		return priceError("the price must not be negative")
	}
	switch p.Model {
	case PerCall:
		if p.Unit != "" || p.MaxUnitsPerCall != 0 {
			return priceError("a unit and max_units_per_call need the per-unit model")
		}
	case PerUnit:
		if !meterName(p.Unit) {
			return priceError("name the unit with up to 32 lowercase letters, digits and underscores, starting with a letter")
		}
		if p.MaxUnitsPerCall < 1 || p.MaxUnitsPerCall > api.MarketMaxUnitsPerCall {
			return priceError("max_units_per_call must be between 1 and %d", int64(api.MarketMaxUnitsPerCall))
		}
		if len(p.Tools) > 0 {
			return priceError("tool prices need the per-call model")
		}
	default:
		return priceError("the model must be %q or %q", PerCall, PerUnit)
	}
	if len(p.Tools) > 0 && kind != KindMCP {
		return priceError("tool prices belong to an MCP listing")
	}
	if len(p.Tools) > api.MarketToolsPerListing {
		return priceError("at most %d tools can have their own price", api.MarketToolsPerListing)
	}
	for tool, price := range p.Tools {
		if tool == "" || price < 0 || price > api.MarketMaxCallMillicents {
			return priceError("the price of tool %q must be between 0 and %d millicents", tool, int64(api.MarketMaxCallMillicents))
		}
	}
	// Dividing first keeps the product of two large numbers from wrapping.
	units := max(p.MaxUnitsPerCall, 1)
	if p.Millicents > api.MarketMaxCallMillicents/units {
		return priceError("one call may cost at most %d millicents", int64(api.MarketMaxCallMillicents))
	}
	return nil
}

func meterName(s string) bool {
	if s == "" || len(s) > 32 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for _, c := range []byte(s) {
		if c != '_' && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// Most is the highest price one call can have. It is reserved before the
// call and shown to a buyer before it enables the service. Tool is empty
// except for an MCP call.
func (p Price) Most(tool string) int64 {
	if p.Model == PerUnit {
		return p.Millicents * p.MaxUnitsPerCall
	}
	if price, ok := p.Tools[tool]; ok {
		return price
	}
	return p.Millicents
}

// Highest is the most any call can cost, whichever tool it uses.
func (p Price) Highest() int64 {
	most := p.Most("")
	for _, price := range p.Tools {
		most = max(most, price)
	}
	return most
}

// Outcome is how a call ended.
type Outcome string

// Outcomes of a call.
const (
	// Succeeded means the service answered as its kind defines success.
	Succeeded Outcome = "succeeded"
	// Failed means the publisher's app answered with an error.
	Failed Outcome = "failed"
	// Platform means the call never got the app's answer: a failed wake, a
	// refusal by the gateway or a lost connection to the app.
	Platform Outcome = "platform"
	// Disconnected means the buyer left after the app began a successful
	// answer.
	Disconnected Outcome = "disconnected"
)

// Charge is what a call costs, and the units it is for. Reported is the
// app's own count, and metered tells whether it sent one. A charge never
// passes Most.
func (p Price) Charge(o Outcome, tool string, reported int64, metered bool) (amount, units int64) {
	if o != Succeeded && o != Disconnected {
		return 0, 0
	}
	if p.Model != PerUnit {
		return p.Most(tool), 1
	}
	switch {
	case metered:
		units = min(max(reported, 0), p.MaxUnitsPerCall)
	case o == Disconnected:
		// The count arrives after the body. Without this a buyer could read
		// everything, hang up and pay nothing.
		units = 1
	}
	return units * p.Millicents, units
}

// Fee is Gregale's part of a charge, rounded down so that rounding favors
// the publisher.
func Fee(amount, basisPoints int64) int64 {
	// Split so the product cannot wrap.
	return amount/10_000*basisPoints + amount%10_000*basisPoints/10_000
}

// Raises reports whether next can cost a buyer more than p for any call.
func (p Price) Raises(next Price) bool {
	if p.Model != next.Model || p.Unit != next.Unit {
		return true
	}
	if next.Millicents > p.Millicents || next.MaxUnitsPerCall > p.MaxUnitsPerCall {
		return true
	}
	for tool := range p.Tools {
		if next.Most(tool) > p.Most(tool) {
			return true
		}
	}
	for tool := range next.Tools {
		if next.Most(tool) > p.Most(tool) {
			return true
		}
	}
	return false
}

// ExistingFrom is when buyers who already use the service start to pay next:
// at once, or after a notice when it can cost them more.
func (p Price) ExistingFrom(next Price, now time.Time) time.Time {
	if p.Raises(next) {
		return now.Add(api.MarketPriceRiseNotice)
	}
	return now
}
