package billing

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// MaxStatementInvoiceLines bounds one exported invoice (ADR-1502); Stripe
// invoices hold at most 250 line items, one of which may be rounding.
const MaxStatementInvoiceLines = 249

// ErrInvoiceCurrencyUnsupported reports a currency code statements cannot
// invoice: not three letters, or more than three decimal places
// (ADR-20261019100330).
var ErrInvoiceCurrencyUnsupported = errors.New("statement invoices support currencies with at most three decimal places")

// ErrStatementNotInvoiceable reports a statement that cannot become an
// invoice: unpriced units, unknown price sources, or too many lines.
var ErrStatementNotInvoiceable = errors.New("statement cannot be exported as an invoice")

// StatementInvoiceLine is one invoice item: units of one price source at
// one unit price. Free allowance units are their own zero-price line, and
// a re-rated adjustment line can be negative (ADR-951, ADR-975).
type StatementInvoiceLine struct {
	RateCardID               string
	PlatformTenantRateCardID string
	Units                    int64
	PriceMillicentsPerUnit   int64
	AmountMillicents         int64
	// AmountMinor is AmountMillicents in the invoice's minor unit, rounded
	// half away from zero.
	AmountMinor int64
	// Credit marks the negative line for prepaid credit (ADR-1306).
	Credit bool
	// Fee is the statement fee kind of a base fee or minimum top-up line
	// (ADR-1316); Units is zero.
	Fee string
	// Unit is what the line's units are when not requests (ADR-1317).
	Unit string
	// Label names the units of a line without a rate card, such as a
	// Product Control feature's successful runs (ADR-20261018212918).
	Label string
	// AI marks AI gateway tokens billed at cost plus the tenant card's
	// markup (ADR-20261212122309): the amount is not units × price.
	AI bool
}

// StatementInvoice is a statement converted to invoice items. RoundingMinor
// is the extra item that makes the items sum to the statement total rounded
// to the minor unit; zero when no rounding item is needed. Minor is the unit
// the minor amounts are written in: ISO 4217 until In converts them.
type StatementInvoice struct {
	Currency        string
	Lines           []StatementInvoiceLine
	RoundingMinor   int64
	TotalMinor      int64
	TotalMillicents int64
	Minor           MinorUnit
}

// In rewrites the invoice's minor amounts in unit, as a provider writes the
// currency (ADR-20261019100330); the rounding item absorbs the difference.
func (inv StatementInvoice) In(unit MinorUnit) StatementInvoice {
	out := inv
	out.Minor = unit
	out.Lines = make([]StatementInvoiceLine, len(inv.Lines))
	var itemsMinor int64
	for i, line := range inv.Lines {
		line.AmountMinor = unit.FromMillicents(line.AmountMillicents)
		itemsMinor += line.AmountMinor
		out.Lines[i] = line
	}
	out.TotalMinor = unit.FromMillicents(inv.TotalMillicents)
	out.RoundingMinor = out.TotalMinor - itemsMinor
	return out
}

type invoiceLineKey struct {
	rateCardID, tenantCardID string
	price                    int64
	fee, unit, label         string
	ai                       bool
}

func (inv *StatementInvoice) add(key invoiceLineKey, units int64, lines map[invoiceLineKey]*StatementInvoiceLine) error {
	if units == 0 {
		return nil
	}
	amount, err := multiplyMillicents(units, key.price)
	if err != nil {
		return err
	}
	line := lines[key]
	if line == nil {
		line = &StatementInvoiceLine{RateCardID: key.rateCardID, PlatformTenantRateCardID: key.tenantCardID, PriceMillicentsPerUnit: key.price,
			Unit: key.unit, Label: key.label}
		lines[key] = line
	}
	if !addsWithinInt64(line.Units, units) || !addsWithinInt64(line.AmountMillicents, amount) {
		return fmt.Errorf("billing: statement invoice line overflow")
	}
	line.Units += units
	line.AmountMillicents += amount
	return nil
}

// addAIInvoiceLine adds a tenant statement's AI line to its card's AI item:
// tokens and the marked-up amount, which no unit price reproduces.
func addAIInvoiceLine(line state.PlatformTenantStatementLine, lines map[invoiceLineKey]*StatementInvoiceLine) error {
	key := invoiceLineKey{tenantCardID: line.PlatformTenantRateCardID, ai: true}
	item := lines[key]
	if item == nil {
		item = &StatementInvoiceLine{PlatformTenantRateCardID: line.PlatformTenantRateCardID, AI: true}
		lines[key] = item
	}
	if !addsWithinInt64(item.Units, line.BillableUnits) || !addsWithinInt64(item.AmountMillicents, line.AmountMillicents) {
		return fmt.Errorf("billing: statement invoice line overflow")
	}
	item.Units += line.BillableUnits
	item.AmountMillicents += line.AmountMillicents
	return nil
}

// AppStatementInvoice groups an app consumer statement's minute buckets into
// invoice lines by rate card and unit price. cards supplies tier prices.
func AppStatementInvoice(statement state.APIConsumerUsageStatement, cards []state.APIConsumerRateCard) (StatementInvoice, error) {
	inv := StatementInvoice{Currency: statement.Currency}
	tiers := map[string][]state.APIConsumerRateCardTier{}
	for _, card := range cards {
		tiers[card.ID] = card.Tiers
	}
	lines := map[invoiceLineKey]*StatementInvoiceLine{}
	for _, bucket := range statement.Buckets {
		if bucket.RateCardID == "" {
			if bucket.BillableUnits != bucket.WaivedUnits {
				return inv, fmt.Errorf("%w: unpriced units", ErrStatementNotInvoiceable)
			}
			continue
		}
		if len(bucket.TierUnits) > 0 {
			ladder := tiers[bucket.RateCardID]
			if len(ladder) != len(bucket.TierUnits) {
				return inv, fmt.Errorf("%w: rate card %s ladder changed", ErrStatementNotInvoiceable, bucket.RateCardID)
			}
			for i, units := range bucket.TierUnits {
				if err := inv.add(invoiceLineKey{rateCardID: bucket.RateCardID, price: ladder[i].PriceMillicentsPerUnit, unit: bucket.Unit}, units, lines); err != nil {
					return inv, err
				}
			}
			continue
		}
		charged := bucket.Charged()
		if err := inv.add(invoiceLineKey{rateCardID: bucket.RateCardID, unit: bucket.Unit}, bucket.BillableUnits-charged, lines); err != nil {
			return inv, err
		}
		if err := inv.add(invoiceLineKey{rateCardID: bucket.RateCardID, price: bucket.PriceMillicentsPerUnit, unit: bucket.Unit}, charged, lines); err != nil {
			return inv, err
		}
	}
	if err := addFeeLines(statement.Fees, false, lines); err != nil {
		return inv, err
	}
	// Paid agent tasks (ADR-20261218143724 slice 3c): one line per skill
	// and card price, each task one unit.
	for _, task := range statement.AgentTasks {
		key := invoiceLineKey{price: task.AmountMillicents, label: fmt.Sprintf("runs of agent skill %q", task.Skill)}
		if err := inv.add(key, 1, lines); err != nil {
			return inv, err
		}
	}
	inv, err := finishStatementInvoice(inv, lines, statement.AmountMillicents)
	if err != nil || statement.CreditAppliedMillicents == 0 {
		return inv, err
	}
	return withCreditLine(inv, statement.CreditAppliedMillicents, statement.AmountDueMillicents())
}

// addFeeLines adds each base fee and minimum top-up (ADR-1316, ADR-1322) as
// its own line; tenant marks a tenant card's fee.
func addFeeLines(fees []state.APIConsumerStatementFee, tenant bool, lines map[invoiceLineKey]*StatementInvoiceLine) error {
	for _, fee := range fees {
		key := invoiceLineKey{rateCardID: fee.RateCardID, fee: fee.Kind}
		if tenant {
			key = invoiceLineKey{tenantCardID: fee.RateCardID, fee: fee.Kind}
		}
		line := lines[key]
		if line == nil {
			line = &StatementInvoiceLine{RateCardID: key.rateCardID, PlatformTenantRateCardID: key.tenantCardID, Fee: fee.Kind}
			lines[key] = line
		}
		if !addsWithinInt64(line.AmountMillicents, fee.AmountMillicents) {
			return fmt.Errorf("billing: statement invoice line overflow")
		}
		line.AmountMillicents += fee.AmountMillicents
	}
	return nil
}

// withCreditLine appends the prepaid credit a statement drew (ADR-1306) as a
// negative line; the invoice total becomes the amount due rounded to the
// minor unit.
func withCreditLine(inv StatementInvoice, creditMillicents, dueMillicents int64) (StatementInvoice, error) {
	if len(inv.Lines) >= MaxStatementInvoiceLines {
		return inv, fmt.Errorf("%w: %d invoice lines (1 to %d)", ErrStatementNotInvoiceable, len(inv.Lines)+1, MaxStatementInvoiceLines)
	}
	inv.Lines = append(inv.Lines, StatementInvoiceLine{Credit: true, AmountMillicents: -creditMillicents,
		AmountMinor: -inv.Minor.FromMillicents(creditMillicents)})
	inv.TotalMillicents = dueMillicents
	inv.TotalMinor = inv.Minor.FromMillicents(dueMillicents)
	var itemsMinor int64
	for _, line := range inv.Lines {
		itemsMinor += line.AmountMinor
	}
	inv.RoundingMinor = inv.TotalMinor - itemsMinor
	return inv, nil
}

// TenantStatementInvoice groups a platform tenant statement's lines across
// apps and subjects by price source and unit price, naming each tenant
// card's unit (ADR-1319) from cards, and adds its fees (ADR-1322).
func TenantStatementInvoice(statement state.PlatformTenantStatement, cards ...state.PlatformTenantRateCard) (StatementInvoice, error) {
	inv := StatementInvoice{Currency: statement.Currency}
	units := map[string]string{}
	for _, card := range cards {
		units[card.ID] = bucketUnit(tenantCardUnit(card))
	}
	lines := map[invoiceLineKey]*StatementInvoiceLine{}
	for _, line := range statement.Lines {
		if line.AgentLine() {
			// Hosted agent runs, one item per price (ADR-20261222164500), and
			// one for all usage-priced ones.
			if line.PriceMillicentsPerUnit == 0 {
				if err := addUsageRunsInvoiceLine(line, lines); err != nil {
					return inv, err
				}
				continue
			}
			if err := inv.add(invoiceLineKey{price: line.PriceMillicentsPerUnit, label: "agent runs"}, line.BillableUnits, lines); err != nil {
				return inv, err
			}
			continue
		}
		if line.RateCardID == "" && line.PlatformTenantRateCardID == "" {
			return inv, fmt.Errorf("%w: unpriced units", ErrStatementNotInvoiceable)
		}
		if line.AIIntegrationID != "" {
			if err := addAIInvoiceLine(line, lines); err != nil {
				return inv, err
			}
			continue
		}
		key := invoiceLineKey{rateCardID: line.RateCardID, tenantCardID: line.PlatformTenantRateCardID, price: line.PriceMillicentsPerUnit,
			unit: units[line.PlatformTenantRateCardID]}
		if err := inv.add(key, line.BillableUnits, lines); err != nil {
			return inv, err
		}
	}
	if err := addFeeLines(statement.Fees, true, lines); err != nil {
		return inv, err
	}
	inv, err := finishStatementInvoice(inv, lines, statement.AmountMillicents)
	if err != nil || statement.CreditAppliedMillicents == 0 {
		return inv, err
	}
	// Prepaid credit the statement drew (ADR-20261019100331).
	return withCreditLine(inv, statement.CreditAppliedMillicents, statement.AmountDueMillicents())
}

// addUsageRunsInvoiceLine adds usage-priced agent runs to their one item.
func addUsageRunsInvoiceLine(line state.PlatformTenantStatementLine, lines map[invoiceLineKey]*StatementInvoiceLine) error {
	key := invoiceLineKey{label: AgentUsageRunsLabel}
	item := lines[key]
	if item == nil {
		item = &StatementInvoiceLine{Label: AgentUsageRunsLabel}
		lines[key] = item
	}
	if !addsWithinInt64(item.Units, line.BillableUnits) || !addsWithinInt64(item.AmountMillicents, line.AmountMillicents) {
		return fmt.Errorf("billing: statement invoice line overflow")
	}
	item.Units += line.BillableUnits
	item.AmountMillicents += line.AmountMillicents
	return nil
}

// AgentUsageRunsLabel names the invoice item of usage-priced agent runs,
// which has no unit price.
const AgentUsageRunsLabel = "agent runs, billed by usage"

// ProductControlStatementInvoice groups a finalized Product Control
// statement's charged successes by feature, plan and admitted unit price
// (ADR-20261018212918). Catalog revisions at the same price share a line;
// waived, failed, cancelled and unresolved runs are never invoiced. Runs
// admitted at price 0, such as included starts, keep a line of their own,
// the month's plan fee is its own base fee item, and a statement that
// charges nothing is not invoiced (ADR-20261021154511). A usage-priced
// line's units are items of their own (ADR-20261216100339).
func ProductControlStatementInvoice(doc api.ProductBillingDocument) (StatementInvoice, error) {
	inv := StatementInvoice{Currency: doc.Currency}
	if doc.Kind != "statement" || doc.Snapshot == nil {
		return inv, fmt.Errorf("%w: only finalized Product Control statements export; credit notes keep their recorded handoff", ErrStatementNotInvoiceable)
	}
	if doc.AmountMillicents == 0 {
		return inv, fmt.Errorf("%w: the statement charges nothing", ErrStatementNotInvoiceable)
	}
	lines := map[invoiceLineKey]*StatementInvoiceLine{}
	for _, line := range doc.Snapshot.Lines {
		key := invoiceLineKey{price: line.UnitPriceMillicents, label: fmt.Sprintf("successful %s runs on plan %s", line.Feature, line.Plan)}
		if err := inv.add(key, line.Succeeded, lines); err != nil {
			return inv, err
		}
		if err := addProductUnitLines(&inv, line, lines); err != nil {
			return inv, err
		}
	}
	for _, fee := range doc.Snapshot.Fees {
		label := "Monthly fee for plan " + fee.Plan
		if fee.ProratedFrom != nil {
			label += ", prorated from " + fee.ProratedFrom.UTC().Format(time.DateOnly)
		}
		// The trial's minutes owe no fee (ADR-20261021195901).
		if fee.TrialStartsAt != nil && fee.TrialEndsAt != nil {
			label += ", excluding the free trial from " + fee.TrialStartsAt.UTC().Format(time.DateOnly) + " to " + fee.TrialEndsAt.UTC().Format(time.DateOnly)
		}
		key := invoiceLineKey{fee: state.StatementFeeBase, label: label}
		if lines[key] != nil || fee.AmountMillicents <= 0 {
			continue
		}
		lines[key] = &StatementInvoiceLine{Fee: state.StatementFeeBase, Label: label, AmountMillicents: fee.AmountMillicents}
	}
	return finishStatementInvoice(inv, lines, doc.AmountMillicents)
}

// LabeledInvoiceLine is Units of one labeled item at one unit price, for
// a statement priced without rate cards, such as a sandbox tool statement
// (ADR-20261218142233 §9).
type LabeledInvoiceLine struct {
	Label                  string
	Units                  int64
	PriceMillicentsPerUnit int64
}

// LabeledStatementInvoice converts labeled lines that total
// totalMillicents into invoice items.
func LabeledStatementInvoice(currency string, lines []LabeledInvoiceLine, totalMillicents int64) (StatementInvoice, error) {
	inv := StatementInvoice{Currency: currency}
	if totalMillicents == 0 {
		return inv, fmt.Errorf("%w: the statement charges nothing", ErrStatementNotInvoiceable)
	}
	items := map[invoiceLineKey]*StatementInvoiceLine{}
	for _, line := range lines {
		if err := inv.add(invoiceLineKey{price: line.PriceMillicentsPerUnit, label: line.Label}, line.Units, items); err != nil {
			return inv, err
		}
	}
	return finishStatementInvoice(inv, items, totalMillicents)
}

// addProductUnitLines invoices a usage-priced line's units
// (ADR-20261216100339): those beyond the included ones at the admitted
// usage price, and the included ones on a zero-price item of their own.
func addProductUnitLines(inv *StatementInvoice, line api.ProductBillingLine, lines map[invoiceLineKey]*StatementInvoiceLine) error {
	if line.Unit == "" {
		return nil
	}
	if line.IncludedUnits < 0 || line.IncludedUnits > line.Units {
		return fmt.Errorf("%w: %d included of %d units", ErrStatementNotInvoiceable, line.IncludedUnits, line.Units)
	}
	billed := invoiceLineKey{price: line.UsagePriceMillicents, label: fmt.Sprintf("%s units of %s on plan %s", line.Unit, line.Feature, line.Plan)}
	if err := inv.add(billed, line.Units-line.IncludedUnits, lines); err != nil {
		return err
	}
	included := invoiceLineKey{label: fmt.Sprintf("included %s units of %s on plan %s", line.Unit, line.Feature, line.Plan)}
	return inv.add(included, line.IncludedUnits, lines)
}

func finishStatementInvoice(inv StatementInvoice, lines map[invoiceLineKey]*StatementInvoiceLine, total int64) (StatementInvoice, error) {
	unit, err := ISOMinorUnit(inv.Currency)
	if err != nil {
		return inv, err
	}
	inv.Minor = unit
	var sum int64
	for _, line := range lines {
		if line.Units == 0 && line.AmountMillicents == 0 {
			continue
		}
		line.AmountMinor = unit.FromMillicents(line.AmountMillicents)
		sum += line.AmountMillicents
		inv.Lines = append(inv.Lines, *line)
	}
	if sum != total {
		return inv, fmt.Errorf("%w: lines total %d millicents, statement %d", ErrStatementNotInvoiceable, sum, total)
	}
	if len(inv.Lines) == 0 || len(inv.Lines) > MaxStatementInvoiceLines {
		return inv, fmt.Errorf("%w: %d invoice lines (1 to %d)", ErrStatementNotInvoiceable, len(inv.Lines), MaxStatementInvoiceLines)
	}
	sort.Slice(inv.Lines, func(i, j int) bool {
		a, b := inv.Lines[i], inv.Lines[j]
		if a.PlatformTenantRateCardID+a.RateCardID != b.PlatformTenantRateCardID+b.RateCardID {
			return a.PlatformTenantRateCardID+a.RateCardID < b.PlatformTenantRateCardID+b.RateCardID
		}
		if a.Label != b.Label {
			return a.Label < b.Label
		}
		if a.Fee != b.Fee {
			return a.Fee < b.Fee
		}
		if a.AI != b.AI {
			return b.AI
		}
		return a.PriceMillicentsPerUnit < b.PriceMillicentsPerUnit
	})
	inv.TotalMillicents = total
	inv.TotalMinor = unit.FromMillicents(total)
	var itemsMinor int64
	for _, line := range inv.Lines {
		itemsMinor += line.AmountMinor
	}
	inv.RoundingMinor = inv.TotalMinor - itemsMinor
	return inv, nil
}
