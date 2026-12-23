package operation

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/operations"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *Service) OperationStore(w http.ResponseWriter) (state.OperationStore, bool) {
	w.Header().Set("Cache-Control", "no-store")
	store, ok := s.Host.Store().(state.OperationStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("operation storage is unavailable"))
	}
	return store, ok
}

func WriteOperationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, state.ErrProductQuoteChanged):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "product_quote_changed", "Confirm current price", "the confirmed product terms have changed; refresh the assigned plan and confirm again before starting new work"))
	case errors.Is(err, state.ErrProductInvoiceOverdue):
		api.WriteProblem(w, productInvoiceOverdueProblem(err))
	case errors.Is(err, state.ErrProductPaymentMethodRequired):
		// The trial ended without a card on file and is not resolved yet
		// (ADR-20261022180921). No start was consumed.
		api.WriteProblem(w, api.NewProblem(http.StatusPaymentRequired, api.CodeProductPaymentMethodRequired, "Payment method required",
			"the trial has ended; add a payment method to keep this plan, or new work resumes on the plan that follows the trial"))
	case errors.Is(err, state.ErrProductAccess):
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "product_entitlement_denied", "Feature unavailable", "the assigned product plan does not permit this feature"))
	case errors.Is(err, state.ErrProductBindingUnavailable):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "product_operation_binding_unavailable", "Feature temporarily unavailable", "the feature requires its named Operation on one fully serving deployment; retry with the same key after deployment completes"))
	case errors.Is(err, state.ErrWorkflowPerformanceCohortChanged):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "workflow_performance_cohort_changed", "Workflow performance changed", "refresh the performance summary before opening its contributors"))
	case errors.Is(err, state.ErrNotFound):
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Operation not found", "the operation or definition is unavailable"))
	case errors.Is(err, state.ErrOperationRecoveryReceiptUnavailable):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "operation_recovery_receipt_unavailable", "Recovery acknowledgement unavailable", "this accepted recovery predates immutable decision receipts; inspect current work and preserve the original decision identity"))
	case errors.Is(err, state.ErrOperationExpired):
		api.WriteProblem(w, api.NewProblem(http.StatusGone, "operation_expired", "Operation expired", "the retained result expired; its identity remains reserved for the deduplication window"))
	case errors.Is(err, state.ErrOperationIdentityConflict):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "operation_identity_conflict", "Customer identity changed", "refresh the authenticated customer before resuming this submission"))
	case errors.Is(err, state.ErrOperationInputConflict):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "operation_input_conflict", "Conflicting submission", "this identity was already used with a different payload"))
	case errors.Is(err, state.ErrConflict), errors.Is(err, state.ErrOperationStaleAttempt), errors.Is(err, state.ErrWorkflowResumeConflict), errors.Is(err, state.ErrWorkflowResumeUnsafe), errors.Is(err, state.ErrWorkflowResumeUnavailable):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "operation_state_conflict", "Operation state changed", "refresh the operation before submitting this change"))
	case errors.Is(err, state.ErrOperationQuota):
		api.WriteProblem(w, api.OperationLimitProblem(err))
	case errors.Is(err, state.ErrOperationSignalUnexpected):
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, "operation_signal_unexpected", "Operation does not wait for this event", "the operation's workflow declares no event wait with this name"))
	case errors.Is(err, state.ErrOperationSignalConflict):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "operation_signal_conflict", "Signal ID reused", "this signal_id was already delivered with a different event or payload"))
	case errors.Is(err, state.ErrOperationNotActive):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "operation_not_active", "Operation has settled", "a settled operation takes no signals"))
	case errors.Is(err, state.ErrOperationLimitExceeded):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "operation_limit_exceeded", "Operation limit exceeded", "the operation's deadline has passed or its execution budget is spent; record an outcome instead of retrying"))
	case errors.Is(err, state.ErrPlatformTenantSuspended):
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Customer suspended", "resume this customer before accepting new execution"))
	case errors.Is(err, state.ErrInvalidArgument), errors.Is(err, state.ErrWorkflowInvalidInput):
		api.WriteProblem(w, api.ErrValidation("operation input or contract is invalid"))
	default:
		api.WriteProblem(w, api.ErrInternal("operation request failed"))
	}
}

// productInvoiceOverdueProblem names the due date and the provider's hosted
// invoice page of the statement holding the customer (ADR-20261018212918).
// No start was consumed.
func productInvoiceOverdueProblem(err error) *api.Problem {
	detail := "an invoice for this product is unpaid past its due date; new work resumes once it is paid"
	var overdue *state.ProductInvoiceOverdueError
	if errors.As(err, &overdue) {
		detail = "an invoice due " + overdue.DueAt.UTC().Format(time.DateOnly) + " is unpaid; new work resumes once it is paid"
		if link := api.ProviderHostedURL(overdue.HostedInvoiceURL); link != "" {
			detail += ": " + link
		}
	}
	return api.NewProblem(http.StatusPaymentRequired, api.CodeProductInvoiceOverdue, "Invoice overdue", detail)
}

// Canonicalization rejects duplicate members before typed decoding discards
// their evidence. Every new control body uses a bounded read and closed DTO.
func DecodeOperationBody(w http.ResponseWriter, r *http.Request, dst any, limit int) bool {
	if r.Body == nil {
		api.WriteProblem(w, api.ErrValidation("operation body is required"))
		return false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(limit)))
	if err != nil {
		var maximum *http.MaxBytesError
		if errors.As(err, &maximum) {
			api.WriteProblem(w, api.ErrRequestBodyTooLarge(int64(limit), int64(limit)+1))
		} else {
			api.WriteProblem(w, api.ErrValidation("operation body could not be read"))
		}
		return false
	}
	canonical, err := operations.CanonicalJSON(body)
	if err == nil {
		decoder := json.NewDecoder(bytes.NewReader(canonical))
		decoder.DisallowUnknownFields()
		err = decoder.Decode(dst)
	}
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("operation body must match the request contract"))
		return false
	}
	return true
}

func (s *Service) operationDefinitionDeployment(w http.ResponseWriter, r *http.Request, acct state.Account) (state.Deployment, bool) {
	app, ok := s.Host.LoadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return state.Deployment{}, false
	}
	dep, err := s.Host.Store().DeploymentByID(r.Context(), r.PathValue("deployment_id"))
	if err != nil || dep.AppID != app.ID {
		WriteOperationError(w, state.ErrNotFound)
		return state.Deployment{}, false
	}
	return dep, true
}

func (s *Service) PutOperationDefinition(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.OperationStore(w)
	if !ok {
		return
	}
	dep, ok := s.operationDefinitionDeployment(w, r, acct)
	if !ok {
		return
	}
	limits := api.MustLimitsFor(acct.Plan)
	if !limits.Operations.Allowed {
		WriteOperationError(w, state.NewOperationLimitError("plan_admission", 0, 1))
		return
	}
	var spec api.OperationDefinitionSpec
	if !DecodeOperationBody(w, r, &spec, api.OperationDefinitionBodyMaxBytes) {
		return
	}
	if !s.operationAdmissionOpen(w, acct.ID, dep.AppID, dep.Scope, "", spec) {
		return
	}
	if spec.Name == "" {
		spec.Name = r.PathValue("name")
	}
	if spec.Name != r.PathValue("name") {
		WriteOperationError(w, state.ErrInvalidArgument)
		return
	}
	def, err := store.PutOperationDefinition(r.Context(), state.OperationDefinition{AccountID: acct.ID, OperationDefinitionResponse: api.OperationDefinitionResponse{AppID: dep.AppID, Scope: dep.Scope, DeploymentID: dep.ID, ReleaseID: r.Header.Get(api.ReleaseHeader), Spec: spec}})
	if err != nil {
		WriteOperationError(w, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, def.OperationDefinitionResponse)
}

func (s *Service) ownedOperation(w http.ResponseWriter, r *http.Request, acct state.Account) (state.Operation, state.OperationStore, bool) {
	store, ok := s.OperationStore(w)
	if !ok {
		return state.Operation{}, nil, false
	}
	app, ok := s.Host.LoadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return state.Operation{}, nil, false
	}
	op, err := store.OperationByID(r.Context(), acct.ID, "", r.PathValue("id"))
	if err != nil {
		WriteOperationError(w, err)
		return state.Operation{}, nil, false
	}
	if op.AppID != app.ID {
		WriteOperationError(w, state.ErrNotFound)
		return state.Operation{}, nil, false
	}
	return op, store, true
}

func (s *Service) GetOperation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	op, _, ok := s.ownedOperation(w, r, acct)
	if ok {
		httpkit.WriteJSON(w, http.StatusOK, op.OperationResponse)
	}
}

func (s *Service) platformTenantSelfOperation(w http.ResponseWriter, r *http.Request, acct state.Account) (state.Operation, state.OperationStore, bool) {
	store, ok := s.OperationStore(w)
	if !ok {
		return state.Operation{}, nil, false
	}
	tenant, ok := httpkit.PlatformTenantSelfID(w, r)
	if !ok {
		return state.Operation{}, nil, false
	}
	op, err := store.OperationByID(r.Context(), acct.ID, tenant, r.PathValue("id"))
	if err != nil {
		WriteOperationError(w, err)
		return state.Operation{}, nil, false
	}
	return op, store, true
}

func (s *Service) GetPlatformTenantSelfOperation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	op, _, ok := s.readablePlatformTenantSelfOperation(w, r, acct)
	if ok {
		httpkit.WriteJSON(w, http.StatusOK, op.OperationResponse)
	}
}

func OperationEventsCursor(r *http.Request) (int64, error) {
	query := r.URL.Query()
	raw := r.Header.Get("Last-Event-ID")
	if query.Has("after") {
		raw = query.Get("after")
		if raw == "" {
			return 0, state.ErrInvalidArgument
		}
	} else if raw == "" {
		return 0, nil
	}
	after, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || after < 0 {
		return 0, state.ErrInvalidArgument
	}
	return after, nil
}

func (s *Service) GetPlatformTenantSelfOperationEvents(w http.ResponseWriter, r *http.Request, acct state.Account) {
	op, store, ok := s.readablePlatformTenantSelfOperation(w, r, acct)
	if !ok {
		return
	}
	after, err := OperationEventsCursor(r)
	if err != nil {
		WriteOperationError(w, err)
		return
	}
	if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		s.streamOperationEvents(w, r, op, store, after)
		return
	}
	page, err := store.OperationEvents(r.Context(), acct.ID, op.PlatformTenantID, op.ID, after, api.OperationEventsPageMax)
	if err != nil {
		WriteOperationError(w, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, page)
}

func (s *Service) StartPlatformTenantSelfOperation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	tenant, ok := httpkit.PlatformTenantSelfID(w, r)
	if !ok {
		return
	}
	var req api.OperationStartRequest
	if !DecodeOperationBody(w, r, &req, api.OperationSubmissionMaxBytes+api.OperationStartBodyOverheadBytes) {
		return
	}
	s.startTenantOperation(w, r, acct, tenant, req, productStart{})
}

// StartProductOperation preserves the separate scoped Operations preview gate.
func (s *Service) StartProductOperation(w http.ResponseWriter, r *http.Request, acct state.Account, req api.ProductStartRequest) {
	if !s.ProductControlEnabled && (s.ProductControlReleased == nil || !s.ProductControlReleased(acct.ID)) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "Product Control is unavailable"))
		return
	}
	tenant, ok := httpkit.PlatformTenantSelfID(w, r)
	if !ok {
		return
	}
	s.startTenantOperation(w, r, acct, tenant, api.OperationStartRequest{DefinitionID: req.DefinitionID, Input: req.Input},
		productStart{feature: req.Feature, enabled: true, quote: req.ExpectedQuote, maxUnits: req.MaxUnits})
}

// productStart carries a Product Control start's terms into admission.
type productStart struct {
	feature, quote string
	enabled        bool
	maxUnits       int64
}

func (s *Service) startTenantOperation(w http.ResponseWriter, r *http.Request, acct state.Account, tenant string, req api.OperationStartRequest, product productStart) {
	feature, productEnabled, quote := product.feature, product.enabled, product.quote
	store, ok := s.OperationStore(w)
	if !ok {
		return
	}
	def, err := store.OperationDefinitionByID(r.Context(), acct.ID, req.DefinitionID)
	if err != nil {
		WriteOperationError(w, err)
		return
	}
	if !s.operationAdmissionOpen(w, acct.ID, def.AppID, def.Scope, tenant, def.Spec) {
		return
	}
	admission := state.OperationAdmission{AccountID: acct.ID, PlatformTenantID: tenant, DefinitionID: req.DefinitionID, ExpectedIdentity: req.ExpectedIdentity, ExpectedScope: req.ExpectedScope, IdempotencyKey: r.Header.Get("Idempotency-Key"), Input: req.Input, ProductFeature: feature, ProductControlEnabled: productEnabled, ExpectedProductQuote: quote, RequireProductQuote: productEnabled, ProductMaxUnits: product.maxUnits}
	if identity, ok := authmw.ProductCustomerFromContext(r.Context()); ok && productEnabled {
		admission.ProductAuthOrganizationID, admission.ProductAuthApp, admission.ProductCustomerKeyID = identity.OrganizationID, identity.AuthApp, identity.KeyID
	}
	op, _, err := store.AdmitOperation(r.Context(), admission)
	if err != nil {
		WriteOperationError(w, err)
		return
	}
	path := "/v1/platform-tenant-self/customer-operations/" + op.ID
	if identity, ok := authmw.ProductCustomerFromContext(r.Context()); ok {
		path = "/v1/product-control/customer/" + url.PathEscape(identity.ProductSlug) + "/operations/" + op.ID
	}
	httpkit.WriteJSON(w, http.StatusAccepted, api.OperationAcceptedResponse{ID: op.ID, StatusURL: path, EventsURL: path + "/events"})
}

func (s *Service) CancelOperation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	op, store, ok := s.ownedOperation(w, r, acct)
	if ok {
		s.cancelScopedOperation(w, r, acct, op, store, "")
	}
}

func (s *Service) CancelPlatformTenantSelfOperation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	op, store, ok := s.platformTenantSelfOperation(w, r, acct)
	if ok {
		s.cancelScopedOperation(w, r, acct, op, store, op.PlatformTenantID)
	}
}

func (s *Service) cancelScopedOperation(w http.ResponseWriter, r *http.Request, acct state.Account, op state.Operation, store state.OperationStore, tenant string) {
	var req api.OperationCancellationRequest
	if !DecodeOperationBody(w, r, &req, api.OperationReportBodyMaxBytes) {
		return
	}
	got, err := store.CancelOperation(r.Context(), acct.ID, tenant, op.ID, req.ExpectedGeneration)
	if err != nil {
		WriteOperationError(w, err)
		return
	}
	s.cancelOperationChildren(r.Context(), store, acct.ID, tenant, op.ID)
	httpkit.WriteJSON(w, http.StatusOK, got.OperationResponse)
}

func operationBearer(r *http.Request) string {
	raw := r.Header.Get("Authorization")
	if len(raw) < 7 || !strings.EqualFold(raw[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(raw[7:])
}
