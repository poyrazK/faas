package state

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/operations"
	"github.com/onebox-faas/faas/pkg/productcontrol"
)

// Product request identity survives a feature's definition/deployment changes.
// Domain separation prevents collision with legacy Operations request keys.
func productOperationKey(account, app, tenant, feature, key string) string {
	digest := operations.IdentityScope(account, app, "product-control", tenant, feature, key)
	return fmt.Sprintf("%x", sha256.Sum256([]byte("product-control/v1:"+digest)))
}

var ErrProductAccess = errors.New("state: Product Control entitlement denied")
var ErrProductQuoteChanged = errors.New("state: Product Control confirmed terms changed")
var ErrProductBindingUnavailable = errors.New("state: Product Control Operation binding unavailable")

// ErrProductMaxUnits refuses a start whose max_units is missing or out of
// range for a usage-priced feature, or given for any other
// (ADR-20261216100339).
var ErrProductMaxUnits = fmt.Errorf("%w: max_units is required, from 1 to %d, for a usage-priced feature and refused for any other", ErrInvalidArgument, api.ProductControlMaxUnitsPerStart)

// productMonthCounts are a customer's month of one feature at admission:
// starts, those during the trial, and a usage feature's units in use and
// included units used (ADR-20261216100339).
type productMonthCounts struct {
	starts, trialStarts, unitsInUse, includedUnitsUsed int64
	key                                                productKeyMonth
}

// productKeyMonth is the starting customer API key's caps and its own month
// of starts and units in use (ADR-20261216185411); id is empty for a session.
type productKeyMonth struct {
	id                          string
	monthlyStarts, monthlyUnits *int64
	starts, unitsInUse          int64
}

// productKeyAdmissible refuses a key that is no longer live or no longer
// the workspace's, so a revoke takes effect between auth and admission.
func productKeyAdmissible(rec ProductCustomerKeyRecord, op *Operation, now time.Time) error {
	if rec.AccountID != op.AccountID || rec.AppID != op.AppID || rec.Key.TenantID != op.PlatformTenantID || rec.Key.StateAt(now) != api.ProductCustomerKeyActive {
		return ErrProductAccess
	}
	return nil
}

func checkProductKeyCaps(k productKeyMonth, usage bool, maxUnits int64) error {
	if k.monthlyStarts != nil && k.starts >= *k.monthlyStarts {
		return NewOperationLimitError("product_key_monthly_starts", *k.monthlyStarts, k.starts+1)
	}
	if usage && k.monthlyUnits != nil && k.unitsInUse+maxUnits > *k.monthlyUnits {
		return NewOperationLimitError("product_key_monthly_units", *k.monthlyUnits, k.unitsInUse+maxUnits)
	}
	return nil
}

type ProductFeatureRequest struct {
	AccountID, AppID, TenantID, Feature, IdempotencyKey string
	Input                                               json.RawMessage
}

// ProductReceiptSnapshot reads the independent receipt and retained operation
// at one store boundary. Execution history is separately paginated.
type ProductReceiptSnapshot struct {
	api.ProductReceiptEvidence
	Operation *Operation
}

type ProductControlStore interface {
	PutProductCatalog(context.Context, string, string, api.ProductCatalogSpec) (api.ProductCatalog, error)
	GetProductCatalog(context.Context, string, string, string) (api.ProductCatalog, error)
	SetProductCustomer(context.Context, string, string, api.ProductCustomer) (api.ProductCustomer, error)
	GetProductCustomer(context.Context, string, string, string) (api.ProductCustomer, error)
	ProductCustomerByAuthOrganization(context.Context, string, string, string) (api.ProductCustomer, error)
	ListProductCustomers(context.Context, string, string, string) (api.ProductCustomersResponse, error)
	GetProductUsage(context.Context, string, string, string, string) (api.ProductUsage, error)
	ResolveProductFeature(context.Context, ProductFeatureRequest) (OperationDefinition, error)
	GetProductReceipt(context.Context, string, string, string) (ProductReceiptSnapshot, error)
	LookupProductSubmission(context.Context, ProductFeatureRequest) (api.OperationSubmissionLookupResponse, error)
}

func productFeatureGrant(catalog api.ProductCatalog, customer api.ProductCustomer, feature string) (api.ProductFeature, api.ProductFeatureGrant, error) {
	plan, exists := catalog.Spec.Plans[customer.Plan]
	grant, allowed := plan.Features[feature]
	f, bound := catalog.Spec.Features[feature]
	if customer.Suspended || !exists || !allowed || !bound {
		return api.ProductFeature{}, api.ProductFeatureGrant{}, ErrProductAccess
	}
	return f, grant, nil
}

func productGrant(catalog api.ProductCatalog, customer api.ProductCustomer, feature string, def OperationDefinition, enabled bool) (api.ProductFeatureGrant, error) {
	f, grant, err := productFeatureGrant(catalog, customer, feature)
	if err != nil || !enabled {
		return api.ProductFeatureGrant{}, ErrProductAccess
	}
	if f.Operation != nil {
		if f.Operation.Name != def.Spec.Name || f.Operation.Scope != def.Scope {
			return api.ProductFeatureGrant{}, ErrProductAccess
		}
	} else if f.DefinitionID != def.ID {
		return api.ProductFeatureGrant{}, ErrProductAccess
	}
	return grant, nil
}

// productReceipt prices a start: 0 during the customer's trial or within the
// grant's included starts, which count the month's starts outside the trial
// (ADR-20261021154511, ADR-20261021195901).
func productReceipt(catalog api.ProductCatalog, customer api.ProductCustomer, feature string, grant api.ProductFeatureGrant, starts, paid int64, op Operation, now time.Time) *api.ProductOperationReceipt {
	price, trial, _ := productcontrol.StartPrice(grant, customer, paid, now)
	evidence := &api.ProductAdmissionEvidence{DefinitionID: op.DefinitionID, DefinitionRevision: op.DefinitionRevision, DeploymentID: op.DeploymentID,
		ReleaseID: op.ReleaseID, Scope: op.Scope, Name: op.Name, MonthlyStarts: grant.MonthlyStarts, StartsBefore: starts, IncludedStarts: grant.IncludedStarts, Trial: trial}
	if customer.TrialEndsAt != nil {
		evidence.PaidStartsBefore = &paid
	}
	return &api.ProductOperationReceipt{Revision: catalog.Revision, Feature: feature, Plan: customer.Plan, Currency: catalog.Spec.Currency,
		Period: productcontrol.Period(now), UnitPriceMillicents: price, AdmittedAt: now, Admission: evidence}
}

// productTrialInMonth is the part of the customer's trial in now's UTC
// month, ok false when they do not overlap.
func productTrialInMonth(customer api.ProductCustomer, now time.Time) (from, until time.Time, ok bool) {
	return productTrialInPeriod(customer, productcontrol.Period(now))
}

func productTrialInPeriod(customer api.ProductCustomer, period string) (from, until time.Time, ok bool) {
	if customer.TrialStartsAt == nil || customer.TrialEndsAt == nil {
		return time.Time{}, time.Time{}, false
	}
	start, end := productMonthBounds(period)
	from, until = maxTime(customer.TrialStartsAt.UTC(), start), minTime(customer.TrialEndsAt.UTC(), end)
	return from, until, from.Before(until)
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func productCatalogError(err error) error { return fmt.Errorf("%w: %w", ErrInvalidArgument, err) }

func productUsageLines(lines map[string]api.ProductUsageLine) []api.ProductUsageLine {
	keys := make([]string, 0, len(lines))
	for key := range lines {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]api.ProductUsageLine, 0, len(keys))
	for _, key := range keys {
		out = append(out, lines[key])
	}
	return out
}

// Both stores call this inside the Operations admission transaction, after
// checking the independent Product Control idempotency namespace.
// starts are the month's starts of the feature; trialStarts those admitted
// during the customer's trial, which count toward no included starts.
func prepareProductReceipt(op *Operation, admission OperationAdmission, catalog api.ProductCatalog, customer api.ProductCustomer, grant api.ProductFeatureGrant, n productMonthCounts, now time.Time) error {
	starts, paid := n.starts, n.starts-n.trialStarts
	usage := catalog.Spec.Features[admission.ProductFeature].Usage
	if (usage != nil) != (admission.ProductMaxUnits != 0) || admission.ProductMaxUnits < 0 || admission.ProductMaxUnits > api.ProductControlMaxUnitsPerStart {
		return ErrProductMaxUnits
	}
	quote := productcontrol.Quote(op.AccountID, op.AppID, op.PlatformTenantID, admission.ProductFeature, catalog, customer, productcontrol.Period(now), paid, n.includedUnitsUsed, now)
	if (admission.RequireProductQuote || admission.ExpectedProductQuote != "") && admission.ExpectedProductQuote != quote {
		return ErrProductQuoteChanged
	}
	if starts >= grant.MonthlyStarts {
		return NewOperationLimitError("product_monthly_starts", grant.MonthlyStarts, starts+1)
	}
	if usage != nil && n.unitsInUse+admission.ProductMaxUnits > grant.MonthlyUnits {
		return NewOperationLimitError("product_usage_limit", grant.MonthlyUnits, n.unitsInUse+admission.ProductMaxUnits)
	}
	if err := checkProductKeyCaps(n.key, usage != nil, admission.ProductMaxUnits); err != nil {
		return err
	}
	op.ProductControl = productReceipt(catalog, customer, admission.ProductFeature, grant, starts, paid, *op, now)
	op.ProductControl.CustomerKeyID = n.key.id
	if usage != nil {
		reserveProductUnits(op.ProductControl, usage, grant, admission.ProductMaxUnits, n.includedUnitsUsed)
	}
	if admission.ExpectedProductQuote != "" {
		op.ProductControl.Admission.ConfirmedQuote = quote
	}
	return nil
}

// productUnitsInUse collects usage features' month for ProductUsage
// (ADR-20261216100339).
type productUnitsInUse struct{ inUse, included map[string]int64 }

func (u *productUnitsInUse) add(feature string, inUse, included int64) {
	if u.inUse == nil {
		u.inUse, u.included = map[string]int64{}, map[string]int64{}
	}
	u.inUse[feature] += inUse
	u.included[feature] += included
}

// reserveProductUnits records a usage start's reservation: max units, and
// included units from what the month has left, both free during a trial,
// which uses no included units (ADR-20261216100339).
func reserveProductUnits(r *api.ProductOperationReceipt, usage *api.ProductUsageMeter, grant api.ProductFeatureGrant, maxUnits, includedUsed int64) {
	r.MaxUnits, r.Unit, r.ResultField = maxUnits, usage.Unit, usage.ResultField
	if r.Admission != nil && r.Admission.Trial {
		return
	}
	r.UsagePriceMillicents = grant.UsagePriceMillicents
	r.IncludedUnits = min(maxUnits, max(0, grant.IncludedUnits-includedUsed))
}

// settleProductUnits bills a succeeded usage run from its result
// (ADR-20261216100339); a run that did not succeed bills none.
func settleProductUnits(r *api.ProductOperationReceipt, state api.OperationState, result json.RawMessage) {
	if state != api.OperationSucceeded {
		return
	}
	r.Units, r.UnitsReported, r.UnitsCapped, r.UsageAmountMillicents = productcontrol.SettleUnits(*r, result)
}

func validateProductCustomerIdentity(customer api.ProductCustomer) error {
	if customer.AuthOrganizationID == "" {
		return nil
	}
	id, err := uuid.Parse(customer.AuthOrganizationID)
	if err != nil || id == uuid.Nil || id.String() != customer.AuthOrganizationID {
		return ErrInvalidArgument
	}
	return nil
}
