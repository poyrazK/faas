package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"time"
)

// ObjectStoragePolicy is an operator safety budget, not a plan price or a
// promise that already-issued capabilities can be revoked.
type ObjectStoragePolicy struct {
	// Gateway safety mode is prospective, has no provider-cost ceiling, and
	// bills stored bytes only, from Gregale's own meter (ADR-20261024132844).
	// Empty mode preserves provider reports.
	AccountingMode           string     `json:"accounting_mode,omitempty"`
	GatewayMeteringSince     *time.Time `json:"gateway_metering_since,omitempty"`
	MaxAccountBytes          int64      `json:"max_account_bytes"`
	MaxBucketBytes           int64      `json:"max_bucket_bytes"`
	MaxAccountKeys           int64      `json:"max_account_keys"`
	MaxMonthlyCostMillicents int64      `json:"max_monthly_cost_millicents"`
	MaxMonthlyRequests       int64      `json:"max_monthly_requests"`
	MaxMonthlyEgressBytes    int64      `json:"max_monthly_egress_bytes"`
	MaxMonthlyAuthorizations int64      `json:"max_monthly_authorizations"`
	MaxReportAgeSeconds      int64      `json:"max_report_age_seconds"`
	// AnonymousReads marks a policy evaluated for an anonymous public-mount
	// read. Plan ceilings then scale the monthly request, egress,
	// authorization and cost ceilings to PublicObjectReadCeilingPercent, so
	// strangers can never spend the share private access keeps (H9-S137).
	AnonymousReads bool `json:"-"`
}

// AnonymousReadPolicy is p evaluated for anonymous public-mount reads.
func (p ObjectStoragePolicy) AnonymousReadPolicy() ObjectStoragePolicy {
	p.AnonymousReads = true
	return p
}

func (p ObjectStoragePolicy) Valid() bool {
	if p.GatewaySafety() {
		if p.GatewayMeteringSince == nil || p.GatewayMeteringSince.IsZero() || p.MaxMonthlyCostMillicents != 0 {
			return false
		}
	} else if p.AccountingMode != "" || p.GatewayMeteringSince != nil || p.MaxMonthlyCostMillicents < 1 || p.MaxMonthlyCostMillicents > MaxObjectStoragePolicyValue {
		return false
	}
	for _, v := range []int64{p.MaxAccountBytes, p.MaxBucketBytes, p.MaxAccountKeys, p.MaxMonthlyRequests, p.MaxMonthlyEgressBytes, p.MaxMonthlyAuthorizations} {
		if v < 1 || v > MaxObjectStoragePolicyValue {
			return false
		}
	}
	return p.MaxAccountKeys <= MaxObjectStorageAccountKeys && p.MaxBucketBytes <= p.MaxAccountBytes && p.MaxReportAgeSeconds >= 60 && p.MaxReportAgeSeconds <= MaxObjectStorageReportAgeSeconds
}

const ObjectStorageGatewaySafetyV1 = "gateway_safety_v1"

func (p ObjectStoragePolicy) GatewaySafety() bool {
	return p.AccountingMode == ObjectStorageGatewaySafetyV1
}

// ObjectStorageUsageReport is an authoritative cumulative UTC-month report
// from an operator's provider adapter. Costs are EUR millicents (not invoices).
// Counters must include actual provider traffic, not URL issuance counts.
type ObjectStorageUsageReport struct {
	AccountID          string    `json:"account_id"`
	BackendID          string    `json:"backend_id"`
	BackendFingerprint string    `json:"backend_fingerprint"`
	Source             string    `json:"source"`
	PeriodStart        time.Time `json:"period_start"`
	ObservedAt         time.Time `json:"observed_at"`
	StoredByteHours    int64     `json:"stored_byte_hours"`
	RequestCount       int64     `json:"request_count"`
	EgressBytes        int64     `json:"egress_bytes"`
	CostMillicents     int64     `json:"cost_millicents"`
}

// UnmarshalJSON distinguishes an explicit zero measurement from missing or
// null data. Custom decoding must also reject unknown fields itself.
func (r *ObjectStorageUsageReport) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	required := []string{"account_id", "backend_id", "backend_fingerprint", "source", "period_start", "observed_at", "stored_byte_hours", "request_count", "egress_bytes", "cost_millicents"}
	if len(fields) != len(required) {
		return errors.New("incomplete or unknown object storage usage fields")
	}
	for _, key := range required {
		if value, ok := fields[key]; !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return errors.New("missing object storage usage measurement")
		}
	}
	type plain ObjectStorageUsageReport
	return json.Unmarshal(data, (*plain)(r))
}

type ObjectStorageUsage struct {
	// Legacy numeric fields remain wire-compatible. Entries here are unknown
	// rather than measured zeros and must never be used to calculate charges.
	UnavailableMeters []string  `json:"unavailable_meters,omitempty"`
	ObservedBytes     int64     `json:"observed_bytes"`
	CapacityBytes     int64     `json:"capacity_bytes"`
	CapacityKeys      int64     `json:"capacity_keys"`
	StoredByteHours   int64     `json:"stored_byte_hours"`
	RequestCount      int64     `json:"request_count"`
	EgressBytes       int64     `json:"egress_bytes"`
	CostMillicents    int64     `json:"cost_millicents"`
	Authorizations    int64     `json:"authorizations"`
	Fresh             bool      `json:"fresh"`
	PeriodStart       time.Time `json:"period_start"`
}

// ObjectStoragePricing is an operator-supplied customer rate card. Rates are
// integer millicents (1000 millicents = 1 cent) and are deliberately separate
// from ObjectStoragePolicy, which contains safety ceilings rather than prices.
// A nil pricing configuration means that Gregale reports upstream usage/cost
// only and does not estimate a customer charge.
type ObjectStoragePricing struct {
	Currency                     string `json:"currency"`
	StorageMillicentsPerGiBMonth int64  `json:"storage_millicents_per_gib_month"`
	RequestsMillicentsPerMillion int64  `json:"requests_millicents_per_million"`
	EgressMillicentsPerGiB       int64  `json:"egress_millicents_per_gib"`
}

// Chargeable reports usage whose priced meters are all measured. Provider
// cost is never part of a customer charge, so its absence does not matter;
// gateway-safety accounting never knows it (ADR-20261024132844).
func (u ObjectStorageUsage) Chargeable() bool {
	for _, m := range u.UnavailableMeters {
		if m != "cost_millicents" {
			return false
		}
	}
	return true
}

// StorageOnly reports a rate card that charges stored bytes only, as
// ADR-1430 prices object storage: requests and egress are free.
func (p ObjectStoragePricing) StorageOnly() bool {
	return p.RequestsMillicentsPerMillion == 0 && p.EgressMillicentsPerGiB == 0
}

// PublishedObjectStoragePricing is the rate card customers are billed:
// ADR-1430's storage price in the billing currency, with requests and egress
// free. apid refuses a registry whose pricing differs from it.
func PublishedObjectStoragePricing() ObjectStoragePricing {
	return ObjectStoragePricing{Currency: BillingCurrency, StorageMillicentsPerGiBMonth: ObjectStorageMillicentsPerGiBMonth}
}

func (p ObjectStoragePricing) Valid() bool {
	if len(p.Currency) != 3 {
		return false
	}
	for i := 0; i < len(p.Currency); i++ {
		if p.Currency[i] < 'A' || p.Currency[i] > 'Z' {
			return false
		}
	}
	for _, v := range []int64{p.StorageMillicentsPerGiBMonth, p.RequestsMillicentsPerMillion, p.EgressMillicentsPerGiB} {
		if v < 0 || v > MaxObjectStoragePolicyValue {
			return false
		}
	}
	return true
}

// ObjectStorageAllowance is usage included in an account's plan, in
// month-close billing units (ADR-1320). It is removed from each meter before
// pricing; usage below it is never charged. The zero value includes nothing.
type ObjectStorageAllowance struct {
	StoredByteHours int64
	Requests        int64
	EgressBytes     int64
}

// Valid reports whether every component is a representable non-negative
// quantity.
func (a ObjectStorageAllowance) Valid() bool {
	for _, v := range []int64{a.StoredByteHours, a.Requests, a.EgressBytes} {
		if v < 0 || v > MaxObjectStoragePolicyValue {
			return false
		}
	}
	return true
}

// ObjectStorageCharge is the deterministic estimate for the current UTC
// month. Components are rounded up independently to one millicent so a
// configured non-zero rate cannot be under-collected by fractional units.
// It is an estimate until a billing-provider adapter posts the corresponding
// line item; it is not itself an invoice or a payment authorization.
type ObjectStorageCharge struct {
	Currency           string `json:"currency"`
	StorageMillicents  int64  `json:"storage_millicents"`
	RequestsMillicents int64  `json:"requests_millicents"`
	EgressMillicents   int64  `json:"egress_millicents"`
	TotalMillicents    int64  `json:"total_millicents"`
}

// ObjectBucketUploadCapacity is a quota snapshot for writes to one bucket.
type ObjectBucketUploadCapacity struct {
	Fresh                     bool                             `json:"fresh"`
	BillingScope              string                           `json:"billing_scope"`
	BucketAvailableBytes      *int64                           `json:"bucket_available_bytes,omitempty"`
	SharedAvailableBytes      *int64                           `json:"shared_available_bytes,omitempty"`
	UnfinishedUploads         int64                            `json:"unfinished_uploads"`
	InventoryBytes            *int64                           `json:"inventory_bytes,omitempty"`
	InventoryObservedAt       *time.Time                       `json:"inventory_observed_at,omitempty"`
	BucketCapacityBytes       *int64                           `json:"bucket_capacity_bytes,omitempty"`
	MultipartReservedBytes    *int64                           `json:"multipart_reserved_bytes,omitempty"`
	FixedMultipartUploadBytes *int64                           `json:"fixed_multipart_upload_bytes,omitempty"`
	VersionInventory          *ObjectVersionInventoryBreakdown `json:"version_inventory,omitempty"`
}

// ObjectVersionInventoryBreakdown describes the bytes in one completed all-version inventory.
type ObjectVersionInventoryBreakdown struct {
	CurrentBytes         int64 `json:"current_bytes"`
	RetainedVersionBytes int64 `json:"retained_version_bytes"`
	DeleteMarkerBytes    int64 `json:"delete_marker_bytes"`
}

type ObjectStorageUsageResponse struct {
	Usage       ObjectStorageUsage   `json:"usage"`
	Policy      ObjectStoragePolicy  `json:"policy"`
	Charges     *ObjectStorageCharge `json:"charges,omitempty"`
	BillingMode string               `json:"billing_mode"`
	BillingFrom *time.Time           `json:"billing_from,omitempty"`
	// OverCeiling is set while the account stores more than its ceiling:
	// the excess is deleted on DeletionScheduledAt unless the account gets
	// back under it first (ADR-20261111123000).
	OverCeiling *ObjectStorageOverCeilingDeletion `json:"over_ceiling,omitempty"`
}

// ObjectStorageOverCeilingDeletion is the deletion an account storing more
// than its ceiling faces (ADR-20261111123000). ExcessBytes is what it stored
// above the ceiling at the last sweep.
type ObjectStorageOverCeilingDeletion struct {
	OverCeilingSince    time.Time `json:"over_ceiling_since"`
	DeletionScheduledAt time.Time `json:"deletion_scheduled_at"`
	ExcessBytes         int64     `json:"excess_bytes"`
}
