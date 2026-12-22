package api

import (
	"regexp"
	"slices"
	"time"
)

var managedPostgresDatabaseName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

// ValidManagedPostgresDatabaseName reports whether name can identify a managed PostgreSQL database.
func ValidManagedPostgresDatabaseName(name string) bool {
	return managedPostgresDatabaseName.MatchString(name)
}

// ManagedPostgresPlanLimits is the customer-facing allowance for managed
// PostgreSQL. Provider adapters may impose a lower ceiling, but never raise
// these plan limits.
type ManagedPostgresPlanLimits struct {
	// NotIncluded marks a plan that includes no managed PostgreSQL at all
	// (Free, ADR-20261110184700): it creates none, and every database its
	// subject still holds, say after a paid plan ended, is past the plan.
	// The zero value with DatabasesMax 0 is an unknown plan instead, which
	// suspends nothing.
	NotIncluded  bool
	DatabasesMax int
	// StorageLimitBytes is the account's pooled storage (ADR-1430): every
	// database together, and so also the most one database may use. The pool
	// is held as the account's monthly storage byte-seconds ceiling.
	StorageLimitBytes int64
	// MonthlyComputeUnitSeconds is the account's included compute across all
	// databases per UTC month (ADR-1430). Until compute overage is billed it is
	// a ceiling; zero keeps the operator's.
	MonthlyComputeUnitSeconds int64
	RestoreWindowSeconds      int64
	DevelopmentAllowed        bool
	BurstableAllowed          bool
	ProductionAllowed         bool
	// AlwaysOnAllowed is deliberately disabled for the current bundled plans.
	// Keeping this as an entitlement makes the future always-on tier explicit
	// instead of allowing a customer request to bypass the COGS guardrail.
	AlwaysOnAllowed bool
	// OverageOnByDefault turns compute overage on for a subject that never
	// chose (ADR-20261025094915 amendment 2026-11-11): its databases keep
	// running past the monthly compute allowance, up to twice it, and the
	// excess is billed. An explicit choice either way always wins. Only Scale,
	// whose production databases should not stop mid-month, has it.
	OverageOnByDefault bool
}

const (
	managedPostgresGiB                 int64 = 1 << 30
	managedPostgresComputeUnitHour     int64 = 60 * 60
	managedPostgresRestoreWindowSecond int64 = 7 * 24 * 60 * 60
)

// managedPostgresPlanLimits follows the October 2026 COGS report (ADR-1430):
// databases, highest service class, pooled storage and monthly compute units.
// Free includes no managed PostgreSQL (ADR-20261110184700).
var managedPostgresPlanLimits = map[Plan]ManagedPostgresPlanLimits{
	PlanFree: {NotIncluded: true},
	PlanHobby: {DatabasesMax: 1, StorageLimitBytes: managedPostgresGiB, MonthlyComputeUnitSeconds: 25 * managedPostgresComputeUnitHour,
		RestoreWindowSeconds: managedPostgresRestoreWindowSecond, DevelopmentAllowed: true},
	PlanPro: {DatabasesMax: 3, StorageLimitBytes: 5 * managedPostgresGiB, MonthlyComputeUnitSeconds: 75 * managedPostgresComputeUnitHour,
		RestoreWindowSeconds: managedPostgresRestoreWindowSecond, DevelopmentAllowed: true, BurstableAllowed: true},
	PlanScale: {DatabasesMax: 10, StorageLimitBytes: 20 * managedPostgresGiB, MonthlyComputeUnitSeconds: 200 * managedPostgresComputeUnitHour,
		RestoreWindowSeconds: managedPostgresRestoreWindowSecond, DevelopmentAllowed: true, BurstableAllowed: true, ProductionAllowed: true,
		OverageOnByDefault: true},
}

// ManagedPostgresOverageDefaultPlans lists the plans whose compute overage is
// on for a subject that never chose, sorted; the overage biller lists those
// subjects for billing.
func ManagedPostgresOverageDefaultPlans() []string {
	var plans []string
	for plan, limits := range managedPostgresPlanLimits {
		if limits.OverageOnByDefault {
			plans = append(plans, string(plan))
		}
	}
	slices.Sort(plans)
	return plans
}

// ManagedPostgresOverageEffective is a subject's compute overage: its stored
// choice when it made one, else its plan's default.
func ManagedPostgresOverageEffective(p Plan, enabled, chosen bool) bool {
	if chosen {
		return enabled
	}
	limits, ok := managedPostgresPlanLimits[p]
	return ok && limits.OverageOnByDefault
}

// ManagedPostgresPlanDatabasesMax is the most databases any plan allows. A
// production registry must allow at least this many per account, or a plan
// would get fewer than it sells (ADR-20261031091607).
func ManagedPostgresPlanDatabasesMax() int {
	most := 0
	for _, limits := range managedPostgresPlanLimits {
		most = max(most, limits.DatabasesMax)
	}
	return most
}

// ManagedPostgresIncluded reports whether plan p includes managed PostgreSQL:
// a known plan with at least one database.
func ManagedPostgresIncluded(p Plan) bool {
	limits, ok := managedPostgresPlanLimits[p]
	return ok && !limits.NotIncluded && limits.DatabasesMax > 0
}

// ManagedPostgresLimitsFor returns a copy of the closed-set entitlement for p.
func ManagedPostgresLimitsFor(p Plan) (ManagedPostgresPlanLimits, bool) {
	limits, ok := managedPostgresPlanLimits[p]
	return limits, ok
}

type ManagedPostgresDatabase struct {
	Health                  *ManagedPostgresHealth `json:"health,omitempty"`
	ID                      string                 `json:"id"`
	Name                    string                 `json:"name"`
	Region                  string                 `json:"region"`
	PostgresMajor           int                    `json:"postgres_major"`
	ServiceClass            string                 `json:"service_class"`
	Availability            string                 `json:"availability"`
	ScaleToZero             bool                   `json:"scale_to_zero"`
	SuspendTimeoutSeconds   int64                  `json:"suspend_timeout_seconds,omitempty"` // scale-to-zero only: idle seconds before suspend
	SuspendTimeoutCustom    bool                   `json:"suspend_timeout_custom,omitempty"`  // the database's own value, not the default
	WakeWithApp             bool                   `json:"wake_with_app,omitempty"`           // starts when a bound app wakes (ADR-20261125105038)
	StorageLimitBytes       int64                  `json:"storage_limit_bytes"`
	RestoreWindowSeconds    int64                  `json:"restore_window_seconds"`
	RestoreSourceDatabaseID string                 `json:"restore_source_database_id,omitempty"`
	RestorePointInTime      string                 `json:"restore_point_in_time,omitempty"`
	MaskedBranch            bool                   `json:"masked_branch,omitempty"`
	State                   string                 `json:"state"`
	LastErrorCode           string                 `json:"last_error_code,omitempty"`
	CreatedAt               string                 `json:"created_at"`
	UpdatedAt               string                 `json:"updated_at"`
	DeletedAt               string                 `json:"deleted_at,omitempty"`
	// RestorableUntil is set while a customer's delete is scheduled: until
	// then the database can be undeleted, and after it the database is purged.
	RestorableUntil string `json:"restorable_until,omitempty"`
	// RestoreSlotUntil is set while a restored database is one past the
	// plan's database limit (ADR-20261031123259). It becomes an ordinary
	// database once the account has room; otherwise its delete is scheduled
	// at this time.
	RestoreSlotUntil string `json:"restore_slot_until,omitempty"`
	// ExpiresAt is set on a restore made with ttl_seconds (a branch;
	// ADR-20261106103654): its bindings are revoked and it is purged then.
	ExpiresAt string `json:"expires_at,omitempty"`
	// PlanExcess is set while the plan no longer includes the database and
	// it is suspended (ADR-20261102125208): database_limit when it ranks
	// past the plan's database limit, oldest first, or service_class when
	// the plan does not include its class. Upgrading, deleting a database
	// or resizing to an included class resumes it.
	PlanExcess string `json:"plan_excess,omitempty"`
	// Hold says why the platform stops this database's compute and refuses
	// its connections while its state stays ready (ADR-20261110160000
	// amendment 2026-11-10): compute_ceiling (the account used its monthly
	// compute ceiling), egress (this database sent its own monthly egress
	// allowance, amendment 2026-11-11), inactive (the account is suspended), plan_excess
	// (see PlanExcess) or preview (a PR preview database once the account
	// used 80% of its compute). Omitted while nothing holds it. It is read
	// from the same rules as the cap sweep, which applies them within a few
	// minutes.
	Hold string `json:"hold,omitempty"`
	// RestoreRange contains retention-based restore bounds. When provider
	// retention is unknown, it can contain the configured bounds.
	RestoreRange *ManagedPostgresRestoreRange `json:"restore_range,omitempty"`
	// RestoreReadiness is produced by the single-database metadata read.
	RestoreReadiness *ManagedPostgresRestoreReadiness `json:"restore_readiness,omitempty"`
	// LatestRestoreVerification is produced by the single-database metadata read.
	LatestRestoreVerification *ManagedPostgresRestoreVerification `json:"latest_restore_verification,omitempty"`
	// LatestRestoreDrill describes the latest successful SQL check for this source.
	LatestRestoreDrill *ManagedPostgresRestoreDrillRun `json:"latest_restore_drill,omitempty"`
	// LatestRestoreDrillAttempt includes running or failed checks for the current source.
	LatestRestoreDrillAttempt *ManagedPostgresRestoreDrillRun `json:"latest_restore_drill_attempt,omitempty"`
	// Labels are the database's key/value labels (ADR-20261031100025), on its
	// list and read while the resource-labels capability is on for the
	// caller. Labels are not secret.
	Labels map[string]string `json:"labels,omitempty"`
	// Previews is what this database gives PR preview environments
	// (ADR-20261102123523): "empty", "copy" or "masked"; omitted when off.
	Previews string `json:"previews,omitempty"`
	// Preview is set on a database a PR preview environment or a developer
	// session owns: it is purged with the environment.
	Preview *ManagedPostgresPreviewOwner `json:"preview,omitempty"`
}

// ManagedPostgresPreviewOwner names the environment that owns a database: the
// production database it stands in for and the pull request, or for a
// developer session's copy the session app (PRNumber is then 0).
type ManagedPostgresPreviewOwner struct {
	SourceDatabaseID string `json:"source_database_id"`
	PRNumber         int    `json:"pr_number"`
	DeveloperAppID   string `json:"developer_app_id,omitempty"`
}

// SetManagedPostgresPreviewsRequest sets what a database gives PR preview
// environments (ADR-20261102123523).
type SetManagedPostgresPreviewsRequest struct {
	Previews      string                               `json:"previews"`
	MaskingPolicy *ManagedPostgresPreviewMaskingPolicy `json:"masking_policy,omitempty"`
}

type ManagedPostgresPreviewMaskingPolicy struct {
	Tables []ManagedPostgresMaskedTable `json:"tables"`
}

// ManagedPostgresRestoreRange bounds a restore's point_in_time: from
// Earliest up to Latest, the time the response was made (exclusive).
type ManagedPostgresRestoreRange struct {
	Earliest string `json:"earliest"`
	Latest   string `json:"latest"`
}

// ManagedPostgresRestoreReadiness describes provider retention policy and
// confirmed history bounds when available. A restore verifies the data itself.
type ManagedPostgresRestoreReadiness struct {
	Status                  string                       `json:"status"`
	Code                    string                       `json:"code"`
	Detail                  string                       `json:"detail"`
	ConfiguredWindowSeconds int64                        `json:"configured_window_seconds"`
	EffectiveWindowSeconds  *int64                       `json:"effective_window_seconds,omitempty"`
	Range                   *ManagedPostgresRestoreRange `json:"range,omitempty"`
	ObservedAt              string                       `json:"observed_at,omitempty"`
}

// RestoreEvidence leaves the effective window unknown when an older API
// returns only configured restore bounds.
func (d ManagedPostgresDatabase) RestoreEvidence() ManagedPostgresRestoreReadiness {
	if d.RestoreReadiness != nil {
		return *d.RestoreReadiness
	}
	return UnknownManagedPostgresRestoreReadiness(d.RestoreWindowSeconds)
}

// UnknownManagedPostgresRestoreReadiness records the configured window while
// provider retention is unavailable.
func UnknownManagedPostgresRestoreReadiness(configuredSeconds int64) ManagedPostgresRestoreReadiness {
	return ManagedPostgresRestoreReadiness{
		Status: "unknown", Code: "restore_window_unknown",
		Detail:                  "Provider restore retention has not been confirmed.",
		ConfiguredWindowSeconds: configuredSeconds,
	}
}

// ManagedPostgresRestoreVerification describes recorded provider lineage for
// a restored copy. TargetState is its current lifecycle state.
type ManagedPostgresRestoreVerification struct {
	Status           string `json:"status"`
	Code             string `json:"code"`
	Detail           string `json:"detail"`
	PointInTime      string `json:"point_in_time,omitempty"`
	VerifiedAt       string `json:"verified_at,omitempty"`
	TargetDatabaseID string `json:"target_database_id,omitempty"`
	TargetState      string `json:"target_state,omitempty"`
}

// RestoreVerificationEvidence reports unknown when the API omits the evidence.
func (d ManagedPostgresDatabase) RestoreVerificationEvidence() ManagedPostgresRestoreVerification {
	if d.LatestRestoreVerification != nil {
		return *d.LatestRestoreVerification
	}
	return UnknownManagedPostgresRestoreVerification()
}

func UnknownManagedPostgresRestoreVerification() ManagedPostgresRestoreVerification {
	return ManagedPostgresRestoreVerification{
		Status: "unknown", Code: "restore_verification_unknown",
		Detail: "Restore lineage verification history is unavailable.",
	}
}

// ManagedPostgresHealth reports cached provider metadata. Healthy does not
// assert application-to-database SQL connectivity; use bindings verify for it.
type ManagedPostgresHealth struct {
	Enabled           bool   `json:"enabled"`
	Status            string `json:"status"`
	Fresh             bool   `json:"fresh"`
	ProviderStatus    string `json:"provider_status"`
	ComputeState      string `json:"compute_state"`
	StaleAfterSeconds int64  `json:"stale_after_seconds"`
	CheckedAt         string `json:"checked_at,omitempty"`
	LastSuccessAt     string `json:"last_success_at,omitempty"`
	LastErrorCode     string `json:"last_error_code,omitempty"`
}

type ManagedPostgresDatabaseList struct {
	Items []ManagedPostgresDatabase `json:"items"`
}

// ManagedPostgresUsageResponse is the customer-safe monthly usage view. The
// meters are provider-neutral quantities used for guardrails; provider costs,
// backend IDs, and credentials are deliberately not part of this response.
// StorageByteSecondsLimit is the plan's aggregate storage entitlement across
// its database slots, expressed in the same canonical unit as usage.
type ManagedPostgresUsageResponse struct {
	PeriodStart                 time.Time  `json:"period_start"`
	ObservedAt                  *time.Time `json:"observed_at,omitempty"`
	PolicyEnabled               bool       `json:"policy_enabled"`
	Fresh                       bool       `json:"fresh"`
	GuardrailState              string     `json:"guardrail_state"`
	ReadyDatabases              int        `json:"ready_databases"`
	DatabaseLimit               int        `json:"database_limit"`
	StorageLimitBytes           int64      `json:"storage_limit_bytes"`
	ComputeUnitSeconds          int64      `json:"compute_unit_seconds"`
	StorageByteSeconds          int64      `json:"storage_byte_seconds"`
	StorageByteSecondsLimit     int64      `json:"storage_byte_seconds_limit"`
	StorageByteSecondsRemaining int64      `json:"storage_byte_seconds_remaining"`
	HistoryByteSeconds          int64      `json:"history_byte_seconds"`
	// SnapshotByteSeconds is snapshot storage, apart from restore history,
	// and IncludedHistoryBytes the history the plan includes for the month
	// (ADR-20261123062111).
	SnapshotByteSeconds  int64 `json:"snapshot_byte_seconds"`
	IncludedHistoryBytes int64 `json:"included_history_bytes"`
	// HistoryState is limited while restore history and snapshots passed
	// twice the included history this month with overage off: the
	// databases keep a 24-hour restore window until the 1st of the next
	// month, or until overage is turned on (ADR-20261123062111 D2). It is
	// normal otherwise, and absent while the limit is not enforced.
	HistoryState string `json:"history_state,omitempty"`
	EgressBytes  int64  `json:"egress_bytes"`
	// Compute caps on running databases (ADR-20261025094915). The allowance is
	// the plan's monthly compute; the ceiling is where running databases are
	// suspended. ComputeCapState is healthy, warning (at 80% of the allowance),
	// overage (past the allowance while the account allows overage) or
	// suspended, and reports suspended only while caps are enforced.
	ComputeAllowanceUnitSeconds int64  `json:"compute_allowance_unit_seconds,omitempty"`
	ComputeCeilingUnitSeconds   int64  `json:"compute_ceiling_unit_seconds,omitempty"`
	ComputeCapState             string `json:"compute_cap_state,omitempty"`
	// OverageEnabled is true while the account runs its databases past the
	// allowance, up to the ceiling (ADR-20261025094915 decision 2).
	OverageEnabled bool `json:"overage_enabled,omitempty"`
	// ComputeSuspendedAt is when the cap suspended the databases this month,
	// present while compute_cap_state is suspended.
	ComputeSuspendedAt *time.Time `json:"compute_suspended_at,omitempty"`
	// EgressAllowanceBytes is each database's own monthly egress allowance,
	// 500 GB as Neon's per project (ADR-20261110160000 amendment 2026-11-11);
	// EgressBytes is what all the databases sent. EgressState is that of the
	// database that sent the most: healthy, warning (at 80% of the hold),
	// overage (past its allowance while the account's egress overage
	// election bills database egress, up to twice it) or held (that database
	// is stopped until the month ends); held is reported only while caps are
	// enforced. Both are omitted on a plan without databases.
	// AppEgressBytes is deprecated and always omitted: apps no longer share
	// the databases' allowance.
	EgressAllowanceBytes int64  `json:"egress_allowance_bytes,omitempty"`
	AppEgressBytes       int64  `json:"app_egress_bytes,omitempty"`
	EgressState          string `json:"egress_state,omitempty"`
	// Hold is set while every database of the account is held:
	// compute_ceiling or inactive, as on each database. Egress holds one
	// database at a time and is reported on that database only.
	Hold string `json:"hold,omitempty"`
	// Databases splits the month's compute by database, most first, with
	// each one's recorded starts and awake time (ADR-20261125231222);
	// omitted when it could not be read.
	Databases []ManagedPostgresDatabaseUsage `json:"databases,omitempty"`
}

// Why the platform holds a managed database (ManagedPostgresDatabase.Hold).
const (
	ManagedPostgresHoldComputeCeiling = "compute_ceiling"
	ManagedPostgresHoldEgress         = "egress"
	ManagedPostgresHoldInactive       = "inactive"
	ManagedPostgresHoldPlanExcess     = "plan_excess"
	ManagedPostgresHoldPreview        = "preview"
)

// ManagedPostgresDefaultMajor is the PostgreSQL major a new database gets
// when the request names none. Project manifests pick the newest offered
// major instead (ADR-20261025111824).
const ManagedPostgresDefaultMajor = 17

// ManagedPostgresUsageResponse.EgressState values.
const (
	ManagedPostgresEgressHealthy = "healthy"
	ManagedPostgresEgressWarning = "warning"
	ManagedPostgresEgressHeld    = "held"
	// ManagedPostgresEgressOverage: past the allowance while the account's
	// egress overage election bills database egress (ADR-20261110160000
	// slice 3); held at twice the allowance.
	ManagedPostgresEgressOverage = "overage"
)

// ManagedPostgresOverage is GET and PUT /v1/postgres/overage. With overage on,
// a paid account's databases keep running past the monthly compute allowance
// until the ceiling, twice the allowance, and are then suspended; with it
// off (the default) they are suspended at the allowance.
type ManagedPostgresOverage struct {
	Enabled                     bool  `json:"enabled"`
	ComputeAllowanceUnitSeconds int64 `json:"compute_allowance_unit_seconds"`
	ComputeCeilingUnitSeconds   int64 `json:"compute_ceiling_unit_seconds"`
}

// ManagedPostgresOverageRequest is the PUT /v1/postgres/overage body.
type ManagedPostgresOverageRequest struct {
	Enabled *bool `json:"enabled"`
}

const (
	ManagedPostgresComputeCapHealthy   = "healthy"
	ManagedPostgresComputeCapWarning   = "warning"
	ManagedPostgresComputeCapOverage   = "overage"
	ManagedPostgresComputeCapSuspended = "suspended"
)

// ManagedPostgresUsageLineItem is an operator-only normalized ledger line.
// Costs are internal COGS/invoice inputs, never customer charges.
type ManagedPostgresUsageLineItem struct {
	Code           string `json:"code"`
	Meter          string `json:"meter"`
	Unit           string `json:"unit"`
	Quantity       int64  `json:"quantity"`
	CostMillicents int64  `json:"cost_millicents"`
}

// ManagedPostgresUsageOperatorResponse is restricted to the operator
// allowlist. It adds account identity, effective safety ceilings, and
// internal cost line items to the customer-safe usage projection.
type ManagedPostgresUsageOperatorResponse struct {
	AccountID                    string                         `json:"account_id"`
	PeriodStart                  time.Time                      `json:"period_start"`
	ObservedAt                   *time.Time                     `json:"observed_at,omitempty"`
	PolicyEnabled                bool                           `json:"policy_enabled"`
	Fresh                        bool                           `json:"fresh"`
	GuardrailState               string                         `json:"guardrail_state"`
	ReadyDatabases               int                            `json:"ready_databases"`
	DatabaseLimit                int                            `json:"database_limit"`
	StorageLimitBytes            int64                          `json:"storage_limit_bytes"`
	ComputeUnitSeconds           int64                          `json:"compute_unit_seconds"`
	StorageByteSeconds           int64                          `json:"storage_byte_seconds"`
	StorageByteSecondsLimit      int64                          `json:"storage_byte_seconds_limit"`
	StorageByteSecondsRemaining  int64                          `json:"storage_byte_seconds_remaining"`
	HistoryByteSeconds           int64                          `json:"history_byte_seconds"`
	SnapshotByteSeconds          int64                          `json:"snapshot_byte_seconds"`
	EgressBytes                  int64                          `json:"egress_bytes"`
	CostMillicents               int64                          `json:"cost_millicents"`
	MaxMonthlyCostMillicents     int64                          `json:"max_monthly_cost_millicents"`
	MaxMonthlyComputeUnitSeconds int64                          `json:"max_monthly_compute_unit_seconds"`
	MaxMonthlyStorageByteSeconds int64                          `json:"max_monthly_storage_byte_seconds"`
	MaxMonthlyHistoryByteSeconds int64                          `json:"max_monthly_history_byte_seconds"`
	MaxMonthlyEgressBytes        int64                          `json:"max_monthly_egress_bytes"`
	LineItems                    []ManagedPostgresUsageLineItem `json:"line_items"`
}

type CreateManagedPostgresDatabaseRequest struct {
	// RequestID reserves the database identity for a durable workflow. Reusing
	// it with another name or configuration is a conflict.
	RequestID            string `json:"request_id,omitempty"`
	Name                 string `json:"name"`
	Region               string `json:"region"`
	PostgresMajor        int    `json:"postgres_major,omitempty"`
	ServiceClass         string `json:"service_class,omitempty"`
	Availability         string `json:"availability,omitempty"`
	ScaleToZero          *bool  `json:"scale_to_zero,omitempty"`
	StorageLimitBytes    int64  `json:"storage_limit_bytes,omitempty"`
	RestoreWindowSeconds int64  `json:"restore_window_seconds,omitempty"`
}

type RestoreManagedPostgresDatabaseRequest struct {
	// Region restores from the database's configured recovery region.
	Region string `json:"region,omitempty"`
	Name   string `json:"name"`
	// PointInTime is an RFC3339 time inside the source's restore range.
	// Empty restores from the latest point (ADR-20261106103654): apid's
	// clock minus a couple of seconds.
	PointInTime string `json:"point_in_time,omitempty"`
	// TTLSeconds, when set, purges the copy that long after it is created
	// (a branch; ADR-20261106103654). From ManagedPostgresBranchTTLMinSeconds
	// to ManagedPostgresBranchTTLMaxSeconds.
	TTLSeconds int64 `json:"ttl_seconds,omitempty"`
}

// The bounds of a restore's ttl_seconds (ADR-20261106103654).
const (
	ManagedPostgresBranchTTLMinSeconds = 300
	ManagedPostgresBranchTTLMaxSeconds = 30 * 24 * 3600
)

type ManagedPostgresBinding struct {
	ID                   string `json:"id"`
	DatabaseID           string `json:"database_id"`
	AppID                string `json:"app_id"`
	Scope                string `json:"scope"`
	EnvironmentKey       string `json:"environment_key"`
	Access               string `json:"access"`
	CredentialGeneration int64  `json:"credential_generation"`
	RotationPending      bool   `json:"rotation_pending"`
	State                string `json:"state"`
	LastErrorCode        string `json:"last_error_code,omitempty"`
	CreatedAt            string `json:"created_at"`
	UpdatedAt            string `json:"updated_at"`
}

type ManagedPostgresBindingList struct {
	Items []ManagedPostgresBinding `json:"items"`
}

// AppPostgresBinding is one live managed PostgreSQL binding of an app, on any
// database it is bound to: the account's, an organization's or an environment
// copy's. Database is the database's name.
type AppPostgresBinding struct {
	ID             string `json:"id"`
	Database       string `json:"database"`
	Scope          string `json:"scope"`
	EnvironmentKey string `json:"environment_key"`
	Access         string `json:"access"`
	State          string `json:"state"`
}

type AppPostgresBindingList struct {
	Items []AppPostgresBinding `json:"items"`
}

type CreateManagedPostgresBindingRequest struct {
	AppID          string `json:"app_id"`
	Scope          string `json:"scope"`
	EnvironmentKey string `json:"environment_key"`
	Access         string `json:"access"`
}

// ManagedPostgresCustomRole is a custom group role declared on a managed
// database (ADR-20261116213000): a NOLOGIN role the platform creates and
// grants to the database's own logins, which may SET ROLE to it.
type ManagedPostgresCustomRole struct {
	DatabaseID string `json:"database_id"`
	Name       string `json:"name"`
	BypassRLS  bool   `json:"bypass_rls"`
	// GrantedTo lists the access modes whose logins may SET ROLE to it:
	// migration, read_write (session logins too) and read_only.
	GrantedTo []string `json:"granted_to"`
	// MemberOf lists other custom roles of the database it is a member of.
	MemberOf []string `json:"member_of"`
	// DefaultFor lists the access modes (read_write, read_only) whose
	// logins start every session as this role (ADR-20261116213000
	// amendment 2).
	DefaultFor []string `json:"default_for"`
	// State is pending until the role is applied to the database, ready
	// after, and deleting until a deleted role is dropped.
	State         string `json:"state"`
	LastErrorCode string `json:"last_error_code,omitempty"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

type ManagedPostgresCustomRoleList struct {
	Items []ManagedPostgresCustomRole `json:"items"`
}

// PutManagedPostgresCustomRoleRequest declares or replaces a custom role.
type PutManagedPostgresCustomRoleRequest struct {
	BypassRLS bool     `json:"bypass_rls"`
	GrantedTo []string `json:"granted_to"`
	MemberOf  []string `json:"member_of"`
	// DefaultFor, when present, replaces the access modes whose logins
	// start as this role; absent keeps the current ones still granted.
	DefaultFor *[]string `json:"default_for,omitempty"`
}

// ManagedPostgresCutover reports staging and control-plane SQL evidence only.
// Credentials remain unpublished and workloads continue using the source.
type ManagedPostgresCutover struct {
	ID                        string                         `json:"id"`
	SourceDatabaseID          string                         `json:"source_database_id"`
	TargetDatabaseID          string                         `json:"target_database_id"`
	AppID                     string                         `json:"app_id"`
	Scope                     string                         `json:"scope"`
	State                     string                         `json:"state"`
	VerificationFresh         bool                           `json:"verification_fresh"`
	VerificationMaxAgeSeconds int64                          `json:"verification_max_age_seconds"`
	VerifiedAt                string                         `json:"verified_at,omitempty"`
	LastErrorCode             string                         `json:"last_error_code,omitempty"`
	Members                   []ManagedPostgresCutoverMember `json:"members"`
	CreatedAt                 string                         `json:"created_at"`
	UpdatedAt                 string                         `json:"updated_at"`
}
type ManagedPostgresCutoverMember struct {
	SourceBindingID string `json:"source_binding_id"`
	EnvironmentKey  string `json:"environment_key"`
	Access          string `json:"access"`
	State           string `json:"state"`
	VerifiedAt      string `json:"verified_at,omitempty"`
}
type PrepareManagedPostgresCutoverRequest struct {
	SourceDatabaseID string `json:"source_database_id"`
	TargetDatabaseID string `json:"target_database_id"`
	AppID            string `json:"app_id"`
	Scope            string `json:"scope"`
}

// ManagedPostgresCutoverPreflight is a historical catalog observation. Stale
// is recomputed when read; ActivationAllowed remains false in this release.
type ManagedPostgresCutoverPreflight struct {
	CutoverID                string                                `json:"cutover_id"`
	State                    string                                `json:"state"`
	Revision                 int64                                 `json:"revision"`
	ActivationAllowed        bool                                  `json:"activation_allowed"`
	Stale                    bool                                  `json:"stale"`
	BindingIDs               []string                              `json:"binding_ids"`
	Blockers                 []string                              `json:"blockers"`
	VerificationFresh        bool                                  `json:"verification_fresh"`
	SourceMatches            bool                                  `json:"source_matches"`
	TargetMatches            bool                                  `json:"target_matches"`
	BindingsMatch            bool                                  `json:"bindings_match"`
	ObservedCutoverUpdatedAt string                                `json:"observed_cutover_updated_at,omitempty"`
	CheckedAt                string                                `json:"checked_at,omitempty"`
	ExpiresAt                string                                `json:"expires_at,omitempty"`
	CreatedAt                string                                `json:"created_at"`
	UpdatedAt                string                                `json:"updated_at"`
	RuntimeDrain             *ManagedPostgresCutoverRuntimeDrain   `json:"runtime_drain,omitempty"`
	SourceSessions           *ManagedPostgresCutoverSourceSessions `json:"source_sessions,omitempty"`
}

// ManagedPostgresCutoverSourceSessions describes a selected SQL database set,
// never complete writer isolation or permission to activate.
type ManagedPostgresCutoverSourceSessions struct {
	State                    string                                 `json:"state"`
	AdmissionClosed          bool                                   `json:"admission_closed"`
	SelectedDatabasesDrained bool                                   `json:"selected_databases_drained"`
	SelectedDatabaseCount    int                                    `json:"selected_database_count"`
	Sessions                 int64                                  `json:"sessions"`
	PreparedTransactions     int64                                  `json:"prepared_transactions"`
	UnselectedDatabases      int64                                  `json:"unselected_databases"`
	Blockers                 []string                               `json:"blockers"`
	ObservedAt               string                                 `json:"observed_at,omitempty"`
	WriterIsolation          *ManagedPostgresCutoverWriterIsolation `json:"writer_isolation,omitempty"`
}

// ManagedPostgresCutoverWriterIsolation reports safe historical diagnostics and
// provider evidence; it is never permission to activate a customer cutover.
type ManagedPostgresCutoverWriterIsolation struct {
	State                   string `json:"state"`
	Confirmed               bool   `json:"confirmed"`
	InventoryAvailable      bool   `json:"inventory_available"`
	CatalogMatches          bool   `json:"catalog_matches"`
	CatalogStable           bool   `json:"catalog_stable"`
	BackgroundWritersFenced bool   `json:"background_writers_fenced"`
	ClientSessions          int64  `json:"client_sessions"`
	BackgroundWorkers       int64  `json:"background_workers"`
	ReplicationWorkers      int64  `json:"replication_workers"`
	UnknownBackends         int64  `json:"unknown_backends"`
	ExpiresAt               string `json:"expires_at,omitempty"`
}

// ManagedPostgresCutoverRuntimeDrain covers the captured instance catalog only.
// Catalog retirement does not establish complete writer isolation.
type ManagedPostgresCutoverRuntimeDrain struct {
	State          string                                     `json:"state"`
	InventoryCount int                                        `json:"inventory_count"`
	Pending        int                                        `json:"pending"`
	Retired        int                                        `json:"retired"`
	Blocked        int                                        `json:"blocked"`
	Blockers       []string                                   `json:"blockers"`
	Members        []ManagedPostgresCutoverRuntimeDrainMember `json:"members"`
}

type ManagedPostgresCutoverRuntimeDrainMember struct {
	InstanceID   string `json:"instance_id"`
	DeploymentID string `json:"deployment_id,omitempty"`
	Scope        string `json:"scope"`
	Mode         string `json:"mode"`
	State        string `json:"state"`
	BlockerCode  string `json:"blocker_code,omitempty"`
}
