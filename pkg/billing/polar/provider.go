// Package polar implements the Polar merchant-of-record billing provider.
// It deliberately uses Polar's documented REST API directly: the official Go
// SDK was archived, while the HTTP contract is small and stable enough for a
// focused provider facade.
package polar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/httpjson"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	productionBaseURL  = "https://api.polar.sh"
	sandboxBaseURL     = "https://sandbox-api.polar.sh"
	maxErrorBody       = 64 << 10
	maxResponseBody    = 4 << 20
	polarHTTPTimeout   = 20 * time.Second
	maxRequestAttempts = 3
	retryBaseDelay     = 100 * time.Millisecond
	bytesPerGiB        = int64(1 << 30)
)

// usageDedupe is the existing hourly push table exposed by state.Store. The
// table has a historical Stripe name, but its (account, hour) semantics are
// provider-neutral and exactly match Polar's event-push boundary.
type usageDedupe interface {
	HasStripePushHour(context.Context, string, time.Time) (bool, error)
	RecordStripePushHour(context.Context, string, time.Time) error
}

// Provider is the Polar implementation of billing.Provider.
type Provider struct {
	apiKey               string
	webhookSecret        string
	baseURL              string
	usageEvent           string
	meterID              string
	egressMode           string
	egressFrom           time.Time
	egressEvent          string
	egressMeterID        string
	egressPrice          int64
	egressIncluded       map[api.Plan]int64
	objectStorageMode    string
	objectStorageFrom    time.Time
	objectStorageEvent   string
	objectStorageMeterID string
	postgresMode         string
	postgresFrom         time.Time
	postgresHistoryFrom  time.Time
	postgresEvent        string
	postgresMeterID      string
	sandboxStorageMode   string
	sandboxStorageFrom   time.Time
	sandboxStorageEvent  string
	sandboxStorageMeter  string
	gpuLive              bool
	gpuFrom              time.Time
	gpuEvent             string
	gpuMeterID           string
	products             map[api.Plan]string
	successURL           string
	returnURL            string
	client               *http.Client
	log                  *slog.Logger
	dedupe               usageDedupe
	webhookTol           time.Duration
	now                  func() time.Time
	catalogMu            sync.RWMutex
	lastSyncAt           time.Time
}

var _ billing.Provider = (*Provider)(nil)
var _ billing.Classifier = (*Provider)(nil)
var _ billing.MeterUsageProvider = (*Provider)(nil)
var _ billing.MeterUsagePolicyProvider = (*Provider)(nil)
var _ billing.ObjectStorageLineItemSink = (*Provider)(nil)
var _ billing.CustomerBillingInfoProvider = (*Provider)(nil)
var _ billing.CustomerEmailUpdater = (*Provider)(nil)
var _ billing.CustomerDeleter = (*Provider)(nil)
var _ billing.ManagedPostgresChargeSink = (*Provider)(nil)

// PolarCapabilities returns the static capabilities of this provider.
func PolarCapabilities() billing.CapabilitySet {
	return billing.CapabilitySet(
		billing.CapHostedCheckout |
			billing.CapRefund |
			billing.CapUsageMetered |
			billing.CapSandbox,
	)
}

// NewProvider constructs a Polar provider for apid. The API key is required
// for both apid and meterd because checkout/customer setup and usage ingestion
// are authenticated API operations.
func NewProvider(cfg Config, log *slog.Logger) (*Provider, error) {
	return newProvider(cfg, log, nil)
}

// NewProviderWithDedupe constructs the meterd-side provider with the durable
// hourly dedupe gate supplied by state.Store.
func NewProviderWithDedupe(cfg Config, log *slog.Logger, dedupe usageDedupe) (*Provider, error) {
	return newProvider(cfg, log, dedupe)
}

func newProvider(cfg Config, log *slog.Logger, dedupe usageDedupe) (*Provider, error) {
	cfg.Defaults()
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, fmt.Errorf("polar: %w (set FAAS_POLAR_ACCESS_TOKEN)", ErrNoAPIKey)
	}
	if err := validateEgressConfig(cfg); err != nil {
		return nil, err
	}
	if err := validateObjectStorageConfig(cfg); err != nil {
		return nil, err
	}
	if err := validateManagedPostgresConfig(cfg); err != nil {
		return nil, err
	}
	if err := validateSandboxStorageConfig(cfg); err != nil {
		return nil, err
	}
	if err := validateGPUEndpointConfig(cfg); err != nil {
		return nil, err
	}
	egressFrom, _ := time.Parse(time.RFC3339, cfg.EgressBillingFrom)
	objectStorageFrom, _ := time.Parse(time.RFC3339, cfg.ObjectStorageBillingFrom)
	postgresFrom, _ := time.Parse(time.RFC3339, cfg.ManagedPostgresBillingFrom)
	sandboxStorageFrom, _ := time.Parse(time.RFC3339, cfg.SandboxStorageBillingFrom)
	gpuFrom, _ := time.Parse(time.RFC3339, cfg.GPUEndpointBillingFrom)
	var postgresHistoryFrom time.Time
	if cfg.ManagedPostgresHistoryBillingFrom != "" {
		postgresHistoryFrom, _ = time.Parse(time.RFC3339, cfg.ManagedPostgresHistoryBillingFrom)
	}
	if log == nil {
		log = slog.Default()
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = productionBaseURL
		if cfg.Sandbox {
			base = sandboxBaseURL
		}
	}
	return &Provider{
		apiKey:        cfg.APIKey,
		webhookSecret: cfg.WebhookSecret,
		baseURL:       base,
		usageEvent:    cfg.UsageEventName,
		meterID:       cfg.MeterID,
		egressMode:    cfg.EgressBillingMode,
		egressFrom:    egressFrom.UTC(),
		egressEvent:   cfg.EgressUsageEventName,
		egressMeterID: cfg.EgressMeterID,
		egressPrice:   cfg.EgressMillicentsPerGiB,
		egressIncluded: map[api.Plan]int64{
			api.PlanHobby: cfg.HobbyIncludedEgressGiB * bytesPerGiB,
			api.PlanPro:   cfg.ProIncludedEgressGiB * bytesPerGiB,
			api.PlanScale: cfg.ScaleIncludedEgressGiB * bytesPerGiB,
		},
		objectStorageMode:    cfg.ObjectStorageBillingMode,
		objectStorageFrom:    objectStorageFrom.UTC(),
		objectStorageEvent:   cfg.ObjectStorageUsageEventName,
		objectStorageMeterID: cfg.ObjectStorageMeterID,
		postgresMode:         cfg.ManagedPostgresBillingMode,
		postgresFrom:         postgresFrom.UTC(),
		postgresHistoryFrom:  postgresHistoryFrom.UTC(),
		postgresEvent:        cfg.ManagedPostgresUsageEventName,
		postgresMeterID:      cfg.ManagedPostgresMeterID,
		sandboxStorageMode:   cfg.SandboxStorageBillingMode,
		sandboxStorageFrom:   sandboxStorageFrom.UTC(),
		sandboxStorageEvent:  cfg.SandboxStorageUsageEventName,
		sandboxStorageMeter:  cfg.SandboxStorageMeterID,
		gpuLive:              cfg.GPUEndpointBillingMode == GPUEndpointBillingLive,
		gpuFrom:              gpuFrom.UTC(),
		gpuEvent:             cfg.GPUEndpointUsageEventName,
		gpuMeterID:           cfg.GPUEndpointMeterID,
		products: map[api.Plan]string{
			api.PlanHobby: cfg.HobbyProductID,
			api.PlanPro:   cfg.ProProductID,
			api.PlanScale: cfg.ScaleProductID,
		},
		successURL: cfg.SuccessURL,
		returnURL:  cfg.ReturnURL,
		client:     &http.Client{Timeout: polarHTTPTimeout},
		log:        log,
		dedupe:     dedupe,
		webhookTol: time.Duration(cfg.ToleranceSeconds) * time.Second,
		now:        time.Now,
	}, nil
}

func validateObjectStorageConfig(cfg Config) error {
	switch cfg.ObjectStorageBillingMode {
	case ObjectStorageBillingOff:
		return nil
	case ObjectStorageBillingShadow, ObjectStorageBillingLive:
	default:
		return fmt.Errorf("polar: invalid object storage billing mode %q (want off, shadow, or live)", cfg.ObjectStorageBillingMode)
	}
	effectiveFrom, err := time.Parse(time.RFC3339, cfg.ObjectStorageBillingFrom)
	_, utcOffset := effectiveFrom.Zone()
	if err != nil || utcOffset != 0 || !effectiveFrom.Equal(state.ObjectStoragePeriod(effectiveFrom)) {
		return errors.New("polar: object storage billing from must be an RFC3339 UTC-month boundary")
	}
	if strings.TrimSpace(cfg.ObjectStorageMeterID) == "" {
		return errors.New("polar: object storage meter id missing")
	}
	if cfg.ObjectStorageMeterID == cfg.MeterID || cfg.ObjectStorageMeterID == cfg.EgressMeterID {
		return errors.New("polar: object storage meter must be separate from compute and egress meters")
	}
	if strings.TrimSpace(cfg.ObjectStorageUsageEventName) == "" {
		return errors.New("polar: object storage usage event name is empty")
	}
	if cfg.ObjectStorageUsageEventName == cfg.UsageEventName || cfg.ObjectStorageUsageEventName == cfg.EgressUsageEventName {
		return errors.New("polar: object storage usage event must be separate from compute and egress usage events")
	}
	return nil
}

func validateManagedPostgresConfig(cfg Config) error {
	switch cfg.ManagedPostgresBillingMode {
	case ManagedPostgresBillingOff:
		return nil
	case ManagedPostgresBillingShadow, ManagedPostgresBillingLive:
	default:
		return fmt.Errorf("polar: invalid managed postgres billing mode %q (want off, shadow, or live)", cfg.ManagedPostgresBillingMode)
	}
	effectiveFrom, err := time.Parse(time.RFC3339, cfg.ManagedPostgresBillingFrom)
	_, utcOffset := effectiveFrom.Zone()
	if err != nil || utcOffset != 0 || !effectiveFrom.Equal(state.ObjectStoragePeriod(effectiveFrom)) {
		return errors.New("polar: managed postgres billing from must be an RFC3339 UTC-month boundary")
	}
	if cfg.ManagedPostgresHistoryBillingFrom != "" {
		historyFrom, err := time.Parse(time.RFC3339, cfg.ManagedPostgresHistoryBillingFrom)
		_, historyOffset := historyFrom.Zone()
		if err != nil || historyOffset != 0 || !historyFrom.Equal(state.ObjectStoragePeriod(historyFrom)) {
			return errors.New("polar: managed postgres history billing from must be an RFC3339 UTC-month boundary")
		}
	}
	if strings.TrimSpace(cfg.ManagedPostgresMeterID) == "" {
		return errors.New("polar: managed postgres meter id missing")
	}
	if slices.Contains([]string{cfg.MeterID, cfg.EgressMeterID, cfg.ObjectStorageMeterID}, cfg.ManagedPostgresMeterID) {
		return errors.New("polar: managed postgres meter must be separate from the compute, egress and object storage meters")
	}
	if strings.TrimSpace(cfg.ManagedPostgresUsageEventName) == "" {
		return errors.New("polar: managed postgres usage event name is empty")
	}
	if slices.Contains([]string{cfg.UsageEventName, cfg.EgressUsageEventName, cfg.ObjectStorageUsageEventName}, cfg.ManagedPostgresUsageEventName) {
		return errors.New("polar: managed postgres usage event must be separate from the other usage events")
	}
	return nil
}

// validateSandboxStorageConfig checks the paused sandbox storage charge
// settings (ADR-20261122132055 §8 amendment 2): off needs nothing; shadow and
// live need a UTC-month activation boundary and their own meter and event.
func validateSandboxStorageConfig(cfg Config) error {
	switch cfg.SandboxStorageBillingMode {
	case SandboxStorageBillingOff:
		return nil
	case SandboxStorageBillingShadow, SandboxStorageBillingLive:
	default:
		return fmt.Errorf("polar: invalid sandbox storage billing mode %q (want off, shadow, or live)", cfg.SandboxStorageBillingMode)
	}
	effectiveFrom, err := time.Parse(time.RFC3339, cfg.SandboxStorageBillingFrom)
	_, utcOffset := effectiveFrom.Zone()
	if err != nil || utcOffset != 0 || !effectiveFrom.Equal(state.ObjectStoragePeriod(effectiveFrom)) {
		return errors.New("polar: sandbox storage billing from must be an RFC3339 UTC-month boundary")
	}
	if strings.TrimSpace(cfg.SandboxStorageMeterID) == "" {
		return errors.New("polar: sandbox storage meter id missing")
	}
	if slices.Contains([]string{cfg.MeterID, cfg.EgressMeterID, cfg.ObjectStorageMeterID, cfg.ManagedPostgresMeterID}, cfg.SandboxStorageMeterID) {
		return errors.New("polar: sandbox storage meter must be separate from the compute, egress, object storage and managed postgres meters")
	}
	if strings.TrimSpace(cfg.SandboxStorageUsageEventName) == "" {
		return errors.New("polar: sandbox storage usage event name is empty")
	}
	if slices.Contains([]string{cfg.UsageEventName, cfg.EgressUsageEventName, cfg.ObjectStorageUsageEventName, cfg.ManagedPostgresUsageEventName}, cfg.SandboxStorageUsageEventName) {
		return errors.New("polar: sandbox storage usage event must be separate from the other usage events")
	}
	return nil
}

func validateEgressConfig(cfg Config) error {
	switch cfg.EgressBillingMode {
	case EgressBillingOff:
		return nil
	case EgressBillingShadow, EgressBillingLive:
	default:
		return fmt.Errorf("polar: invalid egress billing mode %q (want off, shadow, or live)", cfg.EgressBillingMode)
	}
	effectiveFrom, err := time.Parse(time.RFC3339, cfg.EgressBillingFrom)
	if err != nil || !effectiveFrom.Equal(effectiveFrom.UTC().Truncate(time.Hour)) {
		return errors.New("polar: egress billing from must be an RFC3339 UTC-hour boundary")
	}
	if strings.TrimSpace(cfg.EgressMeterID) == "" {
		return errors.New("polar: egress meter id missing")
	}
	if cfg.EgressMeterID == cfg.MeterID {
		return errors.New("polar: egress meter must be separate from compute meter")
	}
	if strings.TrimSpace(cfg.EgressUsageEventName) == "" {
		return errors.New("polar: egress usage event name is empty")
	}
	if cfg.EgressUsageEventName == cfg.UsageEventName {
		return errors.New("polar: egress usage event must be separate from compute usage event")
	}
	if cfg.EgressMillicentsPerGiB != api.EgressOverageMillicentsPerGiB {
		// The published rate, like compute's, is a limits.go constant
		// (ADR-20261103131742 amendment 2).
		return fmt.Errorf("polar: egress price must be the published %d cents per GiB (got %d millicents)", api.EgressOverageMillicentsPerGiB/api.MillicentsPerCent, cfg.EgressMillicentsPerGiB)
	}
	for plan, included := range map[api.Plan]int64{
		api.PlanHobby: cfg.HobbyIncludedEgressGiB,
		api.PlanPro:   cfg.ProIncludedEgressGiB,
		api.PlanScale: cfg.ScaleIncludedEgressGiB,
	} {
		if included <= 0 || included > math.MaxInt64/bytesPerGiB {
			return fmt.Errorf("polar: included egress for plan=%s must be a positive GiB value", plan)
		}
	}
	return nil
}

// WebhookTolerance returns the configured Standard Webhooks timestamp window.
func (p *Provider) WebhookTolerance() time.Duration {
	if p == nil || p.webhookTol <= 0 {
		return 5 * time.Minute
	}
	return p.webhookTol
}

// SetWebhookTolerance is kept parallel with the Paddle provider so the loader
// can configure either provider through the same optional surface.
func (p *Provider) SetWebhookTolerance(d time.Duration) {
	if p == nil {
		return
	}
	if d <= 0 {
		p.webhookTol = 0
		return
	}
	p.webhookTol = d
}

func (p *Provider) Capabilities() billing.CapabilitySet {
	caps := PolarCapabilities()
	if p != nil && strings.TrimSpace(p.meterID) != "" {
		caps |= billing.CapabilitySet(billing.CapUsageReconcile)
	}
	if p != nil && p.egressMode == EgressBillingLive {
		caps |= billing.CapabilitySet(billing.CapEgressUsage)
	}
	if p != nil && p.objectStorageMode == ObjectStorageBillingLive {
		caps |= billing.CapabilitySet(billing.CapObjectStorageUsage)
	}
	if p != nil && p.postgresMode == ManagedPostgresBillingLive {
		caps |= billing.CapabilitySet(billing.CapManagedPostgresUsage)
	}
	if p != nil && p.sandboxStorageMode == SandboxStorageBillingLive {
		caps |= billing.CapabilitySet(billing.CapSandboxStorageUsage)
	}
	return caps
}

// ManagedPostgresChargePolicy exposes the managed PostgreSQL overage rollout
// boundary to apid (ADR-20261031110037). Off returns ok=false.
func (p *Provider) ManagedPostgresChargePolicy() (billing.ManagedPostgresChargePolicy, bool) {
	if p == nil || p.postgresMode == ManagedPostgresBillingOff || p.postgresMode == "" {
		return billing.ManagedPostgresChargePolicy{}, false
	}
	return billing.ManagedPostgresChargePolicy{Provider: "polar", Live: p.postgresMode == ManagedPostgresBillingLive, EffectiveFrom: p.postgresFrom,
		HistoryFrom: p.postgresHistoryFrom}, true
}

// ObjectStorageLineItemPolicy exposes the object-storage rollout boundary to
// apid. Off returns ok=false, so merely deploying the code cannot acknowledge
// or publish any object-storage charges.
func (p *Provider) ObjectStorageLineItemPolicy() (billing.ObjectStorageLineItemPolicy, bool) {
	if p == nil || p.objectStorageMode == ObjectStorageBillingOff {
		return billing.ObjectStorageLineItemPolicy{}, false
	}
	mode := billing.MeterDeliveryShadow
	if p.objectStorageMode == ObjectStorageBillingLive {
		mode = billing.MeterDeliveryLive
	}
	return billing.ObjectStorageLineItemPolicy{
		Provider:      "polar",
		Mode:          mode,
		EffectiveFrom: p.objectStorageFrom,
	}, true
}

// SandboxStorageLineItemPolicy exposes the paused sandbox storage rollout
// policy (ADR-20261122132055 §8 amendment 2). Off returns ok=false.
func (p *Provider) SandboxStorageLineItemPolicy() (billing.SandboxStorageLineItemPolicy, bool) {
	if p == nil || p.sandboxStorageMode == "" || p.sandboxStorageMode == SandboxStorageBillingOff {
		return billing.SandboxStorageLineItemPolicy{}, false
	}
	mode := billing.MeterDeliveryShadow
	if p.sandboxStorageMode == SandboxStorageBillingLive {
		mode = billing.MeterDeliveryLive
	}
	return billing.SandboxStorageLineItemPolicy{Provider: "polar", Mode: mode, EffectiveFrom: p.sandboxStorageFrom}, true
}

// MeterUsagePolicy exposes the explicitly configured per-plan egress policy
// to meterd. Off returns ok=false, so merely upgrading the binary cannot start
// consuming or acknowledging egress windows.
func (p *Provider) MeterUsagePolicy(plan api.Plan, meter state.BillingMeter) (billing.MeterUsagePolicy, bool) {
	if p == nil || meter != state.BillingMeterEgress || p.egressMode == EgressBillingOff {
		return billing.MeterUsagePolicy{}, false
	}
	included, ok := p.egressIncluded[plan]
	if !ok {
		return billing.MeterUsagePolicy{}, false
	}
	mode := billing.MeterDeliveryShadow
	if p.egressMode == EgressBillingLive {
		mode = billing.MeterDeliveryLive
	}
	return billing.MeterUsagePolicy{
		Mode:              mode,
		EffectiveFrom:     p.egressFrom,
		IncludedQuantity:  included,
		UnitQuantity:      bytesPerGiB,
		MillicentsPerUnit: p.egressPrice,
	}, true
}

// UsageMode tells meterd to remove Gregale's included calendar-month quota
// before sending a Polar event. Polar's native credits reset on a customer's
// subscription cycle, while Gregale's plan contract resets on the UTC
// calendar month; using local net overage keeps both sides on the same period.
func (p *Provider) UsageMode() billing.UsageMode {
	return billing.UsageModeOverage
}

// ClassifyPushError satisfies billing.Classifier while keeping Polar's
// provider-specific error taxonomy in errors.go.
func (p *Provider) ClassifyPushError(err error) string {
	return ClassifyPushError(err)
}

// EnsurePlanProducts validates the operator-owned Polar catalog. Unlike
// Paddle/Stripe, creating a product here would be unsafe: the recurring
// product must already contain the metered price and meter configured in the
// Polar dashboard. The IDs are therefore explicit deployment configuration.
func (p *Provider) EnsurePlanProducts(ctx context.Context) error {
	if p == nil {
		return errors.New("polar: provider is nil")
	}
	for _, plan := range []api.Plan{api.PlanHobby, api.PlanPro, api.PlanScale} {
		if strings.TrimSpace(p.products[plan]) == "" {
			return fmt.Errorf("polar: product id missing for plan=%s", plan)
		}
	}
	if strings.TrimSpace(p.usageEvent) == "" {
		return errors.New("polar: usage event name is empty")
	}
	if strings.TrimSpace(p.meterID) == "" {
		return errors.New("polar: meter id missing; configure FAAS_POLAR_METER_ID")
	}
	if err := p.validateOrganization(ctx); err != nil {
		return err
	}
	if err := p.validateCatalog(ctx); err != nil {
		return err
	}
	p.catalogMu.Lock()
	stamp := time.Now().UTC()
	if p.now != nil {
		stamp = p.now().UTC()
	}
	p.lastSyncAt = stamp
	p.catalogMu.Unlock()
	return nil
}

// catalogOrganization is the access token's Polar organization. apid's plan
// changes, the usage pusher and reconciliation each follow one subscription
// per customer; Polar enforces that only while the organization disallows
// multiple subscriptions, a dashboard setting (ADR-20261029180000).
type catalogOrganization struct {
	ID                   string `json:"id"`
	SubscriptionSettings struct {
		AllowMultipleSubscriptions *bool  `json:"allow_multiple_subscriptions"`
		ProrationBehavior          string `json:"proration_behavior"`
	} `json:"subscription_settings"`
	CustomerPortalSettings struct {
		Subscription struct {
			UpdatePlan *bool `json:"update_plan"`
		} `json:"subscription"`
	} `json:"customer_portal_settings"`
}

// prorationInvoice is the organization proration that charges a plan change
// made in the customer portal when it is made (ADR-20261031090658). With
// "prorate" the portal grants the larger plan at once and leaves the charge
// for the next renewal, which a cancellation may never reach. apid's own
// plan changes set their proration per request.
const prorationInvoice = "invoice"

// validateOrganization refuses an organization that lets one customer hold
// several subscriptions, so a second checkout can never bill a customer twice,
// or that defers the charge for a portal upgrade to the next renewal.
func (p *Provider) validateOrganization(ctx context.Context) error {
	var page struct {
		Items []catalogOrganization `json:"items"`
	}
	if err := p.doJSON(ctx, http.MethodGet, "/v1/organizations/", nil, &page, ""); err != nil {
		return fmt.Errorf("polar: validate organization: %w", err)
	}
	if len(page.Items) != 1 {
		return fmt.Errorf("polar: validate organization: the access token sees %d organizations, want exactly its own", len(page.Items))
	}
	org := page.Items[0]
	if allow := org.SubscriptionSettings.AllowMultipleSubscriptions; allow == nil || *allow {
		return fmt.Errorf("polar: organization %s allows multiple subscriptions per customer; turn it off in the Polar dashboard (Settings, Subscriptions) before billing starts", org.ID)
	}
	if got := org.SubscriptionSettings.ProrationBehavior; got != prorationInvoice {
		return fmt.Errorf("polar: organization %s prorates plan changes as %q; set proration to %q (invoice immediately) in the Polar dashboard (Settings, Subscriptions) before billing starts", org.ID, got, prorationInvoice)
	}
	// A portal plan switch skips apid's plan checks, and with invoice
	// proration an upgrade and a downgrade back cost almost nothing, so a
	// customer could keep a larger plan's apps on a smaller plan's fee
	// (ADR-20261103131742). apid changes plans itself.
	if update := org.CustomerPortalSettings.Subscription.UpdatePlan; update == nil || *update {
		return fmt.Errorf("polar: organization %s lets customers change plans in the customer portal; turn it off in the Polar dashboard (Settings, Customer portal) before billing starts", org.ID)
	}
	return nil
}

// validateCatalog confirms that the configured dashboard-owned resources
// exist in the selected Polar environment. The provider intentionally does
// not create or mutate catalog resources, but accepting a typo here would
// otherwise defer a broken deployment to the first customer checkout.
type catalogProduct struct {
	ID                     string           `json:"id"`
	RecurringInterval      string           `json:"recurring_interval"`
	RecurringIntervalCount int              `json:"recurring_interval_count"`
	IsRecurring            bool             `json:"is_recurring"`
	IsArchived             bool             `json:"is_archived"`
	Prices                 []catalogPrice   `json:"prices"`
	Benefits               []catalogBenefit `json:"benefits"`
}

type catalogPrice struct {
	AmountType    string `json:"amount_type"`
	PriceCurrency string `json:"price_currency"`
	PriceAmount   int64  `json:"price_amount"`
	UnitAmount    string `json:"unit_amount"`
	MeterID       string `json:"meter_id"`
	IsArchived    bool   `json:"is_archived"`
	CapAmount     *int64 `json:"cap_amount"`
}

type catalogBenefit struct {
	Type      string `json:"type"`
	IsDeleted bool   `json:"is_deleted"`
}

type catalogMeter struct {
	ID          string             `json:"id"`
	Unit        string             `json:"unit"`
	ArchivedAt  *time.Time         `json:"archived_at"`
	Filter      catalogFilter      `json:"filter"`
	Aggregation catalogAggregation `json:"aggregation"`
}

type catalogFilter struct {
	Conjunction string            `json:"conjunction"`
	Clauses     []json.RawMessage `json:"clauses"`
}

type catalogAggregation struct {
	Func     string `json:"func"`
	Property string `json:"property"`
}

func (p *Provider) validateCatalog(ctx context.Context) error {
	validateEgressMeter := false
	validateObjectStorageMeter := false
	validatePostgresMeter := false
	validateSandboxStorageMeter := false
	for plan, productID := range p.products {
		var product catalogProduct
		path := "/v1/products/" + url.PathEscape(productID)
		if err := p.doJSON(ctx, http.MethodGet, path, nil, &product, ""); err != nil {
			return fmt.Errorf("polar: validate %s product %q: %w", plan, productID, err)
		}
		if product.ID == "" {
			return fmt.Errorf("polar: validate %s product %q returned empty id", plan, productID)
		}
		if product.ID != productID {
			return fmt.Errorf("polar: validate %s product %q returned mismatched id %q", plan, productID, product.ID)
		}
		if product.IsArchived || !product.IsRecurring || product.RecurringInterval != "month" || product.RecurringIntervalCount != 1 {
			return fmt.Errorf("polar: validate %s product %q requires an active monthly recurring product", plan, productID)
		}

		fixed, computeMetered, egressMetered, objectStorageMetered, postgresMetered, sandboxStorageMetered, gpuMetered := 0, 0, 0, 0, 0, 0, 0
		expectedFixedCents := billing.PlanMonthlyMillicents(plan) / api.MillicentsPerCent
		for _, price := range product.Prices {
			if price.IsArchived {
				continue
			}
			switch price.AmountType {
			case "fixed":
				fixed++
				if price.PriceCurrency != api.BillingCurrencyLower || price.PriceAmount != expectedFixedCents {
					return fmt.Errorf("polar: validate %s product %q fixed price must be %s %d cents", plan, productID, api.BillingCurrency, expectedFixedCents)
				}
			case "metered_unit":
				if price.CapAmount != nil {
					return fmt.Errorf("polar: validate %s product %q metered price must not have a cap", plan, productID)
				}
				switch price.MeterID {
				case p.meterID:
					computeMetered++
					if price.PriceCurrency != api.BillingCurrencyLower || !decimalEquals(price.UnitAmount, billing.PlanOverageMillicentsPerGBHour()/api.MillicentsPerCent) {
						return fmt.Errorf("polar: validate %s product %q compute price must be %s %d cents per unit (GB-RAM-hour) on meter %q", plan, productID, api.BillingCurrency, billing.PlanOverageMillicentsPerGBHour()/api.MillicentsPerCent, p.meterID)
					}
				case p.egressMeterID:
					egressMetered++
					validateEgressMeter = true
					if p.egressPrice <= 0 || p.egressPrice%api.MillicentsPerCent != 0 {
						return fmt.Errorf("polar: validate %s product %q egress price is attached without a valid configured price", plan, productID)
					}
					wantCents := p.egressPrice / api.MillicentsPerCent
					if price.PriceCurrency != api.BillingCurrencyLower || !decimalEquals(price.UnitAmount, wantCents) {
						return fmt.Errorf("polar: validate %s product %q egress price must be %s %d cents per GiB on meter %q", plan, productID, api.BillingCurrency, wantCents, p.egressMeterID)
					}
				case p.objectStorageMeterID:
					objectStorageMetered++
					validateObjectStorageMeter = true
					if price.PriceCurrency != api.BillingCurrencyLower || !decimalEqualsRatio(price.UnitAmount, 1, api.MillicentsPerCent) {
						return fmt.Errorf("polar: validate %s product %q object storage price must be %s 0.001 cents per charge millicent on meter %q", plan, productID, api.BillingCurrency, p.objectStorageMeterID)
					}
				case p.postgresMeterID:
					postgresMetered++
					validatePostgresMeter = true
					if price.PriceCurrency != api.BillingCurrencyLower || !decimalEqualsRatio(price.UnitAmount, 1, api.MillicentsPerCent) {
						return fmt.Errorf("polar: validate %s product %q managed postgres price must be %s 0.001 cents per charge millicent on meter %q", plan, productID, api.BillingCurrency, p.postgresMeterID)
					}
				case p.sandboxStorageMeter:
					sandboxStorageMetered++
					validateSandboxStorageMeter = true
					if price.PriceCurrency != api.BillingCurrencyLower || !decimalEqualsRatio(price.UnitAmount, 1, api.MillicentsPerCent) {
						return fmt.Errorf("polar: validate %s product %q sandbox storage price must be %s 0.001 cents per charge millicent on meter %q", plan, productID, api.BillingCurrency, p.sandboxStorageMeter)
					}
				case p.gpuMeterID:
					gpuMetered++
					if price.PriceCurrency != api.BillingCurrencyLower || !decimalEqualsRatio(price.UnitAmount, 1, api.MillicentsPerCent) {
						return fmt.Errorf("polar: validate %s product %q GPU endpoint price must be %s 0.001 cents per charge millicent on meter %q", plan, productID, api.BillingCurrency, p.gpuMeterID)
					}
				default:
					return fmt.Errorf("polar: validate %s product %q has an unexpected metered price on meter %q", plan, productID, price.MeterID)
				}
			default:
				return fmt.Errorf("polar: validate %s product %q has unsupported active price type %q", plan, productID, price.AmountType)
			}
		}
		validEgressCount := egressMetered == 1
		if p.egressMode == EgressBillingOff {
			validEgressCount = egressMetered <= 1
		}
		validObjectStorageCount := objectStorageMetered == 1
		if p.objectStorageMode == ObjectStorageBillingOff {
			validObjectStorageCount = objectStorageMetered <= 1
		}
		validPostgresCount := postgresMetered == 1
		if p.postgresMode == ManagedPostgresBillingOff || p.postgresMode == "" {
			validPostgresCount = postgresMetered <= 1
		}
		// Sandbox storage (ADR-20261122132055 §8 amendment 2): shadow and live
		// need the price, because shadow is the dry run for live.
		validSandboxStorageCount := sandboxStorageMetered == 1
		if p.sandboxStorageMode == SandboxStorageBillingOff || p.sandboxStorageMode == "" {
			validSandboxStorageCount = sandboxStorageMetered <= 1
		}
		if gpuMetered > 1 || (p.gpuLive && gpuMetered != 1) {
			return fmt.Errorf("polar: validate %s product %q requires one GPU endpoint price on meter %q", plan, productID, p.gpuMeterID)
		}
		if fixed != 1 || computeMetered != 1 || !validEgressCount || !validObjectStorageCount || !validPostgresCount || !validSandboxStorageCount {
			return fmt.Errorf("polar: validate %s product %q requires one fixed price, one compute price, and one price for each enabled secondary meter", plan, productID)
		}
		for _, benefit := range product.Benefits {
			if !benefit.IsDeleted && benefit.Type == "meter_credit" {
				return fmt.Errorf("polar: validate %s product %q must not attach meter credits; Gregale sends net calendar-month overage", plan, productID)
			}
		}
	}
	if err := p.validateMeter(ctx, p.meterID, p.usageEvent, "gb_ram_hours"); err != nil {
		return err
	}
	if validateEgressMeter {
		if err := p.validateMeter(ctx, p.egressMeterID, p.egressEvent, "egress_gib"); err != nil {
			return err
		}
	}
	if validateObjectStorageMeter {
		if err := p.validateMeter(ctx, p.objectStorageMeterID, p.objectStorageEvent, "charge_millicents"); err != nil {
			return err
		}
	}
	if validatePostgresMeter {
		if err := p.validateMeter(ctx, p.postgresMeterID, p.postgresEvent, "charge_millicents"); err != nil {
			return err
		}
	}
	if p.gpuLive {
		if err := p.validateMeter(ctx, p.gpuMeterID, p.gpuEvent, "charge_millicents"); err != nil {
			return err
		}
	}
	if validateSandboxStorageMeter {
		if err := p.validateMeter(ctx, p.sandboxStorageMeter, p.sandboxStorageEvent, "charge_millicents"); err != nil {
			return err
		}
	}
	return nil
}

func (p *Provider) validateMeter(ctx context.Context, meterID, eventName, property string) error {
	var meter catalogMeter
	path := "/v1/meters/" + url.PathEscape(meterID)
	if err := p.doJSON(ctx, http.MethodGet, path, nil, &meter, ""); err != nil {
		return fmt.Errorf("polar: validate meter %q: %w", meterID, err)
	}
	if meter.ID != meterID {
		return fmt.Errorf("polar: validate meter %q returned mismatched id %q", meterID, meter.ID)
	}
	if meter.ArchivedAt != nil || meter.Unit != "scalar" || meter.Aggregation.Func != "sum" || meter.Aggregation.Property != property {
		return fmt.Errorf("polar: validate meter %q must be an active scalar sum of %s", meterID, property)
	}
	if !filterHasEventClause(meter.Filter, eventName) {
		return fmt.Errorf("polar: validate meter %q must filter event name %q", meterID, eventName)
	}
	return nil
}

func decimalEquals(value string, want int64) bool {
	return decimalEqualsRatio(value, want, 1)
}

func decimalEqualsRatio(value string, numerator, denominator int64) bool {
	ratio, ok := new(big.Rat).SetString(strings.TrimSpace(value))
	return ok && ratio.Cmp(big.NewRat(numerator, denominator)) == 0
}

func filterHasEventClause(filter catalogFilter, eventName string) bool {
	for _, raw := range filter.Clauses {
		var clause struct {
			Property string `json:"property"`
			Operator string `json:"operator"`
			Value    any    `json:"value"`
		}
		if json.Unmarshal(raw, &clause) == nil && clause.Property == "name" && clause.Operator == "eq" && clause.Value == eventName {
			return true
		}
		var nested catalogFilter
		if json.Unmarshal(raw, &nested) == nil && filterHasEventClause(nested, eventName) {
			return true
		}
	}
	return false
}

type customerResponse struct {
	ID         string `json:"id"`
	ExternalID string `json:"external_id"`
}

// CreateCustomer gets the existing Polar customer by external ID before
// creating one. This makes retries safe even though the customer-create API
// does not expose a provider-specific idempotency key in its public contract.
func (p *Provider) CreateCustomer(ctx context.Context, acct state.Account) (string, error) {
	if acct.ID == "" {
		return "", errors.New("polar: CreateCustomer requires account ID")
	}
	if strings.TrimSpace(acct.Email) == "" {
		return "", errors.New("polar: CreateCustomer requires acct.Email")
	}
	if acct.ProviderCustomerID != "" {
		return acct.ProviderCustomerID, nil
	}
	var existing customerResponse
	err := p.doJSON(ctx, http.MethodGet, "/v1/customers/external/"+url.PathEscape(acct.ID), nil, &existing, "")
	if err == nil && existing.ID != "" {
		return existing.ID, nil
	}
	if err != nil && !hasStatus(err, http.StatusNotFound) {
		return "", fmt.Errorf("polar: get customer account=%s: %w", acct.ID, err)
	}
	body := map[string]any{
		"email":       acct.Email,
		"external_id": acct.ID,
		"metadata": map[string]any{
			"faas_account_id": acct.ID,
		},
	}
	if name := strings.TrimSpace(acct.BusinessName); name != "" {
		body["name"] = name
	}
	var created customerResponse
	if err := p.doJSON(ctx, http.MethodPost, "/v1/customers", body, &created, "faas-customer-"+acct.ID); err != nil {
		// A concurrent creator can win between GET and POST. Re-read the
		// external-ID endpoint before surfacing the create error.
		if getErr := p.doJSON(ctx, http.MethodGet, "/v1/customers/external/"+url.PathEscape(acct.ID), nil, &existing, ""); getErr == nil && existing.ID != "" {
			return existing.ID, nil
		}
		if emailTaken(err) {
			// Polar keeps one customer per email (ADR-20261103131742).
			return "", p.emailInUse(ctx, acct.Email, err)
		}
		return "", fmt.Errorf("polar: create customer account=%s: %w", acct.ID, err)
	}
	if created.ID == "" {
		return "", fmt.Errorf("polar: create customer account=%s returned empty ID", acct.ID)
	}
	p.log.Info("polar: customer created", "account", acct.ID, "customer_id", created.ID)
	return created.ID, nil
}

// emailTaken reports Polar's validation error for a customer email another
// customer of the organization already holds.
func emailTaken(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusUnprocessableEntity &&
		strings.Contains(strings.ToLower(apiErr.Body), "email address already exists")
}

// emailInUse looks up the customer holding email, so the caller can tell a
// deleted subject's leftover customer from a live one.
func (p *Provider) emailInUse(ctx context.Context, email string, cause error) error {
	inUse := &billing.CustomerEmailInUseError{Email: email}
	var page struct {
		Items []customerResponse `json:"items"`
	}
	if err := p.doJSON(ctx, http.MethodGet, "/v1/customers/?email="+url.QueryEscape(email), nil, &page, ""); err != nil {
		return fmt.Errorf("polar: find customer holding a billing email: %w (after %w)", err, cause)
	}
	if len(page.Items) > 0 {
		inUse.CustomerID, inUse.ExternalID = page.Items[0].ID, page.Items[0].ExternalID
	}
	return inUse
}

// UpdateCustomerEmail moves the subject's Polar customer to its current
// billing email (ADR-20261103131742). Polar sends receipts there and lets
// whoever reads it sign in to its customer portal, so an organization's
// billing email must follow the organization, not a former member.
func (p *Provider) UpdateCustomerEmail(ctx context.Context, acct state.Account) error {
	if acct.ProviderCustomerID == "" {
		return fmt.Errorf("polar: account %s has no provider customer", acct.ID)
	}
	if strings.TrimSpace(acct.Email) == "" {
		return errors.New("polar: UpdateCustomerEmail requires acct.Email")
	}
	path := "/v1/customers/" + url.PathEscape(acct.ProviderCustomerID)
	if err := p.doJSON(ctx, http.MethodPatch, path, map[string]any{"email": acct.Email}, nil, "faas-customer-email-"+acct.ID+"-"+acct.Email); err != nil {
		if emailTaken(err) {
			return p.emailInUse(ctx, acct.Email, err)
		}
		return fmt.Errorf("polar: update customer email account=%s: %w", acct.ID, err)
	}
	return nil
}

// DeleteCustomer deletes a Polar customer whose Gregale subject no longer
// exists, which frees its email (sandbox probe 2026-11-03). Polar cancels the
// customer's subscriptions with it; the caller deletes only a customer whose
// subject is gone, whose subscription ended with it.
func (p *Provider) DeleteCustomer(ctx context.Context, customerID string) error {
	if strings.TrimSpace(customerID) == "" {
		return errors.New("polar: DeleteCustomer requires a customer ID")
	}
	if err := p.doJSON(ctx, http.MethodDelete, "/v1/customers/"+url.PathEscape(customerID), nil, nil, "faas-customer-delete-"+customerID); err != nil && !hasStatus(err, http.StatusNotFound) {
		return fmt.Errorf("polar: delete customer %s: %w", customerID, err)
	}
	return nil
}

// SyncCustomerBillingInfo gives the account's Polar customer its business
// name, which Polar prints on invoices (ADR-20261031090658). Polar keeps a
// structured billing address with a country and validates a tax ID against
// that country, so Gregale's free-form address and tax ID are not sent: the
// customer enters them at checkout or in the customer portal. An empty
// business name leaves the customer's name as it is.
func (p *Provider) SyncCustomerBillingInfo(ctx context.Context, acct state.Account) error {
	if acct.ProviderCustomerID == "" {
		return fmt.Errorf("polar: account %s has no provider customer", acct.ID)
	}
	name := strings.TrimSpace(acct.BusinessName)
	if name == "" {
		return nil
	}
	path := "/v1/customers/" + url.PathEscape(acct.ProviderCustomerID)
	if err := p.doJSON(ctx, http.MethodPatch, path, map[string]any{"name": name}, nil, "faas-customer-name-"+acct.ID); err != nil {
		return fmt.Errorf("polar: update customer name account=%s: %w", acct.ID, err)
	}
	return nil
}

type usageEvent struct {
	ExternalID         string         `json:"external_id,omitempty"`
	Name               string         `json:"name"`
	ExternalCustomerID string         `json:"external_customer_id"`
	Metadata           map[string]any `json:"metadata"`
	Timestamp          string         `json:"timestamp,omitempty"`
}

type ingestRequest struct {
	Events []usageEvent `json:"events"`
}

type ingestResponse struct {
	Inserted   int `json:"inserted"`
	Duplicates int `json:"duplicates"`
}

// PushUsageRecord sends one immutable Polar event for the meterd window.
// For the production pusher, mbSeconds is already the net calendar-month
// overage selected by the UsageMode contract. Polar meters sum
// metadata.gb_ram_hours, while mb_seconds remains in the event for exact
// local reconciliation and operator auditability.
//
// The event is timestamped when it is sent, not at the window start: Polar
// buckets events by timestamp into the meter period between two resets (the
// subscription start and each renewal), so a backdated event can land in a
// period whose usage line Polar has already computed. The window stays in
// metadata and in the external ID, which is what deduplicates retries.
func (p *Provider) PushUsageRecord(ctx context.Context, acct state.Account, hour time.Time, mbSeconds int64) error {
	if mbSeconds < 0 {
		return fmt.Errorf("polar: %w (account=%s)", ErrNegativeMBSeconds, acct.ID)
	}
	if mbSeconds == 0 || acct.ProviderCustomerID == "" {
		return nil
	}
	window := hour.UTC().Truncate(time.Hour)
	if p.dedupe != nil {
		dup, err := p.dedupe.HasStripePushHour(ctx, acct.ID, window)
		if err != nil {
			return fmt.Errorf("polar: usage dedupe check account=%s hour=%s: %w", acct.ID, window.Format(time.RFC3339), err)
		}
		if dup {
			return nil
		}
	}
	quantity := float64(mbSeconds) / float64(billing.SecondsPerGBHour)
	body := ingestRequest{Events: []usageEvent{{
		ExternalID:         fmt.Sprintf("faas-usage-%s-%s", acct.ID, window.Format(time.RFC3339)),
		Name:               p.usageEvent,
		ExternalCustomerID: acct.ID,
		Metadata: map[string]any{
			"faas_account_id":      acct.ID,
			"provider_customer_id": acct.ProviderCustomerID,
			"window_start":         window.Format(time.RFC3339),
			"mb_seconds":           mbSeconds,
			"gb_ram_hours":         quantity,
		},
		Timestamp: p.deliveryTimestamp(),
	}}}
	var result ingestResponse
	idem := fmt.Sprintf("faas-usage-%s-%s", acct.ID, window.Format(time.RFC3339))
	if err := p.doJSON(ctx, http.MethodPost, "/v1/events/ingest", body, &result, idem); err != nil {
		return fmt.Errorf("polar: ingest usage account=%s hour=%s: %w", acct.ID, window.Format(time.RFC3339), err)
	}
	if result.Inserted == 0 && result.Duplicates == 0 {
		return fmt.Errorf("polar: ingest usage account=%s hour=%s returned no inserted or duplicate events", acct.ID, window.Format(time.RFC3339))
	}
	if p.dedupe != nil {
		if err := p.dedupe.RecordStripePushHour(ctx, acct.ID, window); err != nil {
			return fmt.Errorf("polar: usage dedupe record account=%s hour=%s: %w", acct.ID, window.Format(time.RFC3339), err)
		}
	}
	return nil
}

// StampsUsageAtDelivery reports that Polar totals usage by delivery time
// (billing.DeliveryTimeStamper), which the billing reconciler compares with
// meterd's delivery ledger.
func (p *Provider) StampsUsageAtDelivery() bool { return true }

// deliveryTimestamp stamps a usage event with the time it is sent, so Polar
// bills it in the subscription cycle that is open when it arrives
// (ADR-20261028101500).
func (p *Provider) deliveryTimestamp() string {
	now := time.Now
	if p.now != nil {
		now = p.now
	}
	return now().UTC().Truncate(time.Second).Format(time.RFC3339)
}

// PushMeterUsageRecord delivers canonical egress bytes to the separate Polar
// meter. Like compute, the event is stamped when it is sent. The method fails closed unless live mode granted CapEgressUsage; shadow
// mode is consumed entirely by meterd and never reaches this boundary.
func (p *Provider) PushMeterUsageRecord(ctx context.Context, acct state.Account, hour time.Time, meter state.BillingMeter, quantity int64) error {
	if meter != state.BillingMeterEgress {
		return fmt.Errorf("polar: unsupported usage meter %q", meter)
	}
	if p == nil || p.egressMode != EgressBillingLive || !p.Capabilities().Has(billing.CapEgressUsage) {
		return errors.New("polar: egress usage delivery is not live")
	}
	if quantity < 0 {
		return fmt.Errorf("polar: egress quantity must be non-negative (account=%s)", acct.ID)
	}
	if quantity == 0 || acct.ProviderCustomerID == "" {
		return nil
	}
	window := hour.UTC().Truncate(time.Hour)
	externalID := fmt.Sprintf("faas-egress-%s-%s", acct.ID, window.Format(time.RFC3339))
	body := ingestRequest{Events: []usageEvent{{
		ExternalID:         externalID,
		Name:               p.egressEvent,
		ExternalCustomerID: acct.ID,
		Metadata: map[string]any{
			"faas_account_id":      acct.ID,
			"provider_customer_id": acct.ProviderCustomerID,
			"window_start":         window.Format(time.RFC3339),
			"egress_bytes":         quantity,
			"egress_gib":           float64(quantity) / float64(bytesPerGiB),
		},
		Timestamp: p.deliveryTimestamp(),
	}}}
	var result ingestResponse
	if err := p.doJSON(ctx, http.MethodPost, "/v1/events/ingest", body, &result, externalID); err != nil {
		return fmt.Errorf("polar: ingest egress account=%s hour=%s: %w", acct.ID, window.Format(time.RFC3339), err)
	}
	if result.Inserted == 0 && result.Duplicates == 0 {
		return fmt.Errorf("polar: ingest egress account=%s hour=%s returned no inserted or duplicate events", acct.ID, window.Format(time.RFC3339))
	}
	return nil
}

// PublishObjectStorageCharge emits one object-storage charge step
// (ADR-20261027093220). Polar's catalog price is 0.001 cents per
// charge_millicent, so the integer quantity, the step's delta, reproduces
// Gregale's exact customer ledger without float money. Steps arrive during
// the month and are timestamped when sent, so Polar bills them in the
// subscription cycle they accrue in. The external ID names the account, the
// UTC month and the cumulative charge: a retried step is a duplicate and each
// later step a new event. The month-close step carries the record's detail,
// with the uncapped total as metadata for audit.
func (p *Provider) PublishObjectStorageCharge(ctx context.Context, step billing.ObjectStorageChargeStep) error {
	if p == nil || p.objectStorageMode != ObjectStorageBillingLive || !p.Capabilities().Has(billing.CapObjectStorageUsage) {
		return errors.New("polar: object storage usage delivery is not live")
	}
	period := step.PeriodStart.UTC()
	if step.AccountID == "" || period.IsZero() || !period.Equal(state.ObjectStoragePeriod(period)) || step.At.IsZero() ||
		step.DeliveredMillicents < 0 || step.TargetMillicents <= step.DeliveredMillicents || step.TargetMillicents > api.MaxObjectStoragePolicyValue {
		return errors.New("polar: invalid object storage charge step")
	}
	month := period.Format("2006-01")
	metadata := map[string]any{
		"faas_account_id":       step.AccountID,
		"period_start":          period.Format(time.RFC3339),
		"period_end":            period.AddDate(0, 1, 0).Format(time.RFC3339),
		"previous_millicents":   step.DeliveredMillicents,
		"cumulative_millicents": step.TargetMillicents,
		"charge_millicents":     step.TargetMillicents - step.DeliveredMillicents,
	}
	if record := step.Record; record != nil {
		if record.ID == "" || record.Currency != api.BillingCurrency || !state.ValidObjectStorageBillingRecord(*record) ||
			record.AccountID != step.AccountID || !record.PeriodStart.Equal(period) {
			return errors.New("polar: invalid object storage billing record")
		}
		metadata["billing_record_id"] = record.ID
		metadata["stored_byte_hours"] = record.StoredByteHours
		metadata["request_count"] = record.RequestCount
		metadata["egress_bytes"] = record.EgressBytes
		metadata["provider_cost_millicents"] = record.ProviderCostMillicents
		metadata["storage_millicents"] = record.StorageMillicents
		metadata["requests_millicents"] = record.RequestsMillicents
		metadata["egress_millicents"] = record.EgressMillicents
		metadata["uncapped_millicents"] = record.TotalMillicents
	}
	externalID := "faas-object-storage-" + step.AccountID + "-" + month + "-" + strconv.FormatInt(step.TargetMillicents, 10)
	body := ingestRequest{Events: []usageEvent{{
		ExternalID:         externalID,
		Name:               p.objectStorageEvent,
		ExternalCustomerID: step.AccountID,
		Metadata:           metadata,
		Timestamp:          step.At.UTC().Format(time.RFC3339),
	}}}
	var result ingestResponse
	if err := p.doJSON(ctx, http.MethodPost, "/v1/events/ingest", body, &result, externalID); err != nil {
		return fmt.Errorf("polar: ingest object storage account=%s period=%s: %w", step.AccountID, month, err)
	}
	if result.Inserted == 0 && result.Duplicates == 0 {
		return fmt.Errorf("polar: ingest object storage account=%s period=%s returned no inserted or duplicate events", step.AccountID, month)
	}
	return nil
}

// PublishManagedPostgresCharge emits one managed PostgreSQL overage step
// (ADR-20261031110037) as an event on the charge meter. The external ID names
// the subject, the month and the step's starting point (the cumulative charge
// already delivered), not its target: usage keeps growing between sweeps, so
// a retry after an ambiguous response has a new target but the same start,
// and the provider keeps one event, never a second charge (bug hunt 33).
func (p *Provider) PublishManagedPostgresCharge(ctx context.Context, step billing.ManagedPostgresChargeStep) error {
	if p == nil || p.postgresMode != ManagedPostgresBillingLive || !p.Capabilities().Has(billing.CapManagedPostgresUsage) {
		return errors.New("polar: managed postgres usage delivery is not live")
	}
	period := step.PeriodStart.UTC()
	if step.SubjectID == "" || period.IsZero() || !period.Equal(state.ObjectStoragePeriod(period)) || step.At.IsZero() ||
		step.DeliveredMillicents < 0 || step.TargetMillicents <= step.DeliveredMillicents || step.BilledUnitSeconds < 0 {
		return errors.New("polar: invalid managed postgres charge step")
	}
	month := period.Format("2006-01")
	externalID := "faas-managed-postgres-step-" + step.SubjectID + "-" + month + "-from-" + strconv.FormatInt(step.DeliveredMillicents, 10)
	body := ingestRequest{Events: []usageEvent{{
		ExternalID:         externalID,
		Name:               p.postgresEvent,
		ExternalCustomerID: step.SubjectID,
		Metadata: map[string]any{
			"faas_account_id":                  step.SubjectID,
			"period_start":                     period.Format(time.RFC3339),
			"period_end":                       period.AddDate(0, 1, 0).Format(time.RFC3339),
			"used_unit_seconds":                step.UsedUnitSeconds,
			"allowance_unit_seconds":           step.AllowanceSeconds,
			"billed_unit_seconds":              step.BilledUnitSeconds,
			"millicents_per_unit_hour":         api.ManagedPostgresOverageMillicentsPerComputeUnitHour,
			"previous_millicents":              step.DeliveredMillicents,
			"cumulative_millicents":            step.TargetMillicents,
			"charge_millicents":                step.TargetMillicents - step.DeliveredMillicents,
			"used_storage_byte_seconds":        step.UsedStorageByteSeconds,
			"storage_pool_bytes":               step.StoragePoolBytes,
			"billed_storage_byte_seconds":      step.BilledStorageByteSeconds,
			"storage_millicents_per_gib_month": api.ManagedPostgresStorageOverageMillicentsPerGiBMonth,
			"used_egress_bytes":                step.UsedEgressBytes,
			"egress_allowance_bytes":           step.EgressAllowanceBytes,
			"billed_egress_bytes":              step.BilledEgressBytes,
			"egress_millicents_per_gb":         api.ManagedPostgresEgressOverageMillicentsPerGB,
			// ADR-20261123062111: restore history and snapshots past the
			// included history.
			"used_history_byte_seconds":               step.UsedHistoryByteSeconds,
			"used_snapshot_byte_seconds":              step.UsedSnapshotByteSeconds,
			"included_history_bytes":                  step.IncludedHistoryBytes,
			"billed_history_byte_seconds":             step.BilledHistoryByteSeconds,
			"billed_snapshot_byte_seconds":            step.BilledSnapshotByteSeconds,
			"restore_history_millicents_per_gb_month": api.ManagedPostgresRestoreHistoryOverageMillicentsPerGBMonth,
			"snapshot_millicents_per_gb_month":        api.ManagedPostgresSnapshotOverageMillicentsPerGBMonth,
		},
		Timestamp: step.At.UTC().Format(time.RFC3339),
	}}}
	var result ingestResponse
	if err := p.doJSON(ctx, http.MethodPost, "/v1/events/ingest", body, &result, externalID); err != nil {
		return fmt.Errorf("polar: ingest managed postgres subject=%s period=%s: %w", step.SubjectID, month, err)
	}
	if result.Inserted == 0 && result.Duplicates == 0 {
		return fmt.Errorf("polar: ingest managed postgres subject=%s period=%s returned no inserted or duplicate events", step.SubjectID, month)
	}
	return nil
}

// PublishSandboxStorageCharge emits one paused sandbox storage step
// (ADR-20261122132055 §8 amendment 2) on its own charge meter, as
// PublishObjectStorageCharge does for object storage: the quantity is the
// step's delta in millicents, and the external ID names the account, the UTC
// month and the cumulative charge, so a retried step is a duplicate and each
// later step a new event. The month-close step carries the month's record.
func (p *Provider) PublishSandboxStorageCharge(ctx context.Context, step billing.SandboxStorageChargeStep) error {
	if p == nil || p.sandboxStorageMode != SandboxStorageBillingLive || !p.Capabilities().Has(billing.CapSandboxStorageUsage) {
		return errors.New("polar: sandbox storage usage delivery is not live")
	}
	period := step.PeriodStart.UTC()
	if step.AccountID == "" || period.IsZero() || !period.Equal(state.ObjectStoragePeriod(period)) || step.At.IsZero() ||
		step.DeliveredMillicents < 0 || step.TargetMillicents <= step.DeliveredMillicents || step.TargetMillicents > api.MaxObjectStoragePolicyValue {
		return errors.New("polar: invalid sandbox storage charge step")
	}
	month := period.Format("2006-01")
	metadata := map[string]any{
		"faas_account_id":       step.AccountID,
		"period_start":          period.Format(time.RFC3339),
		"period_end":            period.AddDate(0, 1, 0).Format(time.RFC3339),
		"previous_millicents":   step.DeliveredMillicents,
		"cumulative_millicents": step.TargetMillicents,
		"charge_millicents":     step.TargetMillicents - step.DeliveredMillicents,
	}
	if record := step.Record; record != nil {
		if record.StoredByteHours < 0 || record.IncludedByteHours < 0 || record.MillicentsPerGiBMonth < 0 || record.StorageMillicents < 0 {
			return errors.New("polar: invalid sandbox storage month record")
		}
		metadata["stored_byte_hours"] = record.StoredByteHours
		metadata["included_byte_hours"] = record.IncludedByteHours
		metadata["millicents_per_gib_month"] = record.MillicentsPerGiBMonth
		metadata["uncapped_millicents"] = record.StorageMillicents
	}
	externalID := "faas-sandbox-storage-" + step.AccountID + "-" + month + "-" + strconv.FormatInt(step.TargetMillicents, 10)
	body := ingestRequest{Events: []usageEvent{{
		ExternalID:         externalID,
		Name:               p.sandboxStorageEvent,
		ExternalCustomerID: step.AccountID,
		Metadata:           metadata,
		Timestamp:          step.At.UTC().Format(time.RFC3339),
	}}}
	var result ingestResponse
	if err := p.doJSON(ctx, http.MethodPost, "/v1/events/ingest", body, &result, externalID); err != nil {
		return fmt.Errorf("polar: ingest sandbox storage account=%s period=%s: %w", step.AccountID, month, err)
	}
	if result.Inserted == 0 && result.Duplicates == 0 {
		return fmt.Errorf("polar: ingest sandbox storage account=%s period=%s returned no inserted or duplicate events", step.AccountID, month)
	}
	return nil
}

type checkoutResponse struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

// CreateUpgradeTransaction creates a hosted Polar checkout for one recurring
// product. The external customer ID is included even when the local row has a
// Polar UUID, so webhook reconciliation remains tied to the FaaS account.
func (p *Provider) CreateUpgradeTransaction(ctx context.Context, acct state.Account, targetPlan api.Plan) (string, string, error) {
	if !targetPlan.Valid() || targetPlan == api.PlanFree {
		return "", "", fmt.Errorf("polar: invalid paid target plan=%q", targetPlan)
	}
	productID := p.products[targetPlan]
	if productID == "" {
		return "", "", fmt.Errorf("polar: product id missing for plan=%s; configure Polar catalog IDs", targetPlan)
	}
	body := map[string]any{
		"products":             []string{productID},
		"external_customer_id": acct.ID,
		"customer_email":       acct.Email,
		"metadata": map[string]any{
			"faas_account_id": acct.ID,
			"target_plan":     string(targetPlan),
		},
	}
	if acct.ProviderCustomerID != "" {
		if _, err := uuid.Parse(acct.ProviderCustomerID); err == nil {
			body["customer_id"] = acct.ProviderCustomerID
		}
	}
	if p.successURL != "" {
		body["success_url"] = p.successURL
	}
	if p.returnURL != "" {
		body["return_url"] = p.returnURL
	}
	var checkout checkoutResponse
	idem := fmt.Sprintf("faas-upgrade-%s-%s", acct.ID, targetPlan)
	if err := p.doJSON(ctx, http.MethodPost, "/v1/checkouts", body, &checkout, idem); err != nil {
		return "", "", fmt.Errorf("polar: create checkout account=%s plan=%s: %w", acct.ID, targetPlan, err)
	}
	if checkout.ID == "" || checkout.URL == "" {
		return "", "", fmt.Errorf("polar: create checkout returned empty id or url for account=%s plan=%s", acct.ID, targetPlan)
	}
	return checkout.ID, checkout.URL, nil
}

type customerSessionResponse struct {
	PortalURL string `json:"customer_portal_url"`
}

// CreateCustomerPortalSession returns a short-lived authenticated Polar
// customer portal URL. Polar identifies the customer by the same external
// account ID used by checkout and usage ingestion.
func (p *Provider) CreateCustomerPortalSession(ctx context.Context, acct state.Account, returnURL string) (string, error) {
	if acct.ID == "" {
		return "", errors.New("polar: customer portal requires account ID")
	}
	body := map[string]any{"external_customer_id": acct.ID}
	if returnURL != "" {
		body["return_url"] = returnURL
	}
	var session customerSessionResponse
	if err := p.doJSON(ctx, http.MethodPost, "/v1/customer-sessions", body, &session, ""); err != nil {
		return "", fmt.Errorf("polar: create customer portal session account=%s: %w", acct.ID, err)
	}
	if session.PortalURL == "" {
		return "", fmt.Errorf("polar: create customer portal session account=%s returned empty URL", acct.ID)
	}
	return session.PortalURL, nil
}

type quantitiesResponse struct {
	Total float64 `json:"total"`
}

// ReconcileUsage reads the configured Polar meter's total for the account and
// converts the gb_ram_hours meter quantity back to the exact local
// overage-mb_seconds unit used by the drift detector. Polar's API exposes
// quantities as a number, so the conversion rounds only at the final integer
// boundary.
func (p *Provider) ReconcileUsage(ctx context.Context, acct state.Account, start, end time.Time) (int64, error) {
	if strings.TrimSpace(p.meterID) == "" {
		return 0, billing.ErrNotImplemented
	}
	if acct.ID == "" {
		return 0, errors.New("polar: usage reconciliation requires account ID")
	}
	if start.IsZero() || end.IsZero() || !start.Before(end) {
		return 0, errors.New("polar: usage reconciliation requires start before end")
	}
	query := url.Values{}
	query.Set("start_timestamp", start.UTC().Format(time.RFC3339Nano))
	query.Set("end_timestamp", end.UTC().Format(time.RFC3339Nano))
	query.Set("interval", "hour")
	query.Set("timezone", "UTC")
	query.Set("external_customer_id", acct.ID)
	var quantities quantitiesResponse
	path := "/v1/meters/" + url.PathEscape(p.meterID) + "/quantities?" + query.Encode()
	if err := p.doJSON(ctx, http.MethodGet, path, nil, &quantities, ""); err != nil {
		return 0, fmt.Errorf("polar: reconcile usage account=%s: %w", acct.ID, err)
	}
	if math.IsNaN(quantities.Total) || math.IsInf(quantities.Total, 0) || quantities.Total < 0 {
		return 0, fmt.Errorf("polar: reconcile usage account=%s returned invalid total %v", acct.ID, quantities.Total)
	}
	mbSeconds := math.Round(quantities.Total * float64(billing.SecondsPerGBHour))
	// float64(MaxInt64) rounds up to 2^63, which is already outside int64.
	// Check the rounded quantity before conversion (also catches +Inf).
	if mbSeconds >= math.Exp2(63) {
		return 0, fmt.Errorf("polar: reconcile usage account=%s total overflows int64", acct.ID)
	}
	return int64(mbSeconds), nil
}

type refundResponse struct {
	ID     string `json:"id"`
	Amount int64  `json:"amount"`
	// Amount is pre-tax. TaxAmount is the tax Polar refunds on top of it.
	// Invoices are tax-inclusive, so the recorded refund is Amount +
	// TaxAmount: the same figure the refund.* webhook records for this
	// refund ID (a mismatch there is a RecordInvoiceRefund conflict).
	TaxAmount int64  `json:"tax_amount"`
	Currency  string `json:"currency"`
	Status    string `json:"status"`
}

// refundMetadataKey is the Polar refund metadata field that carries the
// caller's idempotency key. Polar does not honour the Idempotency-Key
// request header, so this marker is the only durable link between a
// refund attempt and the refund Polar actually created.
const refundMetadataKey = "faas_idempotency_key"

// refundLookupMaxPages bounds the pre-/post-flight refund listing. An
// order with more than 500 refunds is not a shape Gregale produces.
const refundLookupMaxPages = 5

// Refund maps the billing interface's charge ID to Polar's order ID.
//
// Money safety: Polar ignores the Idempotency-Key header, so a blind
// transport retry of POST /v1/refunds can refund the same amount twice
// (a partial refund below the order's refundable balance is accepted
// again). The routine therefore never retries the POST. Instead it
// stamps the caller's key into refund metadata and:
//
//  1. lists the order's refunds first — a refund already carrying the
//     key (an operator retry, or a previous attempt whose response was
//     lost) is returned as-is with no new provider write;
//  2. sends exactly one POST;
//  3. on an ambiguous failure (transport error, 408, 429, 5xx) lists the
//     refunds again — if Polar committed the refund before the failure,
//     that refund is returned; otherwise the error surfaces and the
//     caller may retry with the SAME key, which lands on step 1.
//
// Callers must supply a distinct key per intended refund via
// billing.ContextWithIdempotencyKey (apid's operator route requires the
// Idempotency-Key header). Without one the key defaults to
// (order, amount), which collapses two separate refunds of the same
// amount on one order into one — the safe direction, never the double.
//
// Units: amountCents and the result's AmountCents are tax-inclusive, like
// the invoice ledger (total_amount) and the refund.* webhook (amount +
// tax_amount). Polar's refund `amount` is pre-tax and Polar refunds the
// proportional tax on top, so Refund reads the order's net/tax split and
// posts the pre-tax share (polarRefundNetAmount).
func (p *Provider) Refund(ctx context.Context, chargeID string, amountCents int64) (*billing.RefundResult, error) {
	if chargeID == "" {
		return nil, errors.New("polar: refund requires order ID")
	}
	if amountCents <= 0 {
		return nil, errors.New("polar: refund amount must be positive cents")
	}
	idem := fmt.Sprintf("faas-refund-%s-%d", chargeID, amountCents)
	if key, ok := billing.IdempotencyKeyFromContext(ctx); ok {
		idem = key
	}
	if existing, err := p.findRefundByKey(ctx, chargeID, idem); err != nil {
		return nil, fmt.Errorf("polar: refund preflight order=%s: %w", chargeID, err)
	} else if existing != nil {
		p.log.Info("polar: refund already exists for idempotency key; not re-issuing",
			"order_id", chargeID, "refund_id", existing.ID)
		return existing.replayResult(chargeID, amountCents)
	}
	var order refundOrder
	if err := p.doJSON(ctx, http.MethodGet, "/v1/orders/"+url.PathEscape(chargeID), nil, &order, ""); err != nil {
		return nil, fmt.Errorf("polar: refund order lookup order=%s: %w", chargeID, err)
	}
	netCents, err := order.netAmountFor(amountCents)
	if err != nil {
		return nil, fmt.Errorf("polar: refund order=%s: %w", chargeID, err)
	}
	body := map[string]any{
		"order_id": chargeID,
		"reason":   "customer_request",
		"amount":   netCents,
		"metadata": map[string]any{refundMetadataKey: idem},
	}
	var refund refundResponse
	if err := p.doJSONOnce(ctx, http.MethodPost, "/v1/refunds", body, &refund, idem); err != nil {
		if ambiguousPolarFailure(ctx, err) {
			if existing, lerr := p.findRefundByKey(ctx, chargeID, idem); lerr == nil && existing != nil {
				p.log.Warn("polar: refund response lost but refund exists; recovered by metadata lookup",
					"order_id", chargeID, "refund_id", existing.ID, "err", err)
				return existing.replayResult(chargeID, amountCents)
			}
		}
		return nil, fmt.Errorf("polar: create refund order=%s: %w", chargeID, err)
	}
	res, err := refund.result(chargeID, netCents)
	if err == nil && refund.Amount <= 0 {
		// Polar omitted the amounts: report the requested tax-inclusive
		// figure, not the pre-tax share that was posted.
		res.AmountCents = amountCents
	}
	return res, err
}

// refundOrder is the slice of a Polar Order that splits a tax-inclusive
// refund into Polar's pre-tax refund amount.
type refundOrder struct {
	NetAmount         int64 `json:"net_amount"`
	TaxAmount         int64 `json:"tax_amount"`
	RefundedAmount    int64 `json:"refunded_amount"`
	RefundedTaxAmount int64 `json:"refunded_tax_amount"`
}

// netAmountFor returns the pre-tax refund amount whose amount + Polar's
// proportional tax equals grossCents. Refunding the whole remaining balance
// posts the exact remaining net, so no rounding cent is left behind; a
// partial refund rounds half-up. Integer math only.
func (o refundOrder) netAmountFor(grossCents int64) (int64, error) {
	if o.NetAmount < 0 || o.TaxAmount < 0 || o.RefundedAmount < 0 || o.RefundedTaxAmount < 0 {
		return 0, errors.New("order has negative amounts")
	}
	if o.NetAmount == 0 && o.TaxAmount == 0 {
		// Polar omitted the split; no tax to separate out.
		return grossCents, nil
	}
	remainingNet := o.NetAmount - o.RefundedAmount
	remainingGross := remainingNet + o.TaxAmount - o.RefundedTaxAmount
	if remainingNet <= 0 || remainingGross <= 0 {
		return 0, errors.New("order is already fully refunded")
	}
	if grossCents > remainingGross {
		return 0, fmt.Errorf("refund %d exceeds the order's refundable %d", grossCents, remainingGross)
	}
	if grossCents == remainingGross || o.TaxAmount == 0 {
		return min(grossCents, remainingNet), nil
	}
	total := o.NetAmount + o.TaxAmount
	net := (2*grossCents*o.NetAmount + total) / (2 * total)
	return max(1, min(net, remainingNet)), nil
}

// result validates both fresh and replayed refunds before exposing a success.
// A reused key must not project a different amount onto the invoice. Preserve
// the fallback to requested cents when the provider omits the amount.
func (r refundResponse) result(chargeID string, amountCents int64) (*billing.RefundResult, error) {
	if strings.TrimSpace(r.ID) == "" {
		return nil, fmt.Errorf("polar: refund order=%s returned empty ID", chargeID)
	}
	if r.Amount < 0 || (r.Amount > 0 && r.Amount != amountCents) {
		return nil, fmt.Errorf("polar: refund order=%s returned amount %d, requested %d", chargeID, r.Amount, amountCents)
	}
	if r.TaxAmount < 0 {
		return nil, fmt.Errorf("polar: refund order=%s returned tax amount %d", chargeID, r.TaxAmount)
	}
	amount := r.Amount
	if amount <= 0 {
		amount = amountCents
	}
	amount += r.TaxAmount
	return &billing.RefundResult{
		ProviderRefundID: r.ID,
		ChargeID:         chargeID,
		AmountCents:      amount,
		Currency:         r.Currency,
		Status:           r.Status,
	}, nil
}

// refundReplayToleranceCents bounds how far a replayed refund's
// tax-inclusive total may differ from the requested amount: the pre-tax
// share is rounded once by Refund and Polar rounds the tax once more.
const refundReplayToleranceCents = 2

// replayResult validates a refund found by idempotency key. The pre-tax
// amount it was posted with depended on the order's refund balance at the
// time, which has since changed, so the check is on the tax-inclusive total.
// A refund posted before amounts were tax-inclusive carries the requested
// amount as its pre-tax amount; it is accepted too.
func (r refundResponse) replayResult(chargeID string, grossCents int64) (*billing.RefundResult, error) {
	if r.Amount <= 0 || r.Amount == grossCents {
		return r.result(chargeID, grossCents)
	}
	if r.TaxAmount < 0 {
		return nil, fmt.Errorf("polar: refund order=%s returned tax amount %d", chargeID, r.TaxAmount)
	}
	if diff := r.Amount + r.TaxAmount - grossCents; diff < -refundReplayToleranceCents || diff > refundReplayToleranceCents {
		return nil, fmt.Errorf("polar: refund order=%s returned amount %d + tax %d, requested %d", chargeID, r.Amount, r.TaxAmount, grossCents)
	}
	return r.result(chargeID, r.Amount)
}

type refundListResponse struct {
	Items      []refundListItem `json:"items"`
	Pagination struct {
		MaxPage int `json:"max_page"`
	} `json:"pagination"`
}

type refundListItem struct {
	refundResponse
	Metadata map[string]any `json:"metadata"`
}

// findRefundByKey scans the order's refunds for one whose metadata carries
// key. Returns nil, nil only after a complete search finds no match. Exhausting
// the page budget is not proof of absence and must never authorize a POST.
// Read-only; the GET is retried by the transport like every other read.
func (p *Provider) findRefundByKey(ctx context.Context, orderID, key string) (*refundResponse, error) {
	for page := 1; page <= refundLookupMaxPages; page++ {
		query := url.Values{}
		query.Set("order_id", orderID)
		query.Set("limit", "100")
		query.Set("page", strconv.Itoa(page))
		var list refundListResponse
		if err := p.doJSON(ctx, http.MethodGet, "/v1/refunds?"+query.Encode(), nil, &list, ""); err != nil {
			return nil, err
		}
		for i := range list.Items {
			if stringValue(list.Items[i].Metadata[refundMetadataKey]) == key {
				found := list.Items[i].refundResponse
				return &found, nil
			}
		}
		if page >= list.Pagination.MaxPage {
			return nil, nil
		}
	}
	return nil, fmt.Errorf("polar: refund lookup incomplete after %d pages", refundLookupMaxPages)
}

// ambiguousPolarFailure reports whether err leaves it unknown if Polar
// committed the write: the request may have reached the API (transport
// error after send, gateway timeout, rate limit, 5xx). A 4xx other than
// 408/429 is a definite rejection. A cancelled context is not ambiguous
// from the caller's point of view — the caller chose to stop.
func ambiguousPolarFailure(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	var ae *APIError
	if errors.As(err, &ae) {
		return retryablePolarStatus(ae.Status)
	}
	return true
}

// RequestInvoicePDF starts Polar's asynchronous invoice generation. The
// follow-up order.updated webhook carries is_invoice_generated=true and
// updates the persisted invoice projection.
func (p *Provider) RequestInvoicePDF(ctx context.Context, orderID string) error {
	if strings.TrimSpace(orderID) == "" {
		return errors.New("polar: invoice PDF requires order ID")
	}
	path := "/v1/orders/" + url.PathEscape(orderID) + "/invoice"
	if err := p.doJSON(ctx, http.MethodPost, path, nil, nil, "faas-invoice-pdf-"+orderID); err != nil {
		// Polar may report that the invoice has already been generated while
		// the delivery carrying is_invoice_generated=true is still in flight.
		if hasStatus(err, http.StatusConflict) {
			return nil
		}
		return fmt.Errorf("polar: request invoice PDF order=%s: %w", orderID, err)
	}
	return nil
}

// RetryLatestCharge is left unsupported because Polar's merchant API exposes
// orders but does not expose a direct “retry this saved payment” operation.
// Customers should use the Polar customer portal to update their payment
// method; the existing /v1/billing/retry endpoint then returns a truthful 501.
func (p *Provider) RetryLatestCharge(context.Context, state.Account) (string, string, error) {
	return "", "", billing.ErrNotImplemented
}

// subscriptionResponse is the small subset returned by Polar's subscription
// update endpoint that the account API needs.
type subscriptionResponse struct {
	ID                string    `json:"id"`
	CurrentPeriodEnd  time.Time `json:"current_period_end"`
	CancelAtPeriodEnd bool      `json:"cancel_at_period_end"`
	PendingUpdate     *struct {
		AppliesAt time.Time `json:"applies_at"`
	} `json:"pending_update"`
}

// ChangeSubscriptionPlan schedules an existing Polar subscription for the
// requested plan. Paid-to-paid changes use Polar's next_period proration
// mode, which creates a pending update instead of charging or changing the
// entitlement in the middle of the current period. Free is represented by a
// period-end cancellation because Gregale does not maintain a free Polar
// product.
//
// The caller intentionally waits for subscription.updated/revoked before
// changing the local account plan. This prevents a successful provider API
// response followed by a lost webhook from granting the wrong entitlement.
func (p *Provider) ChangeSubscriptionPlan(ctx context.Context, acct state.Account, targetPlan api.Plan) (time.Time, error) {
	if acct.StripeSubscriptionItem == "" {
		return time.Time{}, fmt.Errorf("polar: change subscription account=%s: %w", acct.ID, billing.ErrAlreadyCancelled)
	}
	if targetPlan == api.PlanFree {
		endsAt, err := p.CancelAtPeriodEnd(ctx, acct)
		if errors.Is(err, billing.ErrAlreadyCancelled) {
			// Already scheduled to end: the move to Free is already booked.
			if current, readErr := p.SubscriptionState(ctx, acct.StripeSubscriptionItem); readErr == nil && current.Status.Live() && current.CancelAtPeriodEnd {
				return current.EndsAt, nil
			}
		}
		return endsAt, err
	}
	if !targetPlan.IsPaid() {
		return time.Time{}, fmt.Errorf("polar: invalid target plan=%q", targetPlan)
	}
	productID := strings.TrimSpace(p.products[targetPlan])
	if productID == "" {
		return time.Time{}, fmt.Errorf("polar: product id missing for plan=%s", targetPlan)
	}
	// An upgrade is charged and applied now: the customer portal no longer
	// switches plans (ADR-20261103131742), so this is the upgrade path for an
	// existing subscription. Polar applies it only when the prorated charge
	// succeeds; otherwise the subscription stays as it was and this errors.
	proration := "next_period"
	if acct.Plan.RequiresBillingUpgradeTo(targetPlan) {
		proration = "invoice"
	}
	body := map[string]any{
		"product_id":         productID,
		"proration_behavior": proration,
	}
	var sub subscriptionResponse
	path := "/v1/subscriptions/" + url.PathEscape(acct.StripeSubscriptionItem)
	if proration == "invoice" {
		// A charge is sent once, without retries: Polar does not honour
		// Idempotency-Key (sandbox probe 2026-11-03), so a retried attempt
		// could not be told from a new one. The customer retries a failed
		// upgrade, which is then a new charge.
		if err := p.doJSONOnce(ctx, http.MethodPatch, path, body, &sub, ""); err != nil {
			return time.Time{}, fmt.Errorf("polar: upgrade subscription account=%s target=%s: %w", acct.ID, targetPlan, planChangeError(err))
		}
		return p.now(), nil
	}
	idem := fmt.Sprintf("faas-plan-change-%s-%s", acct.ID, targetPlan)
	if err := p.doJSON(ctx, http.MethodPatch, path, body, &sub, idem); err != nil {
		return time.Time{}, fmt.Errorf("polar: change subscription account=%s target=%s: %w", acct.ID, targetPlan, planChangeError(err))
	}
	if sub.PendingUpdate != nil && !sub.PendingUpdate.AppliesAt.IsZero() {
		return sub.PendingUpdate.AppliesAt, nil
	}
	if !sub.CurrentPeriodEnd.IsZero() {
		return sub.CurrentPeriodEnd, nil
	}
	return time.Time{}, fmt.Errorf("polar: change subscription account=%s returned no effective date", acct.ID)
}

// CancelAtPeriodEnd calls Polar's documented PATCH subscription operation.
// StripeSubscriptionItem is a historical column name used for the provider
// subscription ID by the shared account state contract.
func (p *Provider) CancelAtPeriodEnd(ctx context.Context, acct state.Account) (time.Time, error) {
	if acct.StripeSubscriptionItem == "" {
		return time.Time{}, fmt.Errorf("%w (account %s, no subscription)", billing.ErrAlreadyCancelled, acct.ID)
	}
	body := map[string]any{"cancel_at_period_end": true}
	var sub subscriptionResponse
	path := "/v1/subscriptions/" + url.PathEscape(acct.StripeSubscriptionItem)
	if err := p.doJSON(ctx, http.MethodPatch, path, body, &sub, "faas-cancel-"+acct.StripeSubscriptionItem); err != nil {
		if errorName(err) == errAlreadyCanceledSubscription {
			// Polar refuses to cancel a subscription that is already
			// cancelled or scheduled to cancel.
			return time.Time{}, fmt.Errorf("polar: cancel subscription account=%s: %w: %w", acct.ID, billing.ErrAlreadyCancelled, err)
		}
		return time.Time{}, fmt.Errorf("polar: cancel subscription account=%s: %w", acct.ID, err)
	}
	if sub.CurrentPeriodEnd.IsZero() {
		return time.Time{}, fmt.Errorf("polar: cancel subscription account=%s returned empty current_period_end", acct.ID)
	}
	return sub.CurrentPeriodEnd, nil
}

// SubscriptionState reads the subscription's current status and product.
// Polar neither orders nor promptly delivers webhooks, so apid compares a
// delivery with this before acting on it.
func (p *Provider) SubscriptionState(ctx context.Context, subscriptionID string) (billing.SubscriptionState, error) {
	sub, err := p.readSubscription(ctx, subscriptionID)
	if err != nil {
		return billing.SubscriptionState{}, err
	}
	return p.subscriptionState(sub), nil
}

// polarSubscription is the part of Polar's subscription object apid reads.
type polarSubscription struct {
	Status            string    `json:"status"`
	ProductID         string    `json:"product_id"`
	CancelAtPeriodEnd bool      `json:"cancel_at_period_end"`
	CurrentPeriodEnd  time.Time `json:"current_period_end"`
	EndsAt            time.Time `json:"ends_at"`
	PendingUpdate     *struct {
		AppliesAt time.Time `json:"applies_at"`
		ProductID string    `json:"product_id"`
	} `json:"pending_update"`
	Currency   string `json:"currency"`
	DiscountID string `json:"discount_id"`
	Discount   *struct {
		ID string `json:"id"`
	} `json:"discount"`
}

func (p *Provider) readSubscription(ctx context.Context, subscriptionID string) (polarSubscription, error) {
	if strings.TrimSpace(subscriptionID) == "" {
		return polarSubscription{}, errors.New("polar: subscription state: empty subscription id")
	}
	var sub polarSubscription
	path := "/v1/subscriptions/" + url.PathEscape(subscriptionID)
	if err := p.doJSON(ctx, http.MethodGet, path, nil, &sub, ""); err != nil {
		if hasStatus(err, http.StatusNotFound) {
			return polarSubscription{}, fmt.Errorf("polar: subscription state %s: %w", subscriptionID, billing.ErrSubscriptionGone)
		}
		return polarSubscription{}, fmt.Errorf("polar: subscription state %s: %w", subscriptionID, err)
	}
	if sub.Status == "" {
		return polarSubscription{}, fmt.Errorf("polar: subscription state %s: empty status", subscriptionID)
	}
	return sub, nil
}

func (p *Provider) subscriptionState(sub polarSubscription) billing.SubscriptionState {
	out := billing.SubscriptionState{
		Status:            billing.SubscriptionStatus(strings.ToLower(sub.Status)),
		PlanID:            p.planForProduct(sub.ProductID),
		CancelAtPeriodEnd: sub.CancelAtPeriodEnd,
	}
	if sub.CancelAtPeriodEnd {
		out.EndsAt = sub.EndsAt
		if out.EndsAt.IsZero() {
			out.EndsAt = sub.CurrentPeriodEnd
		}
	}
	if sub.PendingUpdate != nil && sub.PendingUpdate.ProductID != "" {
		out.PendingPlanID = p.planForProduct(sub.PendingUpdate.ProductID)
		out.PendingAt = sub.PendingUpdate.AppliesAt
	}
	return out
}

// ResumeSubscription undoes the subscription's scheduled cancellation and
// scheduled plan change (ADR-20261103131742 amendment 1), so it renews on its
// current product: Polar refuses any product change while a cancellation is
// scheduled, and its customer portal is the only other place to undo one.
// Neither request moves money, so a request whose response was lost may be
// retried; the state read back after a failure decides the outcome.
func (p *Provider) ResumeSubscription(ctx context.Context, acct state.Account) (bool, error) {
	id := acct.StripeSubscriptionItem
	if id == "" {
		return false, fmt.Errorf("polar: resume subscription account=%s: %w", acct.ID, billing.ErrSubscriptionGone)
	}
	sub, err := p.readSubscription(ctx, id)
	if err != nil {
		return false, err
	}
	if !p.subscriptionState(sub).Status.Live() {
		return false, fmt.Errorf("polar: resume subscription account=%s status=%s: %w", acct.ID, sub.Status, billing.ErrSubscriptionGone)
	}
	path := "/v1/subscriptions/" + url.PathEscape(id)
	if sub.CancelAtPeriodEnd {
		body := map[string]any{"cancel_at_period_end": false}
		if err := p.doJSON(ctx, http.MethodPatch, path, body, nil, "faas-uncancel-"+id); err != nil {
			if current, readErr := p.readSubscription(ctx, id); readErr != nil || current.CancelAtPeriodEnd {
				return false, fmt.Errorf("polar: undo scheduled cancellation account=%s: %w", acct.ID, err)
			}
		}
	}
	if sub.PendingUpdate != nil {
		body := map[string]any{"pending_update": nil}
		if err := p.doJSON(ctx, http.MethodPatch, path, body, nil, "faas-clear-pending-"+id); err != nil {
			if current, readErr := p.readSubscription(ctx, id); readErr != nil || current.PendingUpdate != nil {
				return false, fmt.Errorf("polar: clear scheduled plan change account=%s: %w", acct.ID, err)
			}
		}
	}
	return sub.CancelAtPeriodEnd || sub.PendingUpdate != nil, nil
}

// planChangeError names the plan change refusals apid answers differently
// from a provider failure: a subscription scheduled to end cannot change
// product, and an upgrade's prorated charge can need the bank's confirmation
// or be declined. Polar rolls the change back in each of these cases.
func planChangeError(err error) error {
	switch errorName(err) {
	case errAlreadyCanceledSubscription:
		return fmt.Errorf("%w: %w", billing.ErrSubscriptionEnding, err)
	case errPaymentActionRequired:
		return fmt.Errorf("%w: %w", billing.ErrPaymentAuthenticationRequired, err)
	case errPaymentFailed:
		return fmt.Errorf("%w: %w", billing.ErrPaymentDeclined, err)
	}
	return err
}

// customerSubscriptionsMax bounds one customer's listing. A customer holds one
// subscription at a time, plus the ended ones it replaced.
const customerSubscriptionsMax = 100

// CustomerSubscriptions lists the customer's subscriptions, newest first.
// Polar's active filter leaves out past_due subscriptions, so the listing is
// unfiltered and the caller classifies the statuses.
func (p *Provider) CustomerSubscriptions(ctx context.Context, customerID string) ([]billing.Subscription, error) {
	if strings.TrimSpace(customerID) == "" {
		return nil, errors.New("polar: customer subscriptions: empty customer id")
	}
	query := url.Values{}
	query.Set("customer_id", customerID)
	query.Set("limit", strconv.Itoa(customerSubscriptionsMax))
	query.Set("sorting", "-started_at")
	var list struct {
		Items []struct {
			ID        string `json:"id"`
			Status    string `json:"status"`
			ProductID string `json:"product_id"`
		} `json:"items"`
		Pagination struct {
			MaxPage int `json:"max_page"`
		} `json:"pagination"`
	}
	if err := p.doJSON(ctx, http.MethodGet, "/v1/subscriptions/?"+query.Encode(), nil, &list, ""); err != nil {
		return nil, fmt.Errorf("polar: customer subscriptions %s: %w", customerID, err)
	}
	if list.Pagination.MaxPage > 1 {
		// A partial listing could miss the live subscription and read as
		// "none": never report one.
		return nil, fmt.Errorf("polar: customer subscriptions %s: more than %d", customerID, customerSubscriptionsMax)
	}
	subs := make([]billing.Subscription, 0, len(list.Items))
	for _, item := range list.Items {
		if item.ID == "" || item.Status == "" {
			return nil, fmt.Errorf("polar: customer subscriptions %s: subscription without id or status", customerID)
		}
		subs = append(subs, billing.Subscription{ID: item.ID, SubscriptionState: billing.SubscriptionState{
			Status: billing.SubscriptionStatus(strings.ToLower(item.Status)),
			PlanID: p.planForProduct(item.ProductID),
		}})
	}
	return subs, nil
}

// PaymentMethodSummary intentionally returns the zero value. Polar keeps
// payment-method management in the customer portal and its merchant customer
// response exposes an opaque default_payment_method_id rather than a stable
// card brand/last4/expiry contract. Returning zero preserves the interface's
// no-card sentinel without inventing card data.
func (p *Provider) PaymentMethodSummary(context.Context, state.Account) (billing.PaymentMethod, error) {
	return billing.PaymentMethod{}, nil
}

// doJSON performs one Polar API call with the transport retry policy that
// is safe for every call site routed through it: reads retry freely, and
// writes retry only where a duplicate is impossible or harmless by
// construction — events/ingest dedupes on external_id, customers are
// resolved by external_id before create, a duplicate checkout or portal
// session is an unused link, subscription PATCHes are idempotent, and
// invoice generation tolerates 409. Money-moving writes without a
// provider-side dedupe (refunds) go through doJSONOnce instead.
//
// The Idempotency-Key header is still sent as a forward-compatible hint,
// but Polar does not honour it today, so nothing here relies on it.
func (p *Provider) doJSON(ctx context.Context, method, path string, in, out any, idem string) error {
	retry := idem != "" || method == http.MethodGet || method == http.MethodHead
	return p.request(ctx, method, path, in, out, idem, retry)
}

// doJSONOnce is doJSON with the transport retry disabled: exactly one
// attempt, whatever the outcome, and no Idempotency-Key header (see
// request for why the header itself would trigger a stdlib replay).
// Used for writes whose duplicate would move money twice (refunds); the
// caller resolves ambiguity by reading the provider state back.
func (p *Provider) doJSONOnce(ctx context.Context, method, path string, in, out any, idem string) error {
	return p.request(ctx, method, path, in, out, idem, false)
}

func (p *Provider) request(ctx context.Context, method, path string, in, out any, idem string, retryable bool) error {
	if p == nil {
		return errors.New("polar: provider is nil")
	}
	if strings.TrimSpace(p.apiKey) == "" {
		return ErrNoAPIKey
	}
	var encoded []byte
	if in != nil {
		var err error
		encoded, err = json.Marshal(in)
		if err != nil {
			return fmt.Errorf("polar: encode %s %s: %w", method, path, err)
		}
	}
	base := strings.TrimRight(p.baseURL, "/")
	client := p.client
	if client == nil {
		client = &http.Client{Timeout: polarHTTPTimeout}
	}
	for attempt := 1; attempt <= maxRequestAttempts; attempt++ {
		var body io.Reader
		if encoded != nil {
			body = bytes.NewReader(encoded)
		}
		req, err := http.NewRequestWithContext(ctx, method, base+path, body)
		if err != nil {
			return fmt.Errorf("polar: build %s %s: %w", method, path, err)
		}
		req.Header.Set("Authorization", "Bearer "+p.apiKey)
		req.Header.Set("Accept", "application/json")
		if in != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		// Only attach the key on calls that are safe to replay anyway:
		// besides Polar ignoring it, Go's http.Transport treats any
		// request carrying Idempotency-Key as replayable and re-sends it
		// by itself after an early connection failure
		// (net/http Request.isReplayable). On a single-attempt
		// money-moving write that would be a hidden second POST.
		if idem != "" && retryable {
			req.Header.Set("Idempotency-Key", idem)
		}
		resp, err := client.Do(req)
		if err != nil {
			if !retryable || attempt == maxRequestAttempts || ctx.Err() != nil {
				return err
			}
			if err := waitPolarRetry(ctx, retryBaseDelayFor(attempt, "")); err != nil {
				return err
			}
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			errorBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
			_ = resp.Body.Close()
			apiErr := &APIError{Status: resp.StatusCode, Body: string(errorBody)}
			if !retryable || !retryablePolarStatus(resp.StatusCode) || attempt == maxRequestAttempts {
				return apiErr
			}
			if err := waitPolarRetry(ctx, retryBaseDelayFor(attempt, resp.Header.Get("Retry-After"))); err != nil {
				return err
			}
			continue
		}
		if out == nil || resp.StatusCode == http.StatusNoContent {
			_ = resp.Body.Close()
			return nil
		}
		err = httpjson.Decode(resp.Body, maxResponseBody, out)
		_ = resp.Body.Close()
		if err != nil {
			return fmt.Errorf("polar: decode %s %s: %w", method, path, err)
		}
		return nil
	}
	return errors.New("polar: request attempts exhausted")
}

func retryablePolarStatus(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500
}

func retryBaseDelayFor(attempt int, retryAfter string) time.Duration {
	if seconds, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && seconds >= 0 {
		return time.Duration(seconds) * time.Second
	}
	return retryBaseDelay * time.Duration(1<<(attempt-1))
}

func waitPolarRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func hasStatus(err error, status int) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == status
}
