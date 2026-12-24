package polar

import "github.com/onebox-faas/faas/pkg/api"

const (
	// DefaultUsageEventName is the event name used by the meterd compute
	// pusher. The Polar meter must filter on this name and sum
	// metadata.gb_ram_hours.
	DefaultUsageEventName = "faas_ram_usage"
	// DefaultEgressUsageEventName is the event name reserved for canonical
	// host-interface egress. It is inert while EgressBillingMode is off.
	DefaultEgressUsageEventName = "faas_egress_usage"
	// DefaultObjectStorageUsageEventName is the event name reserved for
	// immutable UTC-month object-storage charges.
	DefaultObjectStorageUsageEventName = "faas_object_storage_usage"
	// DefaultManagedPostgresUsageEventName is the event name reserved for
	// managed PostgreSQL overage charges (ADR-20261031110037).
	DefaultManagedPostgresUsageEventName = "faas_managed_postgres_usage"
	// DefaultSandboxStorageUsageEventName is the event name reserved for
	// paused sandbox storage charges (ADR-20261122132055 §8 amendment 2).
	DefaultSandboxStorageUsageEventName = "faas_sandbox_storage_usage"

	EgressBillingOff    = "off"
	EgressBillingShadow = "shadow"
	EgressBillingLive   = "live"

	ObjectStorageBillingOff    = "off"
	ObjectStorageBillingShadow = "shadow"
	ObjectStorageBillingLive   = "live"

	ManagedPostgresBillingOff    = "off"
	ManagedPostgresBillingShadow = "shadow"
	ManagedPostgresBillingLive   = "live"

	SandboxStorageBillingOff    = "off"
	SandboxStorageBillingShadow = "shadow"
	SandboxStorageBillingLive   = "live"
)

// Config is the Polar on-disk settings. Polar product, meter, and webhook
// resources are intentionally configured in the Polar dashboard; this
// provider only stores their stable IDs and sends/normalizes runtime traffic.
type Config struct {
	// APIKey is a Polar organization access token. The canonical environment
	// variable is FAAS_POLAR_ACCESS_TOKEN; APIKey is retained as the local
	// config name because the billing loader already uses that vocabulary for
	// Stripe and Paddle.
	APIKey string `toml:"api_key"`
	// WebhookSecret is the Standard Webhooks secret for the Polar endpoint.
	WebhookSecret string `toml:"webhook_secret"`
	// Sandbox selects sandbox-api.polar.sh instead of api.polar.sh.
	Sandbox bool `toml:"sandbox"`
	// ToleranceSeconds is the accepted webhook timestamp age in either
	// direction. The default is five minutes.
	ToleranceSeconds int `toml:"webhook_tolerance_seconds"`

	// Product IDs for the recurring paid plans. Free is local-only and has no
	// Polar product. Products should contain both the fixed recurring price and
	// the metered price backed by the configured usage meter.
	HobbyProductID string `toml:"hobby_product_id"`
	ProProductID   string `toml:"pro_product_id"`
	ScaleProductID string `toml:"scale_product_id"`

	// UsageEventName must match the name used by the Polar meter filter.
	UsageEventName string `toml:"usage_event_name"`
	// MeterID is the Polar meter UUID used by usage ingestion and
	// reconciliation. It is required in production: the provider validates
	// that every paid product points at this meter before either daemon starts.
	MeterID string `toml:"meter_id"`

	// EgressBillingMode is off, shadow, or live. Off is the default. Shadow
	// calculates monthly net overage and records local delivery receipts, but
	// never posts a Polar event. Live is the only mode that advertises the
	// egress billing capability.
	EgressBillingMode string `toml:"egress_billing_mode"`
	// EgressBillingFrom is the explicit RFC3339 UTC-hour activation boundary.
	// Older durable windows are acknowledged locally and never sent.
	EgressBillingFrom string `toml:"egress_billing_from"`
	// EgressUsageEventName and EgressMeterID identify a separate Polar meter
	// that sums metadata.egress_gib. They must not reuse the compute meter.
	EgressUsageEventName string `toml:"egress_usage_event_name"`
	EgressMeterID        string `toml:"egress_meter_id"`
	// EgressMillicentsPerGiB is the catalog price for one GiB above the
	// calendar-month allowance. Polar prices have cent precision, so runtime
	// validation rejects values that are not a whole number of US cents.
	EgressMillicentsPerGiB int64 `toml:"egress_millicents_per_gib"`
	// Included egress is configured explicitly per paid plan. No defaults are
	// guessed: shadow/live startup fails until all three values are positive.
	HobbyIncludedEgressGiB int64 `toml:"hobby_included_egress_gib"`
	ProIncludedEgressGiB   int64 `toml:"pro_included_egress_gib"`
	ScaleIncludedEgressGiB int64 `toml:"scale_included_egress_gib"`

	// ObjectStorageBillingMode independently gates month-close object-storage
	// charges. Shadow records the would-be charge locally, while live emits one
	// idempotent event per immutable billing record.
	ObjectStorageBillingMode string `toml:"object_storage_billing_mode"`
	// ObjectStorageBillingFrom is an RFC3339 UTC-month activation boundary.
	// Closed periods before it are acknowledged and never sent later.
	ObjectStorageBillingFrom string `toml:"object_storage_billing_from"`
	// ObjectStorageUsageEventName and ObjectStorageMeterID identify a third
	// Polar meter that sums metadata.charge_millicents. Each meter unit costs
	// 0.001 US cents, preserving Gregale's integer-millicent ledger exactly.
	ObjectStorageUsageEventName string `toml:"object_storage_usage_event_name"`
	ObjectStorageMeterID        string `toml:"object_storage_meter_id"`
	// ManagedPostgresBillingMode gates managed PostgreSQL overage charges
	// (ADR-20261031110037): off (default), shadow (recorded, never sent) or
	// live. ManagedPostgresBillingFrom is an RFC3339 UTC-month boundary.
	ManagedPostgresBillingMode string `toml:"managed_postgres_billing_mode"`
	ManagedPostgresBillingFrom string `toml:"managed_postgres_billing_from"`
	// ManagedPostgresHistoryBillingFrom is the first UTC month (RFC3339)
	// whose restore history and snapshot storage past the plan's included
	// history are charged (ADR-20261123062111). Empty charges none; earlier
	// months only log what they would have charged.
	ManagedPostgresHistoryBillingFrom string `toml:"managed_postgres_history_billing_from"`
	// ManagedPostgresUsageEventName and ManagedPostgresMeterID identify a
	// fourth Polar meter that sums metadata.charge_millicents, priced at
	// 0.001 cents per unit like the object-storage meter.
	ManagedPostgresUsageEventName string `toml:"managed_postgres_usage_event_name"`
	ManagedPostgresMeterID        string `toml:"managed_postgres_meter_id"`
	// SandboxStorageBillingMode gates paused sandbox storage charges
	// (ADR-20261122132055 §8 amendment 2): off (default), shadow (recorded,
	// never sent) or live. SandboxStorageBillingFrom is an RFC3339 UTC-month
	// boundary; months before it are never sent. The event and meter are a
	// separate Polar meter summing metadata.charge_millicents at 0.001 US
	// cents a unit, like object storage's.
	SandboxStorageBillingMode    string `toml:"sandbox_storage_billing_mode"`
	SandboxStorageBillingFrom    string `toml:"sandbox_storage_billing_from"`
	SandboxStorageUsageEventName string `toml:"sandbox_storage_usage_event_name"`
	SandboxStorageMeterID        string `toml:"sandbox_storage_meter_id"`
	// GPUEndpointBillingMode gates GPU endpoint charges (ADR-20261224103256):
	// off (default) or live. GPUEndpointBillingFrom is the first UTC month
	// (RFC3339) that is charged. The event and meter are a separate Polar
	// meter summing metadata.charge_millicents at 0.001 US cents a unit.
	GPUEndpointBillingMode    string `toml:"gpu_endpoint_billing_mode"`
	GPUEndpointBillingFrom    string `toml:"gpu_endpoint_billing_from"`
	GPUEndpointUsageEventName string `toml:"gpu_endpoint_usage_event_name"`
	GPUEndpointMeterID        string `toml:"gpu_endpoint_meter_id"`
	// SuccessURL and ReturnURL are optional hosted-checkout redirects.
	SuccessURL string `toml:"success_url"`
	ReturnURL  string `toml:"return_url"`
	// BaseURL exists for local HTTP contract tests and private API proxies. In
	// production leave it empty so Sandbox selects Polar's documented host.
	BaseURL string `toml:"base_url"`
}

// Defaults fills in safe non-secret defaults. Product IDs and credentials
// remain empty because they are deployment-specific.
func (c *Config) Defaults() {
	if c == nil {
		return
	}
	if c.ToleranceSeconds <= 0 {
		c.ToleranceSeconds = 300
	}
	if c.UsageEventName == "" {
		c.UsageEventName = DefaultUsageEventName
	}
	if c.EgressBillingMode == "" {
		c.EgressBillingMode = EgressBillingOff
	}
	if c.EgressUsageEventName == "" {
		c.EgressUsageEventName = DefaultEgressUsageEventName
	}
	if c.EgressMillicentsPerGiB == 0 {
		c.EgressMillicentsPerGiB = api.EgressOverageMillicentsPerGiB
	}
	// The included egress a plan bills from is the egress meterd stops the
	// plan at while egress is unbilled (ADR-20261103131742); an unset value
	// takes the plan's limits.go allowance.
	for plan, included := range map[api.Plan]*int64{
		api.PlanHobby: &c.HobbyIncludedEgressGiB,
		api.PlanPro:   &c.ProIncludedEgressGiB,
		api.PlanScale: &c.ScaleIncludedEgressGiB,
	} {
		if *included == 0 {
			*included = api.MustLimitsFor(plan).MonthlyEgressGiB
		}
	}
	if c.ObjectStorageBillingMode == "" {
		c.ObjectStorageBillingMode = ObjectStorageBillingOff
	}
	if c.ObjectStorageUsageEventName == "" {
		c.ObjectStorageUsageEventName = DefaultObjectStorageUsageEventName
	}
	if c.ManagedPostgresBillingMode == "" {
		c.ManagedPostgresBillingMode = ManagedPostgresBillingOff
	}
	if c.ManagedPostgresUsageEventName == "" {
		c.ManagedPostgresUsageEventName = DefaultManagedPostgresUsageEventName
	}
	if c.SandboxStorageBillingMode == "" {
		c.SandboxStorageBillingMode = SandboxStorageBillingOff
	}
	if c.SandboxStorageUsageEventName == "" {
		c.SandboxStorageUsageEventName = DefaultSandboxStorageUsageEventName
	}
	if c.GPUEndpointBillingMode == "" {
		c.GPUEndpointBillingMode = GPUEndpointBillingOff
	}
	if c.GPUEndpointUsageEventName == "" {
		c.GPUEndpointUsageEventName = DefaultGPUEndpointUsageEventName
	}
}
