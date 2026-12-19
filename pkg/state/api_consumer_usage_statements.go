package state

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

const maxAPIConsumerUsageStatementInt64 = int64(1<<63 - 1)

// MaxAPIConsumerStatementFees bounds one statement's fees: a base fee and a
// minimum per price stream (ADR-1316, ADR-1317).
const MaxAPIConsumerStatementFees = 64

// APIConsumerUsageStatementStore is the persistence boundary for durable
// usage snapshots. It is intentionally optional, like the usage and rate-card
// capabilities, so existing Store test doubles remain source-compatible.
type APIConsumerUsageStatementStore interface {
	CreateAPIConsumerUsageStatement(context.Context, APIConsumerUsageStatementInput) (APIConsumerUsageStatement, bool, error)
	GetAPIConsumerUsageStatement(context.Context, string, string, string, string) (APIConsumerUsageStatement, error)
	ListAPIConsumerUsageStatements(context.Context, string, string, string) ([]APIConsumerUsageStatement, error)
	// ListAPIConsumerUsageStatementRevisions returns every revision of one
	// exact period, oldest first.
	ListAPIConsumerUsageStatementRevisions(ctx context.Context, accountID, appID, consumerID string, start, end time.Time) ([]APIConsumerUsageStatement, error)
	FinalizeAPIConsumerUsageStatement(context.Context, string, string, string, string) (APIConsumerUsageStatement, bool, error)
}

// ReviewedAPIConsumerStatementStore finalizes a statement only if the amount
// due after applying credits still matches the owner's review.
type ReviewedAPIConsumerStatementStore interface {
	FinalizeReviewedAPIConsumerUsageStatement(ctx context.Context, accountID, appID, consumerID, statementID string, due int64) (APIConsumerUsageStatement, bool, error)
}

// APIConsumerUsageStatementHandoffStore is the persistence boundary for the
// provider-neutral invoice handoff. It is optional so existing Store test
// doubles remain source-compatible.
type APIConsumerUsageStatementHandoffStore interface {
	CreateAPIConsumerUsageStatementHandoff(context.Context, APIConsumerUsageStatementHandoffInput) (APIConsumerUsageStatementHandoff, bool, error)
	GetAPIConsumerUsageStatementHandoff(context.Context, string, string, string, string) (APIConsumerUsageStatementHandoff, error)
}

const maxAPIConsumerUsageStatementExternalInvoiceIDBytes = 255

func validateAPIConsumerUsageStatementHandoffInput(input APIConsumerUsageStatementHandoffInput) error {
	for name, value := range map[string]string{
		"account_id": input.AccountID, "app_id": input.AppID, "consumer_id": input.ConsumerID, "statement_id": input.StatementID,
	} {
		if _, err := uuid.Parse(value); err != nil {
			return fmt.Errorf("consumer usage statement handoff: %s must be a UUID: %w", name, err)
		}
	}
	if input.ExternalInvoiceID == "" {
		return fmt.Errorf("consumer usage statement handoff: external_invoice_id is required")
	}
	if len(input.ExternalInvoiceID) > maxAPIConsumerUsageStatementExternalInvoiceIDBytes {
		return fmt.Errorf("consumer usage statement handoff: external_invoice_id exceeds %d bytes", maxAPIConsumerUsageStatementExternalInvoiceIDBytes)
	}
	if strings.TrimSpace(input.ExternalInvoiceID) != input.ExternalInvoiceID {
		return fmt.Errorf("consumer usage statement handoff: external_invoice_id must not have leading or trailing whitespace")
	}
	return nil
}

func validateAPIConsumerUsageStatementInput(input APIConsumerUsageStatementInput) error {
	for name, value := range map[string]string{
		"account_id": input.AccountID, "app_id": input.AppID, "consumer_id": input.ConsumerID,
	} {
		if _, err := uuid.Parse(value); err != nil {
			return fmt.Errorf("consumer usage statement: %s must be a UUID: %w", name, err)
		}
	}
	if input.PeriodStart.IsZero() || input.PeriodEnd.IsZero() {
		return fmt.Errorf("consumer usage statement: period_start and period_end are required")
	}
	if input.Revision < 1 {
		return fmt.Errorf("consumer usage statement: revision must be positive")
	}
	if (input.Revision == 1) != (input.PriorStatus == "") {
		return fmt.Errorf("consumer usage statement: only revision 1 has no prior revision")
	}
	if !input.PeriodStart.Equal(input.PeriodStart.UTC().Truncate(time.Minute)) ||
		!input.PeriodEnd.Equal(input.PeriodEnd.UTC().Truncate(time.Minute)) {
		return fmt.Errorf("consumer usage statement: period bounds must be UTC minutes")
	}
	if !input.PeriodEnd.After(input.PeriodStart) {
		return fmt.Errorf("consumer usage statement: period_end must be after period_start")
	}
	if input.AsOf.IsZero() || !input.AsOf.Equal(input.AsOf.UTC()) {
		return fmt.Errorf("consumer usage statement: as_of must be a UTC timestamp")
	}
	if input.Currency != "" && !isUpperASCIICurrency(input.Currency) {
		return fmt.Errorf("consumer usage statement: currency must be an uppercase ISO-4217 code")
	}
	if input.BillableUnits < 0 || input.UnpricedUnits < 0 || input.AmountMillicents < 0 {
		return fmt.Errorf("consumer usage statement: totals must be non-negative")
	}
	if input.Waiver != nil && (input.Revision < 2 || input.PriorStatus != APIConsumerUsageStatementDraft) {
		return ErrConflict
	}
	var units, unpriced, amount int64
	for i, bucket := range input.Buckets {
		if bucket.WindowStart.IsZero() || !bucket.WindowStart.Equal(bucket.WindowStart.UTC().Truncate(time.Minute)) {
			return fmt.Errorf("consumer usage statement: bucket %d window_start must be a UTC minute", i)
		}
		if bucket.WindowStart.Before(input.PeriodStart) || !bucket.WindowStart.Before(input.PeriodEnd) {
			return fmt.Errorf("consumer usage statement: bucket %d is outside the period", i)
		}
		if bucket.Unit != "" && (bucket.Unit == APIConsumerRateCardUnitRequest || !ValidAPIConsumerRateCardUnit(bucket.Unit)) {
			return fmt.Errorf("consumer usage statement: bucket %d has an unknown unit", i)
		}
		tiered := bucket.TierUnits != nil
		if bucket.Model != "" {
			meter, ok := AppMeterOfUnit(bucket.Unit)
			if !ok || !ValidAppMeter(bucket.Model) || !ValidAppMeter(ModelMeterName(meter, bucket.Model)) || tiered {
				return fmt.Errorf("consumer usage statement: bucket %d has an invalid model", i)
			}
		}
		if bucket.BillableUnits < 0 || bucket.PriceMillicentsPerUnit < 0 || (bucket.AmountMillicents < 0 && !tiered) {
			return fmt.Errorf("consumer usage statement: bucket %d values must be non-negative", i)
		}
		if tiered {
			if err := validateTierUnits(bucket); err != nil {
				return fmt.Errorf("consumer usage statement: bucket %d: %w", i, err)
			}
		}
		if bucket.ChargedUnits != nil && *bucket.ChargedUnits < 0 {
			return fmt.Errorf("consumer usage statement: bucket %d charged_units must be non-negative", i)
		}
		if bucket.WaivedUnits < 0 || bucket.WaivedUnits > bucket.BillableUnits ||
			(bucket.WaivedUnits > 0 && (bucket.Model == "" || bucket.RateCardID != "" || bucket.Trial)) {
			return fmt.Errorf("consumer usage statement: bucket %d has invalid waived units", i)
		}
		if bucket.RateCardID == "" {
			if bucket.Currency != "" || bucket.PriceMillicentsPerUnit != 0 || bucket.AmountMillicents != 0 ||
				(bucket.ChargedUnits != nil && *bucket.ChargedUnits != 0) {
				return fmt.Errorf("consumer usage statement: bucket %d unpriced bucket has pricing fields", i)
			}
			if unpriced > maxAPIConsumerUsageStatementInt64-(bucket.BillableUnits-bucket.WaivedUnits) {
				return fmt.Errorf("consumer usage statement: unpriced units overflow")
			}
			unpriced += bucket.BillableUnits - bucket.WaivedUnits
		} else {
			if _, err := uuid.Parse(bucket.RateCardID); err != nil {
				return fmt.Errorf("consumer usage statement: bucket %d rate_card_id must be a UUID: %w", i, err)
			}
			if !isUpperASCIICurrency(bucket.Currency) {
				return fmt.Errorf("consumer usage statement: bucket %d currency must be an uppercase ISO-4217 code", i)
			}
			if input.Currency == "" || bucket.Currency != input.Currency {
				return fmt.Errorf("consumer usage statement: bucket %d currency does not match statement currency", i)
			}
			charged := bucket.Charged()
			if bucket.PriceMillicentsPerUnit != 0 && charged > maxAPIConsumerUsageStatementInt64/bucket.PriceMillicentsPerUnit {
				return fmt.Errorf("consumer usage statement: bucket %d amount overflow", i)
			}
			// A tiered bucket's amount is the sum over ladder steps, which
			// the store cannot recompute without the card; the planner
			// derives it, and TierUnits keeps it auditable.
			if !tiered && bucket.AmountMillicents != charged*bucket.PriceMillicentsPerUnit {
				return fmt.Errorf("consumer usage statement: bucket %d amount must equal charged units times price", i)
			}
		}
		if units > maxAPIConsumerUsageStatementInt64-bucket.BillableUnits ||
			(bucket.AmountMillicents > 0 && amount > maxAPIConsumerUsageStatementInt64-bucket.AmountMillicents) ||
			(bucket.AmountMillicents < 0 && amount < -maxAPIConsumerUsageStatementInt64-bucket.AmountMillicents) {
			return fmt.Errorf("consumer usage statement: bucket totals overflow")
		}
		units += bucket.BillableUnits
		amount += bucket.AmountMillicents
	}
	fees, err := sumStatementFees(input.Fees, input.Currency)
	if err != nil {
		return fmt.Errorf("consumer usage statement: %w", err)
	}
	if !addsWithin(amount, fees) {
		return fmt.Errorf("consumer usage statement: fee totals overflow")
	}
	amount += fees
	tasks, err := sumStatementAgentTasks(input.AgentTasks, input.Currency)
	if err != nil {
		return fmt.Errorf("consumer usage statement: %w", err)
	}
	if !addsWithin(amount, tasks) {
		return fmt.Errorf("consumer usage statement: agent task totals overflow")
	}
	amount += tasks
	if units != input.BillableUnits || unpriced != input.UnpricedUnits || amount != input.AmountMillicents {
		return fmt.Errorf("consumer usage statement: bucket and fee totals do not match statement totals")
	}
	return nil
}

// sumStatementFees validates a statement's fees (ADR-1316, ADR-1322) and
// returns their total: at most MaxAPIConsumerStatementFees, each a
// non-negative base fee or a minimum top-up of a rate card, in a priced
// statement.
func sumStatementFees(fees []APIConsumerStatementFee, currency string) (int64, error) {
	if len(fees) > MaxAPIConsumerStatementFees {
		return 0, fmt.Errorf("at most %d fees", MaxAPIConsumerStatementFees)
	}
	var total int64
	for i, fee := range fees {
		if (fee.Kind != StatementFeeBase && fee.Kind != StatementFeeMinimum) || (fee.Kind == StatementFeeBase && fee.AmountMillicents < 0) {
			return 0, fmt.Errorf("fee %d must be a non-negative base_fee or a minimum", i)
		}
		if _, err := uuid.Parse(fee.RateCardID); err != nil || currency == "" {
			return 0, fmt.Errorf("fee %d needs a rate card and a statement currency", i)
		}
		if !addsWithin(total, fee.AmountMillicents) {
			return 0, fmt.Errorf("fee totals overflow")
		}
		total += fee.AmountMillicents
	}
	return total, nil
}

// sumStatementAgentTasks validates paid agent task lines: each a positive
// amount within a card's price cap, once per handoff, in a USD statement.
func sumStatementAgentTasks(tasks []APIConsumerStatementAgentTask, currency string) (int64, error) {
	if len(tasks) > 0 && currency != AgentTaskCurrency {
		return 0, fmt.Errorf("agent task lines are priced in %s; this statement is in %q", AgentTaskCurrency, currency)
	}
	seen := make(map[string]bool, len(tasks))
	var total int64
	for i, task := range tasks {
		if _, err := uuid.Parse(task.HandoffID); err != nil || seen[task.HandoffID] {
			return 0, fmt.Errorf("agent task %d needs a distinct handoff_id", i)
		}
		seen[task.HandoffID] = true
		if task.Skill == "" || task.ChargedAt.IsZero() || task.AmountMillicents <= 0 ||
			task.AmountMillicents > api.AgentSkillMaxPriceCents*api.MillicentsPerCent {
			return 0, fmt.Errorf("agent task %d needs a skill, a charge time and a positive price", i)
		}
		total += task.AmountMillicents
	}
	return total, nil
}

func cloneAPIConsumerUsageStatement(statement APIConsumerUsageStatement) APIConsumerUsageStatement {
	statement.Fees = slices.Clone(statement.Fees)
	statement.AgentTasks = slices.Clone(statement.AgentTasks)
	statement.Waiver = cloneAPIConsumerUsageWaiver(statement.Waiver)
	statement.Buckets = append([]APIConsumerUsageStatementBucket(nil), statement.Buckets...)
	for i := range statement.Buckets {
		statement.Buckets[i].TierUnits = slices.Clone(statement.Buckets[i].TierUnits)
		if charged := statement.Buckets[i].ChargedUnits; charged != nil {
			value := *charged
			statement.Buckets[i].ChargedUnits = &value
		}
	}
	if statement.FinalizedAt != nil {
		finalizedAt := *statement.FinalizedAt
		statement.FinalizedAt = &finalizedAt
	}
	return statement
}

func cloneAPIConsumerUsageStatementHandoff(handoff APIConsumerUsageStatementHandoff) APIConsumerUsageStatementHandoff {
	return handoff
}

// validateTierUnits checks a tiered bucket's split: priced, bounded by the
// ladder size, and summing to the bucket's units. Entries may be negative
// only in adjustments, where units moved between steps.
func validateTierUnits(bucket APIConsumerUsageStatementBucket) error {
	if bucket.RateCardID == "" || len(bucket.TierUnits) < 2 || len(bucket.TierUnits) > MaxAPIConsumerRateCardTiers {
		return fmt.Errorf("tier_units needs a tiered rate card and 2 to %d steps", MaxAPIConsumerRateCardTiers)
	}
	var sum int64
	for _, units := range bucket.TierUnits {
		if (units > 0 && sum > maxAPIConsumerUsageStatementInt64-units) || (units < 0 && sum < -maxAPIConsumerUsageStatementInt64-units) {
			return fmt.Errorf("tier_units overflow")
		}
		sum += units
	}
	if sum != bucket.BillableUnits {
		return fmt.Errorf("tier_units must sum to billable_units")
	}
	return nil
}

// sameAPIConsumerUsageStatementSnapshot reports whether a draft already holds
// exactly the planned quote. Replaying an unchanged plan is idempotent; only a
// changed quote supersedes the draft.
func sameAPIConsumerUsageStatementSnapshot(draft APIConsumerUsageStatement, input APIConsumerUsageStatementInput) bool {
	if draft.Currency != input.Currency || draft.BillableUnits != input.BillableUnits ||
		draft.UnpricedUnits != input.UnpricedUnits || draft.AmountMillicents != input.AmountMillicents ||
		draft.Priced != input.Priced || len(draft.Buckets) != len(input.Buckets) || !slices.Equal(draft.Fees, input.Fees) ||
		!slices.EqualFunc(draft.AgentTasks, input.AgentTasks, sameAgentTask) {
		return false
	}
	for i := range draft.Buckets {
		a, b := draft.Buckets[i], input.Buckets[i]
		if !a.WindowStart.Equal(b.WindowStart) || a.BillableUnits != b.BillableUnits || a.Charged() != b.Charged() || a.RateCardID != b.RateCardID ||
			a.Currency != b.Currency || a.PriceMillicentsPerUnit != b.PriceMillicentsPerUnit || a.AmountMillicents != b.AmountMillicents ||
			!slices.Equal(a.TierUnits, b.TierUnits) || a.Unit != b.Unit || a.Model != b.Model || a.Trial != b.Trial || a.WaivedUnits != b.WaivedUnits {
			return false
		}
	}
	return true
}

func sameAgentTask(a, b APIConsumerStatementAgentTask) bool {
	return a.HandoffID == b.HandoffID && a.Skill == b.Skill && a.ChargedAt.Equal(b.ChargedAt) && a.AmountMillicents == b.AmountMillicents
}

func normalizeStatementCurrency(currency string) string {
	return strings.ToUpper(strings.TrimSpace(currency))
}

func isUpperASCIICurrency(currency string) bool {
	if len(currency) != 3 {
		return false
	}
	for i := 0; i < len(currency); i++ {
		if currency[i] < 'A' || currency[i] > 'Z' {
			return false
		}
	}
	return true
}
