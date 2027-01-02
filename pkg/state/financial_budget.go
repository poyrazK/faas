package state

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/financial"
)

var ErrFinancialBudgetLimit = errors.New("financial budget policy limit exceeded")

type FinancialBudget struct {
	ID        string               `json:"id"`
	AccountID string               `json:"account_id"`
	Revision  int64                `json:"revision"`
	Spec      financial.BudgetSpec `json:"spec"`
	CreatedAt time.Time            `json:"created_at"`
	UpdatedAt time.Time            `json:"updated_at"`
	DeletedAt *time.Time           `json:"deleted_at,omitempty"`
}

type FinancialBudgetRevision struct {
	AccountID  string               `json:"account_id"`
	PolicyID   string               `json:"policy_id"`
	Revision   int64                `json:"revision"`
	Actor      string               `json:"actor"`
	Mutation   string               `json:"mutation"`
	Spec       financial.BudgetSpec `json:"spec"`
	RecordedAt time.Time            `json:"recorded_at"`
}

// FinancialBudgetStore persists customer intent and its revision audit in one
// transaction. It does not change account status, workload intent or instances.
type FinancialBudgetStore interface {
	CreateFinancialBudget(context.Context, string, string, string, financial.BudgetSpec) (FinancialBudget, error)
	UpdateFinancialBudget(context.Context, string, string, int64, string, financial.BudgetSpec) (FinancialBudget, error)
	DeleteFinancialBudget(context.Context, string, string, int64, string) (FinancialBudget, error)
	GetFinancialBudget(context.Context, string, string) (FinancialBudget, error)
	ListFinancialBudgets(context.Context, string) ([]FinancialBudget, error)
	ListFinancialBudgetRevisions(context.Context, string, string, int64, int) ([]FinancialBudgetRevision, error)
	ValidateFinancialBudgetScope(context.Context, string, financial.BudgetSpec) error
}

// FinancialBudgetPayer is the billing subject whose budgets cover app: its
// organization when that organization owns its resources and is billed for
// them, else the account that created it (ADR-20261031211500). It mirrors the
// FinancialBudgetScopeOwned query and meterd's billing subject. A missing
// organization falls back to the account, as AppResourceAccount's callers do.
func FinancialBudgetPayer(ctx context.Context, store interface {
	OrgByID(context.Context, string) (Org, error)
}, app App) (string, error) {
	if app.OrgID == "" {
		return app.AccountID, nil
	}
	org, err := store.OrgByID(ctx, app.OrgID)
	if errors.Is(err, ErrNotFound) {
		return app.AccountID, nil
	}
	if err != nil {
		return "", err
	}
	if !org.Personal && org.ResourceOwnershipEnabled {
		return org.ID, nil
	}
	return app.AccountID, nil
}

// FinancialBudgetSubjectLister lists every billing subject, account or
// organization, with an enabled monitored budget, so meterd evaluates
// organizations too and reads no policy table per idle account.
type FinancialBudgetSubjectLister interface {
	ListFinancialBudgetMonitoredSubjects(context.Context) ([]string, error)
}

var (
	_ FinancialBudgetSubjectLister = (*MemStore)(nil)
	_ FinancialBudgetSubjectLister = (*PgStore)(nil)
)

func ValidateFinancialBudgetSpec(p financial.BudgetSpec) error {
	if financial.ValidateBudget(p) != nil || len(p.Name) > api.FinancialBudgetNameBytes || len(p.NotifyMillicents) > api.FinancialBudgetThresholds || p.LimitMillicents > api.FinancialBudgetMoneyMax || p.DrainSeconds > api.FinancialBudgetDrainMax {
		return ErrInvalidArgument
	}
	if p.Scope.Kind != "account" && uuid.Validate(p.Scope.ID) != nil {
		return ErrInvalidArgument
	}
	return nil
}

// validateStoredFinancialBudgetSpec checks a spec read back from the store.
// A draft written before the USD switch (ADR-1430) keeps EUR: the migration
// refused enabled non-USD budgets but left disabled drafts and history as they
// were. Such a draft must still decode, because every policy read of the
// account (admission, monitoring, the API) reads all of its policies, and one
// undecodable row refused every app of the account. It can be read, updated to
// USD or deleted; every write still requires USD, so it is never enabled in EUR.
func validateStoredFinancialBudgetSpec(p financial.BudgetSpec) error {
	if p.Currency == financial.LegacyBillingCurrency && !p.Enabled {
		p.Currency = financial.BillingCurrency
	}
	// A later release can store a meter this one does not know
	// (ADR-20270101150000). Only the evaluator reads meters, and it refuses an
	// unknown one; admission must not stop the account's apps over it.
	if unknown := func(m string) bool { return !slices.Contains(financial.BudgetMeters, m) }; slices.ContainsFunc(p.Meters, unknown) {
		if p.Mode != "monitored" {
			return ErrInvalidArgument
		}
		p.Meters = []string{"compute"}
	}
	// So can a later action: its own release acts on it, this one does not.
	if p.Mode == "monitored" && !slices.Contains(financial.BudgetActions, p.Action) {
		p.Action, p.DrainSeconds = "notify", 0
	}
	return ValidateFinancialBudgetSpec(p)
}

func NormalizeFinancialBudgetSpec(p financial.BudgetSpec) financial.BudgetSpec {
	if p.Scope.ID != "" {
		if id, err := uuid.Parse(p.Scope.ID); err == nil {
			p.Scope.ID = id.String()
		}
	}
	return p
}

func validFinancialBudgetMutation(account, id, actor string, expected int64) bool {
	return uuid.Validate(account) == nil && uuid.Validate(id) == nil && strings.TrimSpace(actor) != "" && len(actor) <= api.FinancialBudgetActorBytes && expected >= 0 && expected < api.FinancialBudgetRevisionMax
}

func cloneFinancialBudgetSpec(p financial.BudgetSpec) financial.BudgetSpec {
	p.Meters = append([]string{}, p.Meters...)
	p.NotifyMillicents = append([]int64{}, p.NotifyMillicents...)
	return p
}

func cloneFinancialBudget(p FinancialBudget) FinancialBudget {
	p.Spec = cloneFinancialBudgetSpec(p.Spec)
	if p.DeletedAt != nil {
		at := *p.DeletedAt
		p.DeletedAt = &at
	}
	return p
}
