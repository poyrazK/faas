package state

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/productcontrol"
)

// The MemStore mirrors of the Product Control event triggers of
// 20261217100000200 (ADR-20261217075549). Callers hold m.mu.

// publishProductRunFinishedLocked mirrors publish_product_receipt_events:
// a receipt's resolution, with its charge before waivers and credits.
func (m *MemStore) publishProductRunFinishedLocked(operationID string, r productMemoryReceipt) {
	charge := int64(0)
	if r.resolvedState == api.OperationSucceeded {
		charge = r.receipt.ChargeMillicents()
	}
	data := map[string]any{"app_id": r.app, "tenant_id": r.tenant, "operation_id": operationID,
		"feature": r.receipt.Feature, "plan": r.receipt.Plan, "period": r.receipt.Period,
		"outcome": string(r.resolvedState), "currency": r.receipt.Currency, "charge_millicents": charge,
		"units": nil, "unit": nilIfEmpty(r.receipt.Unit), "customer_key_id": nilIfEmpty(r.receipt.CustomerKeyID),
		"finished_at": r.resolvedAt.UTC()}
	if r.receipt.MaxUnits > 0 {
		data["units"] = r.receipt.Units
	}
	m.publishProductEventLocked(r.account, r.app, api.ProductEventRunFinished, data, *r.resolvedAt)
}

// publishProductKeyEventLocked mirrors publish_product_key_events: a key
// created or rotated, or revoked. Never the key's name.
func (m *MemStore) publishProductKeyEventLocked(rec ProductCustomerKeyRecord, revoked bool, now time.Time) {
	k := rec.Key
	data := map[string]any{"app_id": rec.AppID, "tenant_id": k.TenantID, "key_id": k.ID, "prefix": k.Prefix}
	typ := api.ProductEventKeyRevoked
	switch {
	case revoked:
		data["revoked_by"], data["revoked_at"] = k.RevokedBy, k.RevokedAt.UTC()
	default:
		typ = api.ProductEventKeyCreated
		if k.ReplacesKeyID != "" {
			typ = api.ProductEventKeyRotated
		}
		permissions := make([]string, 0, len(k.Permissions))
		for _, p := range k.Permissions {
			permissions = append(permissions, string(p))
		}
		features := append([]string{}, k.Features...)
		data["permissions"], data["features"], data["expires_at"] = permissions, features, k.ExpiresAt.UTC()
		data["replaces_key_id"] = nilIfEmpty(k.ReplacesKeyID)
	}
	m.publishProductEventLocked(rec.AccountID, rec.AppID, typ, data, now)
}

// putProductDocumentLocked records a statement or credit note and mirrors
// publish_product_document_events. Never a credit's reason.
func (m *MemStore) putProductDocumentLocked(scope ProductBillingScope, doc api.ProductBillingDocument) {
	m.productLocked().documents[doc.ID] = productMemoryDocument{scope.AccountID, scope.AppID, doc}
	data := map[string]any{"app_id": scope.AppID, "tenant_id": doc.TenantID, "period": doc.Period,
		"currency": doc.Currency, "amount_millicents": doc.AmountMillicents}
	typ := api.ProductEventStatementIssued
	if doc.Kind == "statement" {
		data["statement_id"] = doc.ID
	} else {
		typ = api.ProductEventCreditIssued
		data["credit_id"], data["statement_id"], data["operation_id"] = doc.ID, nilIfEmpty(doc.StatementID), nilIfEmpty(doc.OperationID)
		data["target"] = productDocumentCreditTarget(doc)
	}
	m.publishProductEventLocked(scope.AccountID, scope.AppID, typ, data, doc.CreatedAt)
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ProductCapNotice is the first refusal in a month of a customer's start by
// a plan or key cap (ADR-20261217075549); recording it publishes
// product.cap_reached once.
type ProductCapNotice struct {
	ID, AccountID, AppID, TenantID, Feature, Kind, Period, CustomerKeyID string
	Limit                                                                int64
}

// productCapNoticeNamespace derives a notice's ID from what makes it the
// month's first, so a repeat refusal inserts nothing.
var productCapNoticeNamespace = uuid.MustParse("6f1d7c3a-2b8e-4c1f-9a57-0d3e5b8c4a21")

// productCapNoticeFor returns the notice a refused product admission
// records, or false when err is no product cap. A plan cap names no key.
func productCapNoticeFor(admission OperationAdmission, appID string, err error, now time.Time) (ProductCapNotice, bool) {
	var limit *OperationLimitError
	if admission.ProductFeature == "" || appID == "" || !errors.As(err, &limit) || !slices.Contains(api.ProductCapKinds, limit.Kind) {
		return ProductCapNotice{}, false
	}
	n := ProductCapNotice{AccountID: admission.AccountID, AppID: appID, TenantID: admission.PlatformTenantID,
		Feature: admission.ProductFeature, Kind: limit.Kind, Period: productcontrol.Period(now), Limit: limit.Limit}
	if strings.HasPrefix(limit.Kind, "product_key_") {
		if admission.ProductCustomerKeyID == "" {
			return ProductCapNotice{}, false
		}
		n.CustomerKeyID = admission.ProductCustomerKeyID
	}
	n.ID = uuid.NewSHA1(productCapNoticeNamespace, []byte(strings.Join([]string{n.AccountID, n.AppID, n.TenantID,
		n.Feature, n.Kind, n.Period, n.CustomerKeyID}, "|"))).String()
	return n, true
}

// recordProductCapNoticeLocked mirrors ProductControlRecordCapNotice and
// publish_product_cap_events.
func (m *MemStore) recordProductCapNoticeLocked(n ProductCapNotice, now time.Time) {
	d := m.productLocked()
	if _, seen := d.capNotices[n.ID]; seen {
		return
	}
	if d.capNotices == nil {
		d.capNotices = map[string]ProductCapNotice{}
	}
	d.capNotices[n.ID] = n
	m.publishProductEventLocked(n.AccountID, n.AppID, api.ProductEventCapReached, map[string]any{
		"app_id": n.AppID, "tenant_id": n.TenantID, "feature": n.Feature, "cap": n.Kind,
		"limit": n.Limit, "period": n.Period, "customer_key_id": nilIfEmpty(n.CustomerKeyID)}, now)
}
