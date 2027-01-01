package financial

import (
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// MeterObjectStorage is the account-level object-storage meter
// (ADR-20261020160000), priced from apid's live estimate.
const MeterObjectStorage = "object_storage"

// Meters only budgets read (ADR-20270101150000). They are not in the cost
// report: provider_models is money a customer's own provider bills, and models
// is paid from prepaid credit.
const (
	// MeterManagedPostgres is managed PostgreSQL. A database counts in full
	// for every app it is bound to.
	MeterManagedPostgres = "managed_postgres"
	// MeterModels is AI gateway calls to models Gregale supplies.
	MeterModels = "models"
	// MeterProviderModels is AI gateway calls made with the customer's own
	// provider key, priced from the gateway's price list.
	MeterProviderModels = "provider_models"
)

// BudgetMeters are the meters ValidateBudget accepts.
var BudgetMeters = []string{"compute", "egress", MeterManagedPostgres, MeterModels, MeterObjectStorage, MeterProviderModels}

// CombinedMeter reports a meter the combined-budgets capability gates.
func CombinedMeter(meter string) bool {
	return meter == MeterManagedPostgres || meter == MeterModels || meter == MeterProviderModels
}

// CombinedBudget reports whether p uses a meter or an action that capability
// gates.
func CombinedBudget(p BudgetSpec) bool {
	return p.Action == ActionPauseAndAsk || slices.ContainsFunc(p.Meters, CombinedMeter)
}

type BudgetScope struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
}

// BudgetSpec is customer intent. Readiness and enforcement acknowledgements
// are separate facts; saving this intent must not imply that targets stopped.
type BudgetSpec struct {
	Name             string      `json:"name"`
	Scope            BudgetScope `json:"scope"`
	Currency         string      `json:"currency"`
	Meters           []string    `json:"meters"`
	Basis            string      `json:"basis"`
	LimitMillicents  int64       `json:"limit_millicents"`
	NotifyMillicents []int64     `json:"notify_millicents"`
	Mode             string      `json:"mode"`
	Action           string      `json:"action"`
	DrainSeconds     int         `json:"drain_seconds"`
	ResumeRule       string      `json:"resume_rule"`
	Enabled          bool        `json:"enabled"`
}

// The closed vocabularies ValidateBudget accepts.
var (
	BudgetScopeKinds  = []string{"account", "project", "environment", "app", "job"}
	BudgetBases       = []string{"net_usage", "gross_usage"}
	BudgetModes       = []string{"monitored", "strict"}
	BudgetActions     = []string{"notify", "pause_and_ask", "reject_traffic", "suspend_background", "stop_previews", "suspend_workloads"}
	BudgetResumeRules = []string{"manual", "next_period"}
)

// ValidateBudget checks the semantic contract. Store/API adapters separately
// enforce operational bounds from pkg/api/limits.go and account ownership.
func ValidateBudget(p BudgetSpec) error {
	if strings.TrimSpace(p.Name) == "" || p.Currency != BillingCurrency || p.LimitMillicents < 0 || p.DrainSeconds < 0 {
		return fmt.Errorf("%w: budget name, currency, amount or drain", ErrInvalid)
	}
	switch p.Scope.Kind {
	case "account":
		if p.Scope.ID != "" {
			return fmt.Errorf("%w: account scope has no resource id", ErrInvalid)
		}
	case "project", "environment", "app", "job":
		if p.Scope.ID == "" {
			return fmt.Errorf("%w: scope requires resource id", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: budget scope must be one of %s", ErrInvalid, strings.Join(BudgetScopeKinds, ", "))
	}
	if len(p.Meters) == 0 || !slices.IsSorted(p.Meters) {
		return fmt.Errorf("%w: meters must be sorted and unique", ErrInvalid)
	}
	for i, meter := range p.Meters {
		if !slices.Contains(BudgetMeters, meter) || (i > 0 && p.Meters[i-1] == meter) {
			return fmt.Errorf("%w: budget meters must be distinct and among %s", ErrInvalid, strings.Join(BudgetMeters, ", "))
		}
		if CombinedMeter(meter) && (p.Mode != "monitored" || p.Scope.Kind == "job") {
			return fmt.Errorf("%w: %s needs a monitored budget that is not on a job", ErrInvalid, meter)
		}
		// The AI gateway records which app made a call, not its environment.
		if (meter == MeterModels || meter == MeterProviderModels) && p.Scope.Kind == "environment" {
			return fmt.Errorf("%w: %s cannot be counted for one environment", ErrInvalid, meter)
		}
		// Buckets carry no app, job, project or environment attribution
		// (ADR-20261020160000), and no strict reservation covers them.
		if meter == MeterObjectStorage && (p.Scope.Kind != "account" || p.Mode != "monitored") {
			return fmt.Errorf("%w: object_storage needs a monitored account budget", ErrInvalid)
		}
	}
	if !slices.Contains(BudgetBases, p.Basis) {
		return fmt.Errorf("%w: budget basis must be one of %s", ErrInvalid, strings.Join(BudgetBases, ", "))
	}
	// Each refusal names the allowed values; "budget mode" alone left the
	// caller guessing (Hunt 32 H32-60).
	if !slices.Contains(BudgetModes, p.Mode) {
		return fmt.Errorf("%w: budget mode must be one of %s", ErrInvalid, strings.Join(BudgetModes, ", "))
	}
	if !slices.Contains(BudgetActions, p.Action) {
		return fmt.Errorf("%w: budget action must be one of %s", ErrInvalid, strings.Join(BudgetActions, ", "))
	}
	if p.Scope.Kind == "job" && (p.Action == "reject_traffic" || p.Action == "stop_previews") {
		return fmt.Errorf("%w: action cannot target jobs", ErrInvalid)
	}
	if (p.Action == "notify" || p.Action == ActionPauseAndAsk) && p.DrainSeconds != 0 {
		return fmt.Errorf("%w: %s has no drain", ErrInvalid, p.Action)
	}
	// Model calls and hosted work carry no environment or job.
	if p.Action == ActionPauseAndAsk && (p.Mode != "monitored" || p.Scope.Kind == "environment" || p.Scope.Kind == "job") {
		return fmt.Errorf("%w: pause_and_ask needs a monitored account, project or app budget", ErrInvalid)
	}
	if !slices.Contains(BudgetResumeRules, p.ResumeRule) {
		return fmt.Errorf("%w: budget resume rule must be one of %s", ErrInvalid, strings.Join(BudgetResumeRules, ", "))
	}
	for i, amount := range p.NotifyMillicents {
		if amount < 0 || amount > p.LimitMillicents || (i > 0 && amount <= p.NotifyMillicents[i-1]) {
			return fmt.Errorf("%w: notify thresholds must increase up to the limit", ErrInvalid)
		}
	}
	if p.Mode == "strict" {
		if !StrictAccountEgress(p) && (len(p.Meters) != 1 || p.Meters[0] != "compute" || p.Action == "notify" || p.Action == "reject_traffic") {
			return fmt.Errorf("%w: strict compute requires a stopping action", ErrInvalid)
		}
		// An unrelated workload can consume the shared account allowance and
		// increase an app's proportional net allocation after its admission.
		// Strict scoped budgets therefore use gross compute reservations.
		if p.Scope.Kind != "account" && p.Basis != "gross_usage" {
			return fmt.Errorf("%w: strict scoped compute requires gross_usage", ErrInvalid)
		}
		if p.Action != "suspend_workloads" && p.Scope.Kind != "app" && p.Scope.Kind != "job" {
			return fmt.Errorf("%w: selective stopping cannot bound every workload in a broad scope", ErrInvalid)
		}
	}
	return nil
}

func (s BudgetScope) Matches(a Attribution) bool {
	switch s.Kind {
	case "account":
		return s.ID == ""
	case "project":
		return sameBudgetIdentity(s.ID, a.ProjectID)
	case "environment":
		return sameBudgetIdentity(s.ID, a.EnvironmentID)
	case "app":
		return sameBudgetIdentity(s.ID, a.AppID)
	case "job":
		return sameBudgetIdentity(s.ID, a.JobID)
	default:
		return false
	}
}

// Covers reports whether the scope counts an allocation: its own workload, or
// any user of a shared resource. A shared resource counts once and in full.
func (s BudgetScope) Covers(a Allocation) bool {
	if !a.Shared {
		return s.Matches(a.Attribution)
	}
	return s.Kind == "account" && s.ID == "" || slices.ContainsFunc(a.Users, s.Matches)
}

// CoverageKnown reports whether the scope can tell if it counts an allocation.
// A shared resource nobody uses is known to be outside every resource scope.
func (s BudgetScope) CoverageKnown(a Allocation) bool {
	if !a.Shared {
		return s.AttributionKnown(a.Attribution)
	}
	for _, user := range a.Users {
		// An app outside a project is known to be outside every project.
		if s.Kind == "environment" && user.ProjectID != "" && user.EnvironmentID == "" {
			return false
		}
	}
	return true
}

// AttributionKnown distinguishes usage outside a scope from usage whose
// membership is unknown. Jobs have no project/environment membership; app-wide
// synthetic capacity has no authoritative environment identity.
func (s BudgetScope) AttributionKnown(a Attribution) bool {
	switch s.Kind {
	case "account":
		return true
	case "app", "job":
		return a.AppID != "" || a.JobID != ""
	case "project":
		return a.ProjectID != "" || (a.JobID != "" && a.AppID == "")
	case "environment":
		return a.EnvironmentID != "" || (a.JobID != "" && a.AppID == "")
	default:
		return false
	}
}

func sameBudgetIdentity(scope, retained string) bool {
	if scope == "" || retained == "" {
		return false
	}
	if scope == retained {
		return true
	}
	a, err := uuid.Parse(scope)
	if err != nil {
		return false
	}
	b, err := uuid.Parse(retained)
	return err == nil && a == b
}

// BudgetAmount consumes allocations from one account/period, after the shared
// allowance was applied once. It never recomputes an allowance per scope.
func BudgetAmount(p BudgetSpec, costs []ContractCosts) (int64, error) {
	if err := ValidateBudget(p); err != nil {
		return 0, err
	}
	total := new(big.Int)
	for _, cost := range costs {
		if !slices.Contains(p.Meters, cost.Meter) {
			continue
		}
		for _, contract := range cost.Contracts {
			if contract.Price.Meter != cost.Meter || contract.Price.Currency != p.Currency {
				return 0, ErrInvalid
			}
			for _, allocation := range contract.Allocations {
				if !p.Scope.Covers(allocation) {
					continue
				}
				amount := allocation.NetMillicents
				if p.Basis == "gross_usage" {
					amount = allocation.GrossMillicents
				}
				if amount < 0 {
					return 0, ErrInvalid
				}
				total.Add(total, big.NewInt(amount))
			}
		}
	}
	if !total.IsInt64() {
		return 0, ErrOverflow
	}
	return total.Int64(), nil
}
