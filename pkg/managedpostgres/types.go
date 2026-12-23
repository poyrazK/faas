// Package managedpostgres defines Gregale's provider-neutral managed
// PostgreSQL control-plane contracts. Provider adapters translate these
// contracts to Neon, Xata, a hosted operator, or a future in-house service.
package managedpostgres

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres/pgerrors"
	"github.com/onebox-faas/faas/pkg/pgextension"
)

var (
	ErrUnavailable   = pgerrors.ErrUnavailable
	ErrNotFound      = pgerrors.ErrNotFound
	ErrConflict      = pgerrors.ErrConflict
	ErrInvalid       = pgerrors.ErrInvalid
	ErrUnsupported   = pgerrors.ErrUnsupported
	ErrQuotaExceeded = pgerrors.ErrQuotaExceeded
	ErrUsageStale    = pgerrors.ErrUsageStale
	// ErrUsageLimitReached is the monthly usage ceiling refusing a new
	// database, restore or resize. It is an ErrQuotaExceeded, but deleting a
	// database cannot help, so it carries its own code and hint: the old
	// "delete a database you no longer need" sent a 4-of-10 account hunting
	// for a count problem it did not have (ChronoLake finding 18).
	ErrUsageLimitReached = fmt.Errorf("%w: monthly usage ceiling reached", pgerrors.ErrQuotaExceeded)
	// ErrUsageNotReported is a provider that found the resource but reported
	// no consumption at all for the window. It is an ErrUnavailable, since
	// missing coverage does not prove zero use; the usage collector settles it
	// only for a deleted database's closed final window
	// (UsageCollector.settlesUnreportedWindow).
	ErrUsageNotReported = fmt.Errorf("%w: no usage reported for the window", pgerrors.ErrUnavailable)
)

// ErrReleaseSecretsPinned refuses a binding for an app whose project
// environment pins its secrets to an active release: release capture refuses
// managed credentials, and app-secret writes in that scope belong to an
// atomic project release (ADR-20261110120000).
var ErrReleaseSecretsPinned = fmt.Errorf("%w: the app's secrets in this environment are pinned to a project release", pgerrors.ErrConflict)

// BindingLimitError is a new binding refused because its app already holds
// the plan's PostgresBindingsPerAppMax live bindings (ADR-20261110120000).
type BindingLimitError struct {
	Limit    int
	Observed int
}

func (e *BindingLimitError) Error() string {
	return fmt.Sprintf("the app holds %d managed PostgreSQL bindings; the plan allows %d per app", e.Observed, e.Limit)
}

func (e *BindingLimitError) Is(target error) bool { return target == ErrQuotaExceeded }

// UsageLimitHint is the remediation for ErrUsageLimitReached.
const UsageLimitHint = "This month's managed PostgreSQL usage reached its ceiling (see compute_ceiling and guardrail_state in gregale postgres usage). Existing databases keep running; new databases and restores resume next month or when the ceiling is raised. Contact support if the ceiling is below your plan's allowance."

// ChangeRejectedError is a provider's final refusal of an in-place change:
// asking again for the same change cannot succeed. Code is a stable
// snake_case reason, such as upgrade_refused (pg_upgrade's check refused
// the cluster, which stays on its major) or upgrade_failed (the database
// needs a point-in-time restore). It is an ErrConflict.
type ChangeRejectedError struct {
	Code string
}

func (e *ChangeRejectedError) Error() string { return "managed postgres: change rejected: " + e.Code }

func (e *ChangeRejectedError) Unwrap() error { return ErrConflict }

// ErrProvisioningClosed reports that the operator rollout gate (canary
// window, qualification or account allowlist) is closed for this account.
// It wraps ErrUnavailable so retry semantics and existing errors.Is checks
// hold, but it is not a provider outage: on production-us an expired canary
// window answered "the configured provider is temporarily unavailable" with
// outage advice (hunt #9, H9-P107).
var ErrProvisioningClosed = fmt.Errorf("%w: provisioning is not open for this account", ErrUnavailable)

// ErrLineageUnproven reports a restore target whose lineage could not be
// proven on this observation but may be on a later one: Neon maps a timestamp
// to a drifting LSN inside the commit-free interval after it (ADR-1259). It
// wraps ErrUnavailable; the service retries it at the poll interval.
var ErrLineageUnproven = fmt.Errorf("%w: restore lineage not proven yet", ErrUnavailable)

// ErrRestoreSourceHeld reports a restore whose source the provider cannot
// make ready: its compute is held (a deletion hold, say), so an archived
// source branch will never be restored. It wraps ErrConflict; the service
// fails the target at once instead of retrying it until a deadline
// (ADR-1259 amendment 2026-12-17).
var ErrRestoreSourceHeld = fmt.Errorf("%w: restore source compute is held", ErrConflict)

// ErrNotInPlan refuses a compute target the account's plan does not include
// (a class or always-on compute). It unwraps to ErrQuotaExceeded for existing
// checks, but it is an entitlement, not a usage quota: on production-us
// `compute-policy --scale-to-zero false` answered "quota exceeded" with a
// hint about credentials (hunt #9, H9-P114).
var ErrNotInPlan error = notInPlanError{}

type notInPlanError struct{}

func (notInPlanError) Error() string {
	return "the requested service class or always-on compute is not included in this plan"
}

func (notInPlanError) Unwrap() error { return ErrQuotaExceeded }

// ErrRestoreSlotInUse refuses a restore past the plan's database limit while
// another copy already holds the restore slot (ADR-20261031123259). It unwraps
// to ErrQuotaExceeded.
var ErrRestoreSlotInUse error = restoreSlotInUseError{}

type restoreSlotInUseError struct{}

func (restoreSlotInUseError) Error() string {
	return "another restored database already holds the restore slot past the plan's database limit; purge it first"
}

func (restoreSlotInUseError) Unwrap() error { return ErrQuotaExceeded }

// QuotaProblem names an ErrQuotaExceeded refusal for API problems, telling a
// plan entitlement apart from a usage quota.
func QuotaProblem(err error) (status int, code, title string) {
	if errors.Is(err, ErrNotInPlan) {
		return 403, "managed_postgres_not_in_plan", "Managed PostgreSQL is not included in this plan"
	}
	if errors.Is(err, ErrRestoreSlotInUse) {
		return 403, "managed_postgres_restore_slot_in_use", "Another restored database holds the restore slot"
	}
	if errors.Is(err, ErrPreviewDatabaseLimit) {
		return 403, "managed_postgres_preview_database_limit", "PR preview database limit reached"
	}
	if errors.Is(err, ErrBranchLimit) {
		return 403, "managed_postgres_branch_limit", "Short-lived branch limit reached"
	}
	if errors.Is(err, ErrUsageLimitReached) {
		return 403, "managed_postgres_usage_limit_reached", "Managed PostgreSQL monthly usage limit reached"
	}
	return 403, "managed_postgres_quota_exceeded", "Managed PostgreSQL quota exceeded"
}

// ProvisioningClosedDetail and UnavailableDetail are the customer-facing
// explanations for ErrProvisioningClosed and a real provider outage.
const (
	ProvisioningClosedDetail = "New managed PostgreSQL databases, bindings, restores and resizes are not open for this account right now. Existing databases and bindings keep working; retry later or contact support."
	UnavailableDetail        = "The managed PostgreSQL provider is temporarily unavailable. Existing databases keep running; retry later or contact support."
)

// UsageStaleDetail is the customer-facing explanation for ErrUsageStale.
// Without a timed hint the wait reads like an outage (production-us hunt #9,
// H9-P101; ADR-20261104143000). A deleted database's final hour holds the gate
// only for an account near a monthly ceiling (ADR-20261115190000).
const UsageStaleDetail = "Usage collection for this account has not caught up, so this request is paused, as are new databases, branches and resizes. Near a monthly usage limit, a recently deleted database also holds this until the hour it was deleted in has closed and its usage is collected, usually under an hour. Existing databases keep running; retry later."

type State string

const (
	StateProvisioning State = "provisioning"
	StateReady        State = "ready"
	StateUpdating     State = "updating"
	StateDeleting     State = "deleting"
	StateFailed       State = "failed"
	StateDeleted      State = "deleted"
)

type ServiceClass string

// Service classes are Gregale product promises, not upstream SKU names. Each
// adapter owns the mapping from a class to its provider's current settings.
const (
	ClassDevelopment ServiceClass = "development"
	ClassBurstable   ServiceClass = "burstable"
	ClassProduction  ServiceClass = "production"
)

type Availability string

const (
	AvailabilitySingleZone      Availability = "single_zone"
	AvailabilityHighlyAvailable Availability = "high_availability"
)

type Spec struct {
	Region               string
	PostgresMajor        int
	Class                ServiceClass
	Availability         Availability
	ScaleToZero          bool
	StorageLimitBytes    int64
	RestoreWindowSeconds int64
}

// Validate wraps ErrInvalid with the offending field so API problems can
// say what to change; the bare sentinel left customers guessing.
func (s Spec) Validate() error {
	validRegion := regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	switch {
	case !validRegion.MatchString(s.Region):
		return fmt.Errorf("%w: region must be lowercase letters, digits and hyphens", ErrInvalid)
	case s.PostgresMajor < 12 || s.PostgresMajor > 99:
		return fmt.Errorf("%w: postgres major %d is outside 12-99", ErrInvalid, s.PostgresMajor)
	case s.Class != ClassDevelopment && s.Class != ClassBurstable && s.Class != ClassProduction:
		return fmt.Errorf("%w: service class must be development, burstable or production", ErrInvalid)
	case s.Availability != AvailabilitySingleZone && s.Availability != AvailabilityHighlyAvailable:
		return fmt.Errorf("%w: availability must be single_zone or high_availability", ErrInvalid)
	case s.StorageLimitBytes < 0 || s.RestoreWindowSeconds < 0:
		return fmt.Errorf("%w: storage limit and restore window must not be negative", ErrInvalid)
	}
	return nil
}

type ProviderStatus string

const (
	ProviderStatusPending  ProviderStatus = "pending"
	ProviderStatusReady    ProviderStatus = "ready"
	ProviderStatusDeleting ProviderStatus = "deleting"
	ProviderStatusFailed   ProviderStatus = "failed"
)

// ComputeState is the provider-neutral runtime state of the database compute
// endpoint. It is intentionally separate from ProviderStatus: a database can
// be Ready while its compute is Suspended and waiting for the next query.
type ComputeState string

const (
	ComputeStateUnknown   ComputeState = "unknown"
	ComputeStateActive    ComputeState = "active"
	ComputeStateSuspended ComputeState = "suspended"
	ComputeStateWaking    ComputeState = "waking"
)

type ProvisionRequest struct {
	ResourceID     string
	Spec           Spec
	IdempotencyKey string
}

type UpdateRequest struct {
	// ResourceID is the persisted provider lifecycle identity. DataResourceID
	// pins its exact dataset; an adapter must never substitute a current default.
	ResourceID      string
	DataResourceID  string
	PreviousSpec    Spec
	Spec            Spec
	Generation      int64
	IdempotencyKey  string
	AutomaticResize bool
	// SuspendTimeoutSeconds is the database's own suspend timeout for a
	// change back to scale-to-zero; 0 is the platform default.
	SuspendTimeoutSeconds int64
}

type ObservedDatabase struct {
	ProviderResourceID string
	// DataResourceID identifies the exact observed dataset, never a mutable
	// default selector. ProviderResourceID still owns lifecycle cleanup.
	// Providers without this evidence leave it empty; they cannot supply a
	// source for a complete stage clone.
	DataResourceID string
	Status         ProviderStatus
	ComputeState   ComputeState
	Spec           Spec
	// RestoreLineage comes from the provider's actual target metadata or an
	// independently verified mapping to its historical position, never from
	// echoing a RestoreRequest. A missing observation cannot qualify an
	// isolated stage database. SourceResourceID must identify the exact source
	// (for example a Neon branch), not a mutable default selector.
	RestoreLineage *RestoreLineage
	// RestoreVerification is set when this observation independently verified
	// the lineage, or confirmed a supplied record (ADR-1259).
	RestoreVerification *RestoreVerification
}

// RestoreVerification is durable evidence that an adapter independently
// verified a restore target's lineage (ADR-1259). Evidence fingerprints the
// target's immutable provider metadata; it is opaque to the service and never
// carries credentials. Later observations confirm the fingerprint instead of
// remapping a historical position that the provider resolves inexactly.
type RestoreVerification struct {
	ProviderResourceID string
	SourceResourceID   string
	PointInTime        time.Time
	Evidence           string
}

// Validate checks the record's shape and that it describes request against
// providerResourceID. It proves nothing about the provider's current state.
func (v RestoreVerification) Validate(providerResourceID string, request RestoreRequest) error {
	if !validOpaqueID(v.ProviderResourceID) || !validOpaqueID(v.SourceResourceID) || v.PointInTime.IsZero() ||
		v.Evidence == "" || len(v.Evidence) > 1024 || strings.ContainsFunc(v.Evidence, unicode.IsControl) {
		return ErrInvalid
	}
	if v.ProviderResourceID != providerResourceID || v.SourceResourceID != request.SourceResourceID || !v.PointInTime.Equal(request.PointInTime) {
		return ErrConflict
	}
	return nil
}

// RestoreVerificationStore keeps one verification per restore target. A write
// needs the target's current provisioning lease; a different record for the
// same target is ErrConflict.
type RestoreVerificationStore interface {
	RecordRestoreVerification(context.Context, Database, RestoreVerification) error
	GetRestoreVerification(ctx context.Context, accountID, databaseID string) (RestoreVerification, error)
}

type RestoreLineage struct {
	SourceResourceID string
	PointInTime      time.Time
}

// RestoreProof is a private receipt of a successful provider observation.
// It contains no credential material and is tied to one target generation.
type RestoreProof struct {
	DatabaseID, AccountID, OperationID string
	BackendID, BackendFingerprint      string
	ProviderResourceID                 string
	DataResourceID                     string
	SourceDatabaseID                   string
	Lineage                            RestoreLineage
	Spec                               Spec
	Generation                         int64
	ObservedAt                         time.Time
}

// CloneRestoreProofStore atomically commits the receipt with readiness.
// Separate stores cannot substitute a ready state for provider evidence.
type CloneRestoreProofStore interface {
	FinishCloneRestoreProvision(context.Context, Database, ObservedDatabase, time.Time) (Database, error)
	GetCloneRestoreProof(context.Context, string, string) (RestoreProof, error)
}

// DataResourceProvisionStore commits the observed data identity and readiness
// together under the same provisioning lease. A ready legacy row cannot be
// pinned by simply resolving its current default selector.
type DataResourceProvisionStore interface {
	FinishProvisionWithDataResource(context.Context, Database, ObservedDatabase, time.Time) (Database, error)
}

// ScaleToZeroProbeResult is the non-sensitive evidence produced by an
// operator qualification run. The probe must observe suspension and then
// successfully wake the same database compute.
type ScaleToZeroProbeResult struct {
	Suspended   bool
	Resumed     bool
	WakeLatency time.Duration
}

func (r ScaleToZeroProbeResult) Validate() error {
	if !r.Suspended || !r.Resumed || r.WakeLatency < 0 {
		return ErrUnavailable
	}
	return nil
}

type DeleteRequest struct {
	// ResourceID is Gregale's stable logical identity. Providers use it to
	// discover an upstream resource when creation may have succeeded before
	// its opaque provider ID could be persisted.
	ResourceID         string
	ProviderResourceID string
	// RestoreSourceResourceID lets an adapter recover a restore branch when
	// the target provider ID was not persisted before a worker crashed.
	RestoreSourceResourceID string
	// RestorePointInTime fences discovery-based cleanup of a restore whose
	// target identity was never acknowledged. The name alone is insufficient.
	RestorePointInTime time.Time
	IdempotencyKey     string
}

// RestoreRequest creates a new logical database from a source provider
// resource at a point in time. The source is never mutated and the target
// receives its own provider resource identity and credential bindings.
type RestoreRequest struct {
	FromRecoveryArchive bool
	RecoveryTimeline    uint32
	ResourceID          string
	SourceResourceID    string
	Spec                Spec
	PointInTime         time.Time
	IdempotencyKey      string
	// Verification, when recorded, is confirmed against the target's current
	// immutable metadata instead of remapping PointInTime (ADR-1259).
	Verification *RestoreVerification
}

// ImportSource is a PostgreSQL database on another backend to copy into a
// new one (ADR-1027 migration off Neon): reachable at Host:Port over TLS
// with a certificate for Host, as User, who can read everything in
// Database. SkipExtensions are extensions the source provider installs for
// itself. Password is sensitive and never printed.
type ImportSource struct {
	Host           string
	Port           int
	Database       string
	User           string
	Password       string
	SkipExtensions []string
}

func (ImportSource) String() string   { return "[REDACTED]" }
func (ImportSource) GoString() string { return "managedpostgres.ImportSource{[REDACTED]}" }

// ImportRequest copies Source into the provider's empty database
// ResourceID. OperationID (a lowercase UUID, ADR-1370's
// copy_operation_id) names the import: importing again under it reports
// the import unchanged, or restarts a failed one; another ID while one is
// running or done is ErrConflict.
type ImportRequest struct {
	ResourceID  string
	Source      ImportSource
	OperationID string
}

// ImportState is an import's progress.
type ImportState string

const (
	ImportNone    ImportState = "none"
	ImportChecked ImportState = "checked"
	ImportRunning ImportState = "running"
	ImportDone    ImportState = "done"
	ImportFailed  ImportState = "failed"
)

// ImportStatus reports an import; ErrorCode is a stable code.
type ImportStatus struct {
	State       ImportState
	ErrorCode   string
	StartedAt   time.Time
	FinishedAt  time.Time
	SourceMajor int
	// OperationID is the import this status describes. A finished copy
	// keeps it across a restart of the database, so ImportDone with the
	// expected ID proves the copy's lineage.
	OperationID string
	// MissingExtensions names, for extension_unavailable, the source
	// extensions the target cannot create: plain identifiers only, never
	// connection data.
	MissingExtensions      []string
	IncompatibleExtensions []pgextension.Installed
	// RequiredVolumeBytes is, for target_too_small, the storage size the
	// target needs for the copy (zero when the estimate fell short during
	// the copy).
	RequiredVolumeBytes int64
}

// Importer is a provider that copies a database from another backend into
// one of its own. Import starts the copy, or reports one already running or
// done; ImportStatus reports it. An import interrupted before it finished
// leaves the target empty and can be started again. ImportStatus need not
// wake the database, so it may report ImportNone for a finished copy whose
// database stopped since; Import under the same OperationID is the
// authoritative answer.
type Importer interface {
	Import(ctx context.Context, req ImportRequest) (ImportStatus, error)
	ImportStatus(ctx context.Context, resourceID string) (ImportStatus, error)
}

// RestoreInspector verifies an existing target against its pinned source and
// point. Providers whose metadata expresses historical positions instead of
// timestamps can resolve that mapping independently. This inspection must not
// create a resource or substitute a mutable source selector.
type RestoreInspector interface {
	InspectRestore(context.Context, string, RestoreRequest) (ObservedDatabase, error)
}

// ProvisionInspector is Inspect for a database still being provisioned,
// for a provider that finishes a provisioned database's setup only once its
// resource is up. The service and the qualification inspect a provisioning
// database that is not a restore through it; it must not create a resource.
type ProvisionInspector interface {
	InspectProvision(ctx context.Context, providerResourceID string) (ObservedDatabase, error)
}

type DeleteResult struct {
	Done bool
}

// ResourceDiscoveryRequest identifies a possibly accepted creation by its
// stable logical name. Discovery must never create or delete a resource.
type ResourceDiscoveryRequest struct {
	ResourceID              string
	RestoreSourceResourceID string
}

// ResourceDiscoverer recovers an opaque identity without mutating the provider.
// ErrNotFound means absent now, not that a previous attempt incurred no usage.
// Providers without discovery cannot retire an uncertain creation safely.
type ResourceDiscoverer interface {
	Discover(context.Context, ResourceDiscoveryRequest) (string, error)
}

type CredentialAccess string

const (
	CredentialReadWrite CredentialAccess = "read_write"
	CredentialReadOnly  CredentialAccess = "read_only"
	// Replica-only logins use read_only privileges and require a healthy standby.
	CredentialReplicaOnly CredentialAccess = "replica_only"
	CredentialMigration   CredentialAccess = "migration"
	// Data API logins receive only api-schema DML, without owner memberships.
	CredentialDataAPI CredentialAccess = "data_api"
	// Auth logins act as a separate owner of only the auth and gregale_auth
	// schemas (ADR-1190). GoTrue enables RLS on its tables, so its runtime
	// must own them; no customer schema is reachable.
	CredentialAuth CredentialAccess = "auth"
	// Session logins have read_write privileges but always use the direct
	// endpoint, for serving code that needs session features a transaction
	// pooler cannot keep (LISTEN, advisory locks, prepared statements, SET)
	// (ADR-20261109180000).
	CredentialSession CredentialAccess = "session"
)

// knownCredentialAccess lists every portable credential mode.
var knownCredentialAccess = [...]CredentialAccess{CredentialReadWrite, CredentialReadOnly, CredentialMigration, CredentialDataAPI, CredentialAuth, CredentialSession, CredentialReplicaOnly}

// Known reports whether access is a portable credential mode. Every
// validation site uses it so a new mode cannot be missed by one of them.
func (a CredentialAccess) Known() bool {
	for _, known := range knownCredentialAccess {
		if a == known {
			return true
		}
	}
	return false
}

// Privileges is the SQL privilege class a login of this access mode receives.
// Routing variants share the privilege classes of their base modes.
func (a CredentialAccess) Privileges() CredentialAccess {
	switch a {
	case CredentialSession:
		return CredentialReadWrite
	case CredentialReplicaOnly:
		return CredentialReadOnly
	default:
		return a
	}
}

// DirectOnly reports whether the login must bypass the transaction pooler.
// Migration and auth logins run DDL and rely on role session defaults;
// session logins are chosen for session features.
func (a CredentialAccess) DirectOnly() bool {
	return a == CredentialMigration || a == CredentialAuth || a == CredentialSession
}

type EndpointRole string

const (
	EndpointPooled      EndpointRole = "pooled"
	EndpointDirect      EndpointRole = "direct"
	EndpointReadOnly    EndpointRole = "read_only"
	EndpointReplicaOnly EndpointRole = "replica_only"
)

type Endpoint struct {
	Role EndpointRole
	Host string
	Port uint16
}

// CredentialMaterial is deliberately returned only by IssueCredentials. It
// must be handed directly to a CredentialSink and never written to the
// managed_postgres_databases or managed_postgres_bindings catalog rows.
type CredentialMaterial struct {
	// ProviderIdentityID is the provider's opaque, non-secret identity for
	// this credential. It is persisted for lifecycle audit; passwords and
	// connection URLs never are.
	ProviderIdentityID string
	Username           string
	Password           string
	Database           string
	TLSMode            string
	RootCertificatePEM string
	Endpoints          []Endpoint
}

func (CredentialMaterial) String() string { return "[REDACTED]" }

func (CredentialMaterial) GoString() string { return "managedpostgres.CredentialMaterial{[REDACTED]}" }

func (c CredentialMaterial) Validate() error {
	if !validOpaqueID(c.ProviderIdentityID) || c.Username == "" || c.Password == "" || c.Database == "" || len(c.Endpoints) == 0 {
		return ErrInvalid
	}
	if c.TLSMode != "require" && c.TLSMode != "verify-ca" && c.TLSMode != "verify-full" {
		return ErrInvalid
	}
	seen := make(map[EndpointRole]struct{}, len(c.Endpoints))
	for _, endpoint := range c.Endpoints {
		if endpoint.Host == "" || endpoint.Port == 0 {
			return ErrInvalid
		}
		if endpoint.Role != EndpointPooled && endpoint.Role != EndpointDirect && endpoint.Role != EndpointReadOnly && endpoint.Role != EndpointReplicaOnly {
			return ErrInvalid
		}
		if _, ok := seen[endpoint.Role]; ok {
			return ErrInvalid
		}
		seen[endpoint.Role] = struct{}{}
	}
	return nil
}

type CredentialRequest struct {
	TimeoutPolicy      BindingTimeoutPolicy
	ProviderResourceID string
	// Nonzero only when a durable capacity reservation bounds this login.
	ConnectionLimit int64
	// BindingID identifies owner-approved policies across credential generations.
	// Standalone provider qualification requests may omit it.
	BindingID string
	// IdentityKey is a stable, non-secret identity for one credential
	// generation. Rotation uses a new key; revocation repeats the key that
	// created the credential.
	IdentityKey    string
	Access         CredentialAccess
	IdempotencyKey string
	// CustomRoles names the database's declared custom roles the login may
	// SET ROLE to (ADR-20261116213000). Roles not yet created are skipped;
	// the next custom-role apply grants them.
	CustomRoles CustomRoleGrants
	// CustomRoleDefault is the custom role, among CustomRoles, the login
	// starts every session as (ALTER ROLE ... SET role); "" for none.
	CustomRoleDefault string
}

type Meter string

// Meter names include their unit so usage can be normalized without assuming
// whether an upstream bills by compute time, active time, or operations.
const (
	MeterActiveSeconds      Meter = "active_seconds"
	MeterComputeUnitSeconds Meter = "compute_unit_seconds"
	MeterStorageByteSeconds Meter = "storage_byte_seconds"
	MeterHistoryByteSeconds Meter = "history_byte_seconds"
	// MeterSnapshotByteSeconds is snapshot storage, apart from restore
	// history because the provider prices it differently
	// (ADR-20261123062111).
	MeterSnapshotByteSeconds Meter = "snapshot_byte_seconds"
	MeterEgressBytes         Meter = "egress_bytes"
	MeterOperations          Meter = "operations"
)

type UsageWindow struct {
	From time.Time
	To   time.Time
}

type MeterReading struct {
	Meter    Meter
	Quantity int64
}

type Usage struct {
	Window   UsageWindow
	Readings []MeterReading
}

func (u Usage) Validate() error {
	if u.Window.From.IsZero() || !u.Window.To.After(u.Window.From) {
		return ErrInvalid
	}
	seen := make(map[Meter]struct{}, len(u.Readings))
	for _, reading := range u.Readings {
		if !validMeter(reading.Meter) || reading.Quantity < 0 {
			return ErrInvalid
		}
		if _, ok := seen[reading.Meter]; ok {
			return ErrInvalid
		}
		seen[reading.Meter] = struct{}{}
	}
	return nil
}

// UsagePolicy is the operator-owned safety policy for the dark managed
// PostgreSQL preview. It deliberately uses canonical Gregale meters rather
// than provider SKU names. A zero policy is disabled; enabling it requires a
// finite collection window and stale-data bound.
type UsagePolicy struct {
	Enabled                      bool
	CollectionInterval           time.Duration
	Window                       time.Duration
	StaleAfter                   time.Duration
	MaxMonthlyCostMillicents     int64
	MaxMonthlyComputeUnitSeconds int64
	MaxMonthlyStorageByteSeconds int64
	MaxMonthlyHistoryByteSeconds int64
	MaxMonthlyEgressBytes        int64
	ComputeUnitHourMillicents    int64
	StorageGiBHourMillicents     int64
	HistoryGiBHourMillicents     int64
	EgressGiBMillicents          int64
}

// UsageCeilings are customer-specific safety ceilings layered on top of the
// operator policy. A zero field means "use the operator ceiling"; this lets
// plan entitlements tighten a global policy without making the provider
// adapter or billing code aware of plan names.
type UsageCeilings struct {
	MaxMonthlyCostMillicents     int64
	MaxMonthlyComputeUnitSeconds int64
	MaxMonthlyStorageByteSeconds int64
	MaxMonthlyHistoryByteSeconds int64
	MaxMonthlyEgressBytes        int64
}

// WithCeilings returns the fail-closed intersection of an operator policy and
// customer-specific ceilings. It is deliberately pure so admission, usage
// reporting, and a future invoice worker use the same effective policy.
func (p UsagePolicy) WithCeilings(ceilings UsageCeilings) UsagePolicy {
	p.MaxMonthlyCostMillicents = tighterPositive(p.MaxMonthlyCostMillicents, ceilings.MaxMonthlyCostMillicents)
	p.MaxMonthlyComputeUnitSeconds = tighterPositive(p.MaxMonthlyComputeUnitSeconds, ceilings.MaxMonthlyComputeUnitSeconds)
	p.MaxMonthlyStorageByteSeconds = tighterPositive(p.MaxMonthlyStorageByteSeconds, ceilings.MaxMonthlyStorageByteSeconds)
	p.MaxMonthlyHistoryByteSeconds = tighterPositive(p.MaxMonthlyHistoryByteSeconds, ceilings.MaxMonthlyHistoryByteSeconds)
	p.MaxMonthlyEgressBytes = tighterPositive(p.MaxMonthlyEgressBytes, ceilings.MaxMonthlyEgressBytes)
	return p
}

func tighterPositive(global, customer int64) int64 {
	if customer <= 0 {
		return global
	}
	if global <= 0 || customer < global {
		return customer
	}
	return global
}

func (p UsagePolicy) Validate() error {
	if !p.Enabled {
		return nil
	}
	if p.CollectionInterval < time.Minute || !validUsageWindow(p.Window) || p.StaleAfter < p.Window || p.StaleAfter > 7*24*time.Hour {
		return ErrInvalid
	}
	if p.MaxMonthlyCostMillicents <= 0 || p.MaxMonthlyComputeUnitSeconds <= 0 || p.MaxMonthlyStorageByteSeconds <= 0 || p.MaxMonthlyEgressBytes <= 0 {
		return ErrInvalid
	}
	if p.MaxMonthlyHistoryByteSeconds < 0 || p.ComputeUnitHourMillicents < 0 || p.StorageGiBHourMillicents < 0 || p.HistoryGiBHourMillicents < 0 || p.EgressGiBMillicents < 0 {
		return ErrInvalid
	}
	return nil
}

// Whole-hour windows partitioning UTC days cannot cross UTC billing months.
// Neon can also represent their boundaries without rounding the request.
func validUsageWindow(window time.Duration) bool {
	return window >= time.Hour && window <= 24*time.Hour && window%time.Hour == 0 && (24*time.Hour)%window == 0
}

// UsageRecord is one provider observation for one complete window and meter.
// The database key plus window makes recording idempotent; a later provider
// correction replaces the quantity instead of double-counting it.
type UsageRecord struct {
	AccountID          string
	DatabaseID         string
	BackendID          string
	BackendFingerprint string
	WindowFrom         time.Time
	WindowTo           time.Time
	ObservedAt         time.Time
	Meter              Meter
	Quantity           int64
	CostMillicents     int64
}

func (r UsageRecord) Validate() error {
	if r.AccountID == "" || r.DatabaseID == "" || !ValidName(r.BackendID) || len(r.BackendFingerprint) != 64 ||
		r.WindowFrom.IsZero() || !r.WindowTo.After(r.WindowFrom) || r.ObservedAt.IsZero() ||
		!validMeter(r.Meter) || r.Quantity < 0 || r.CostMillicents < 0 {
		return ErrInvalid
	}
	return nil
}

type UsageSnapshot struct {
	PeriodStart        time.Time
	LastObservedAt     time.Time
	ReadyDatabases     int
	ComputeUnitSeconds int64
	StorageByteSeconds int64
	HistoryByteSeconds int64
	// SnapshotByteSeconds is snapshot storage (ADR-20261123062111).
	SnapshotByteSeconds int64
	EgressBytes         int64
	// DatabaseEgress is each database's egress this month, by database ID.
	// Neon's transfer allowance is per project and every database is its own
	// project, so a database's egress allowance is its own
	// (ADR-20261110160000 amendment 2026-11-11).
	DatabaseEgress map[string]int64
	// RestoreSources maps each of the subject's restore copies (a restore,
	// branch or PR preview copy) to the database it was restored from. A copy
	// shares its root source's egress allowance: on Neon it is a branch of the
	// source's project, whose 500 GB transfer allowance is per project
	// (billing review 2026-11-13, R6-1). Use EgressScopes rather than
	// DatabaseEgress to compare egress with an allowance.
	RestoreSources map[string]string
	CostMillicents int64
	// Databases carries completeness for ready databases and every known
	// provider resource, including deletion tombstones. Restores whose
	// usage is included in a source resolve to that source's coverage.
	Databases []UsageProgress
}

// UsageProgress is a contiguous series of complete provider windows. Keeping
// it separate from observations prevents a newly refreshed old window from
// making an incomplete account look current.
type UsageProgress struct {
	Window           time.Duration
	CollectedFrom    time.Time
	CollectedUntil   time.Time
	ObservedAt       time.Time
	SourceDatabaseID string
	UpdatedAt        time.Time
	// CorrectionObservedAt is the oldest observation in the covered final
	// correction tail. Stores derive it from ledger rows when reading progress.
	CorrectionObservedAt time.Time
	// Terminal and EndedAt are snapshot metadata, not mutable coverage. A
	// confirmed deletion has a finite coverage requirement that never ages
	// into an active-resource freshness requirement.
	Terminal bool
	EndedAt  time.Time
	// Unresolved is snapshot metadata for an accounting obligation whose
	// provider identity is still unknown. Ledger observations cannot settle it.
	Unresolved bool
	// CreatedAt is snapshot metadata: when the accounting root was reserved.
	// A resource created inside the current window has no completed window
	// to collect yet, so its missing first observation is not a gap.
	CreatedAt time.Time
	// CreationLeaseUntil is snapshot metadata: while the resource is
	// provisioning, when its worker's lifecycle lease ends. Zero otherwise.
	CreationLeaseUntil time.Time
	// DatabaseID is snapshot metadata: the database this coverage is for.
	// The compute cap sweep reads a scope's use since it.
	DatabaseID string
}

// UsageLineItem is a normalized, provider-neutral meter line. It is an
// internal COGS/invoice mapping primitive, not a customer charge: bundled
// plans do not expose provider costs or overage prices to customers.
type UsageLineItem struct {
	Code           string
	Meter          Meter
	Unit           string
	Quantity       int64
	CostMillicents int64
}

// LineItems converts the canonical account snapshot into stable product
// codes. Rates are applied independently per meter and rounded up by Cost,
// matching the usage ledger's idempotent accounting semantics.
func (p UsagePolicy) LineItems(snapshot UsageSnapshot) ([]UsageLineItem, error) {
	if snapshot.PeriodStart.IsZero() {
		return nil, ErrInvalid
	}
	readings := []struct {
		code     string
		meter    Meter
		unit     string
		quantity int64
	}{
		{"managed_postgres.compute", MeterComputeUnitSeconds, "compute_unit_seconds", snapshot.ComputeUnitSeconds},
		{"managed_postgres.storage", MeterStorageByteSeconds, "byte_seconds", snapshot.StorageByteSeconds},
		{"managed_postgres.restore_history", MeterHistoryByteSeconds, "byte_seconds", snapshot.HistoryByteSeconds},
		{"managed_postgres.snapshots", MeterSnapshotByteSeconds, "byte_seconds", snapshot.SnapshotByteSeconds},
		{"managed_postgres.egress", MeterEgressBytes, "bytes", snapshot.EgressBytes},
	}
	items := make([]UsageLineItem, 0, len(readings))
	for _, reading := range readings {
		if reading.quantity < 0 {
			return nil, ErrInvalid
		}
		cost, err := p.Cost(MeterReading{Meter: reading.meter, Quantity: reading.quantity})
		if err != nil {
			return nil, err
		}
		if reading.quantity == 0 && cost == 0 {
			continue
		}
		items = append(items, UsageLineItem{Code: reading.code, Meter: reading.meter, Unit: reading.unit, Quantity: reading.quantity, CostMillicents: cost})
	}
	return items, nil
}

// lastObservedAt is the snapshot's reported observation time: the oldest
// observation of a live database, since freshness waits on the slowest one.
// A deleted database's coverage is final and never ages into a freshness
// requirement, so its last observation (often months old) is left out; with
// only deleted databases the newest observation is reported, and a live
// database not observed yet reports none. Hunt 32 H32-4: `postgres usage`
// said fresh with observed_at from a database deleted the month before.
func lastObservedAt(databases []UsageProgress) time.Time {
	var oldestLive, newestTerminal time.Time
	live := false
	for _, progress := range databases {
		if progress.Terminal {
			if progress.ObservedAt.After(newestTerminal) {
				newestTerminal = progress.ObservedAt
			}
			continue
		}
		if !live || progress.ObservedAt.Before(oldestLive) {
			oldestLive = progress.ObservedAt
		}
		live = true
	}
	if live {
		return oldestLive
	}
	return newestTerminal
}

func (s UsageSnapshot) Stale(policy UsagePolicy, now time.Time) bool {
	if !policy.Enabled {
		return false
	}
	if len(s.Databases) > 0 && len(s.Databases) < s.ReadyDatabases {
		return true
	}
	finalWindowPending := false
	for _, progress := range s.Databases {
		issues := progress.blockingIssues(policy, now)
		if issues.hard() {
			return true
		}
		finalWindowPending = finalWindowPending || issues != 0
	}
	// A deleted database's final window adds at most one window of one
	// stopped database's usage. Admit through it only while the recorded
	// month leaves headroom under every ceiling (ADR-20261115190000).
	if finalWindowPending && !s.hasHeadroom(policy) {
		return true
	}
	if len(s.Databases) > 0 || s.ReadyDatabases == 0 {
		return false
	}
	return s.LastObservedAt.IsZero() || now.Sub(s.LastObservedAt) > policy.StaleAfter
}

// onlyLate reports that whatever makes the snapshot Stale is late readings of
// known databases, so the recorded usage is a true lower bound, and that few
// enough deleted databases owe readings. The plan's database limit bounds the
// live ones; ManagedPostgresLateUsageDeletedMax bounds restore-and-purge.
func (s UsageSnapshot) onlyLate(policy UsagePolicy, now time.Time) bool {
	if len(s.Databases) < s.ReadyDatabases {
		return false
	}
	deleted := 0
	for _, progress := range s.Databases {
		issues := progress.blockingIssues(policy, now)
		if !issues.late() {
			return false
		}
		if progress.Terminal && issues&usageOwedIssues != 0 {
			deleted++
		}
	}
	return deleted < api.ManagedPostgresLateUsageDeletedMax
}

// finalWindowHeadroomPercent is the share of each monthly ceiling an account
// may have recorded and still be admitted while a deleted database's final
// window is uncollected (ADR-20261115190000).
const finalWindowHeadroomPercent = 90

// hasHeadroom reports recorded usage below finalWindowHeadroomPercent of every
// configured ceiling. A ceiling Exceeds would treat as reached leaves none.
func (s UsageSnapshot) hasHeadroom(policy UsagePolicy) bool {
	below := func(used, ceiling int64) bool {
		const spare = 100 - finalWindowHeadroomPercent
		// ceiling*spare/100 without overflowing near MaxInt64.
		margin := ceiling/100*spare + ceiling%100*spare/100
		return ceiling > 0 && used < ceiling-margin
	}
	return below(s.CostMillicents, policy.MaxMonthlyCostMillicents) &&
		below(s.ComputeUnitSeconds, policy.MaxMonthlyComputeUnitSeconds) &&
		below(s.StorageByteSeconds, policy.MaxMonthlyStorageByteSeconds) &&
		(policy.MaxMonthlyHistoryByteSeconds <= 0 || below(s.historyAndSnapshots(), policy.MaxMonthlyHistoryByteSeconds)) &&
		below(s.EgressBytes, policy.MaxMonthlyEgressBytes)
}

func (s UsageSnapshot) Exceeds(policy UsagePolicy) bool {
	if !policy.Enabled {
		return false
	}
	return s.CostMillicents >= policy.MaxMonthlyCostMillicents ||
		s.ComputeUnitSeconds >= policy.MaxMonthlyComputeUnitSeconds ||
		s.StorageByteSeconds >= policy.MaxMonthlyStorageByteSeconds ||
		(policy.MaxMonthlyHistoryByteSeconds > 0 && s.historyAndSnapshots() >= policy.MaxMonthlyHistoryByteSeconds) ||
		s.EgressBytes >= policy.MaxMonthlyEgressBytes
}

// historyAndSnapshots is what the operator's history ceiling bounds: restore
// history and snapshot storage together, as the single history meter
// recorded them before snapshots had their own (ADR-20261123062111).
func (s UsageSnapshot) historyAndSnapshots() int64 {
	return saturatingAdd(max(s.HistoryByteSeconds, 0), max(s.SnapshotByteSeconds, 0))
}

type Capabilities struct {
	PostgresMajors     []int
	ServiceClasses     []ServiceClass
	Availability       []Availability
	CredentialAccess   []CredentialAccess
	ScaleToZero        bool
	PooledConnections  bool
	PointInTimeRestore bool
	ClassResize        bool
	ScaleToZeroUpdate  bool
	// StorageResize means Update grows StorageLimitBytes in place. Storage
	// never shrinks.
	StorageResize bool
	// MajorUpgrade means Update upgrades PostgresMajor in place to a later
	// one of PostgresMajors, and may reject it for good with a
	// *ChangeRejectedError.
	MajorUpgrade bool
	// RestoreUsageIsolated means a provider can meter a restored target
	// independently of its source. It must not also be counted in the source
	// resource's Usage response.
	RestoreUsageIsolated bool
	// RestoreUsageIncludedInSource means the source resource's Usage response
	// includes consumption for all restore descendants. The collector records
	// that shared aggregate once against the source and skips restored targets.
	RestoreUsageIncludedInSource bool
	MaxRestoreWindowSeconds      int64
	MaxStorageBytes              int64
	UsageMeters                  []Meter
	// RetiringMajors are majors that existing databases keep (restore, resize
	// and maintenance still work) but new databases may not choose: their
	// upstream end of life is near or past, and no provider upgrades a major in
	// place. Each is also in PostgresMajors.
	RetiringMajors []int
}

func (c Capabilities) Validate() error {
	if len(c.PostgresMajors) == 0 || len(c.ServiceClasses) == 0 || len(c.Availability) == 0 || len(c.CredentialAccess) == 0 {
		return ErrInvalid
	}
	if c.MaxRestoreWindowSeconds < 0 || c.MaxStorageBytes < 0 {
		return ErrInvalid
	}
	if c.ScaleToZeroUpdate && !c.ScaleToZero {
		return ErrInvalid
	}
	if c.ClassResize && len(c.ServiceClasses) < 2 || c.MajorUpgrade && len(c.PostgresMajors) < 2 {
		return ErrInvalid
	}
	hasRestoreUsageAccounting := c.RestoreUsageIsolated || c.RestoreUsageIncludedInSource
	if (c.RestoreUsageIsolated && c.RestoreUsageIncludedInSource) || (hasRestoreUsageAccounting && !c.PointInTimeRestore) {
		return ErrInvalid
	}
	for _, major := range c.RetiringMajors {
		if !contains(c.PostgresMajors, major) {
			return ErrInvalid
		}
	}
	if len(c.NewDatabaseMajors()) == 0 || hasDuplicates(c.RetiringMajors) {
		return ErrInvalid
	}
	if hasDuplicates(c.PostgresMajors) || hasDuplicates(c.ServiceClasses) || hasDuplicates(c.Availability) || hasDuplicates(c.CredentialAccess) || hasDuplicates(c.UsageMeters) {
		return ErrInvalid
	}
	for _, major := range c.PostgresMajors {
		if major < 12 || major > 99 {
			return ErrInvalid
		}
	}
	for _, class := range c.ServiceClasses {
		if class != ClassDevelopment && class != ClassBurstable && class != ClassProduction {
			return ErrInvalid
		}
	}
	for _, availability := range c.Availability {
		if availability != AvailabilitySingleZone && availability != AvailabilityHighlyAvailable {
			return ErrInvalid
		}
	}
	for _, access := range c.CredentialAccess {
		if !access.Known() {
			return ErrInvalid
		}
	}
	for _, meter := range c.UsageMeters {
		if !validMeter(meter) {
			return ErrInvalid
		}
	}
	return nil
}

// SupportsCredentialAccess checks the portable binding mode against the
// selected backend's qualified credential surface. Keeping this capability on
// the backend prevents Gregale from reserving work that the provider can never
// reconcile.
func (c Capabilities) SupportsCredentialAccess(access CredentialAccess) error {
	if !access.Known() {
		return ErrInvalid
	}
	if !contains(c.CredentialAccess, access) {
		return ErrUnsupported
	}
	return nil
}

// NewDatabaseMajors are the majors a new database may choose: every offered
// major except the retiring ones.
func (c Capabilities) NewDatabaseMajors() []int {
	var majors []int
	for _, major := range c.PostgresMajors {
		if !contains(c.RetiringMajors, major) {
			majors = append(majors, major)
		}
	}
	return majors
}

// SupportsNewDatabase is Supports for a database being created: a retiring
// major stays supported for the databases that have it, but no new database
// may choose it.
func (c Capabilities) SupportsNewDatabase(spec Spec) error {
	if err := c.Supports(spec); err != nil {
		return err
	}
	if contains(c.RetiringMajors, spec.PostgresMajor) {
		return fmt.Errorf("%w: postgres major %d is retiring and no longer offered for new databases (offered: %s)", ErrUnsupported, spec.PostgresMajor, joinOffered(c.NewDatabaseMajors(), strconv.Itoa))
	}
	return nil
}

// Supports wraps ErrUnsupported with what the backend offers instead, so a
// request for an unoffered major or class names the alternatives.
func (c Capabilities) Supports(spec Spec) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	switch {
	case !contains(c.PostgresMajors, spec.PostgresMajor):
		return fmt.Errorf("%w: postgres major %d is not offered here (offered: %s)", ErrUnsupported, spec.PostgresMajor, joinOffered(c.PostgresMajors, strconv.Itoa))
	case !contains(c.ServiceClasses, spec.Class):
		return fmt.Errorf("%w: service class %s is not offered here (offered: %s)", ErrUnsupported, spec.Class, joinOffered(c.ServiceClasses, func(v ServiceClass) string { return string(v) }))
	case !contains(c.Availability, spec.Availability):
		return fmt.Errorf("%w: availability %s is not offered here (offered: %s)", ErrUnsupported, spec.Availability, joinOffered(c.Availability, func(v Availability) string { return string(v) }))
	case spec.ScaleToZero && !c.ScaleToZero:
		return fmt.Errorf("%w: scale-to-zero is not offered here", ErrUnsupported)
	case spec.RestoreWindowSeconds > 0 && !c.PointInTimeRestore:
		return fmt.Errorf("%w: point-in-time restore is not offered here", ErrUnsupported)
	case spec.RestoreWindowSeconds > 0 && c.MaxRestoreWindowSeconds > 0 && spec.RestoreWindowSeconds > c.MaxRestoreWindowSeconds:
		return fmt.Errorf("%w: restore window %d s exceeds the %d s maximum", ErrUnsupported, spec.RestoreWindowSeconds, c.MaxRestoreWindowSeconds)
	case spec.StorageLimitBytes > 0 && c.MaxStorageBytes > 0 && spec.StorageLimitBytes > c.MaxStorageBytes:
		return fmt.Errorf("%w: storage limit %d bytes exceeds the %d byte maximum", ErrUnsupported, spec.StorageLimitBytes, c.MaxStorageBytes)
	}
	return nil
}

func joinOffered[T any](values []T, format func(T) string) string {
	if len(values) == 0 {
		return "none"
	}
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = format(v)
	}
	return strings.Join(out, ", ")
}

// Provider is the complete vendor boundary. Mutating methods must be
// idempotent for their supplied key, return opaque resource IDs, normalize
// errors to the package sentinels, and never include credentials in an error.
type Provider interface {
	Capabilities() Capabilities
	Provision(context.Context, ProvisionRequest) (ObservedDatabase, error)
	Restore(context.Context, RestoreRequest) (ObservedDatabase, error)
	Inspect(context.Context, string) (ObservedDatabase, error)
	Update(context.Context, UpdateRequest) (ObservedDatabase, error)
	Delete(context.Context, DeleteRequest) (DeleteResult, error)
	IssueCredentials(context.Context, CredentialRequest) (CredentialMaterial, error)
	RevokeCredentials(context.Context, CredentialRequest) error
	Usage(context.Context, string, UsageWindow) (Usage, error)
}

// SessionObservation reports what revoked identities still hold on one
// database. Fields are counts, or 1 when a provider can only report presence;
// callers treat any nonzero field as "some remain" and never rely on totals.
type SessionObservation struct {
	Sessions             int64
	PreparedTransactions int64
}

// SessionTerminator is an optional capability that ends the sessions of
// credentials already revoked through RevokeCredentials (ADR-1370). Every
// request names the same ProviderResourceID. Both methods are idempotent; an
// absent role holds no sessions and no prepared transactions. A provider may
// terminate every session on the database, since an activation owns all of
// its bindings. Without this capability an activation cannot fence its source.
type SessionTerminator interface {
	TerminateSessions(context.Context, []CredentialRequest) error
	ObserveSessions(context.Context, []CredentialRequest) (SessionObservation, error)
}

// ScaleToZeroProber is an optional qualification-only capability. Providers
// that advertise scale-to-zero must implement it so the operator can verify
// the real suspend/resume behavior instead of trusting configuration alone.
// It is deliberately not part of the lifecycle Provider interface because it
// is never used during customer reconciliation.
type ScaleToZeroProber interface {
	ProbeScaleToZero(context.Context, string, CredentialMaterial) (ScaleToZeroProbeResult, error)
}

// CredentialPrivilegeProber checks actual SQL permissions on disposable
// qualification resources, including migration credential retirement.
type CredentialPrivilegeProber interface {
	ProbeCredentialPrivileges(context.Context, string, CredentialMaterial) (CredentialPrivilegeEvidence, error)
}

// ReadOnlyCredentialProber proves the portable read-only access contract on
// disposable resources. Advertising read_only requires this live evidence.
type ReadOnlyCredentialProber interface {
	ProbeReadOnlyCredentials(context.Context, string) (ReadOnlyCredentialEvidence, error)
}

// DataAPICredentialProber verifies schema isolation, RLS, recovery and retirement
// on a disposable resource before the backend can advertise data_api bindings.
type DataAPICredentialProber interface {
	ProbeDataAPICredentials(context.Context, string) (DataAPICredentialEvidence, error)
}

// AuthCredentialProber verifies auth-schema ownership, customer-schema
// isolation, recovery and retirement before the backend can advertise auth.
type AuthCredentialProber interface {
	ProbeAuthCredentials(context.Context, string) (AuthCredentialEvidence, error)
}

// RestoreCredentialIsolationProber verifies that the source login cannot
// authenticate against the restored target.
type RestoreCredentialIsolationProber interface {
	VerifyRestoreCredentialIsolation(context.Context, CredentialMaterial, CredentialMaterial) error
}

// RestoreProbe is held only during an isolated qualification run. The marker
// proves data predates the requested restore point and is never persisted in
// approval evidence.
type RestoreProbe struct {
	PointInTime time.Time
	Marker      string
}

// RestoreDataProber exercises data recovery on disposable qualification
// resources only. It is never called during customer lifecycle reconciliation.
type RestoreDataProber interface {
	PrepareRestore(context.Context, string, CredentialMaterial) (RestoreProbe, error)
	VerifyRestore(context.Context, string, CredentialMaterial, RestoreProbe) error
	CleanupRestore(context.Context, string, CredentialMaterial) error
}

type Database struct {
	// Health is a non-persistent read projection populated by Service.Get/List.
	Health             *HealthSummary
	ID                 string
	AccountID          string
	OrgID              string
	Name               string
	Spec               Spec
	BackendID          string
	BackendFingerprint string
	ProviderResourceID string
	// AccountingRequired is persisted before the first provider mutation and
	// survives failure, retries, and deletion. It must never be cleared.
	AccountingRequired          bool
	DataResourceID              string
	RecoveryRegion              string
	RestoreFromRecovery         bool
	RestoreRecoveryTimeline     uint32
	RestoreSourceDatabaseID     string
	RestoreSourceResourceID     string
	RestorePointInTime          time.Time
	EnvironmentCloneOperationID string
	State                       State
	DesiredGeneration           int64
	ObservedGeneration          int64
	LastErrorCode               string
	LeaseToken                  string
	LeaseUntil                  time.Time
	AttemptCount                int32
	RetryAt                     time.Time
	CreatedAt                   time.Time
	UpdatedAt                   time.Time
	DeletedAt                   *time.Time
	// PurgeAfter is when a scheduled delete's undo window ends
	// (ADR-20261029174950); zero unless the database is deleting on a
	// schedule. An immediate delete clears it.
	PurgeAfter time.Time
	// RestoreSlotUntil is set while a restored database holds the restore
	// slot past its owner's database limit (ADR-20261031123259): when it
	// passes with no room, the database's delete is scheduled.
	RestoreSlotUntil time.Time
	// ExpiresAt is when a restore made with a TTL (a branch) ends
	// (ADR-20261106103654): the branch sweep revokes its bindings and purges
	// it. Zero for every other database.
	ExpiresAt time.Time
	// Previews is what this database gives PR preview environments
	// (ADR-20261102123523); empty reads as off.
	Previews PreviewMode
	// Preview names the PR preview environment that owns this database; it
	// is zero for every other database.
	Preview PreviewOwner
}

// RestoreRange is the span a point-in-time restore from d can target at now:
// from the later of its creation and the start of its restore window, up to
// now (exclusive). Restore applies the same bounds; ok is false while d
// cannot be restored from.
func (d Database) RestoreRange(now time.Time) (earliest, latest time.Time, ok bool) {
	if d.State != StateReady || d.ProviderResourceID == "" || d.Spec.RestoreWindowSeconds <= 0 || !d.CreatedAt.Before(now) {
		return time.Time{}, time.Time{}, false
	}
	earliest = now.Add(-time.Duration(d.Spec.RestoreWindowSeconds) * time.Second)
	if earliest.Before(d.CreatedAt) {
		earliest = d.CreatedAt
	}
	return earliest, now, true
}

// Restorable reports whether a scheduled delete can still be undone at now.
func (d Database) Restorable(now time.Time) bool {
	return d.State == StateDeleting && !d.PurgeAfter.IsZero() && d.PurgeAfter.After(now)
}

type BindingState string

const (
	BindingStateProvisioning BindingState = "provisioning"
	BindingStateReady        BindingState = "ready"
	BindingStateDeleting     BindingState = "deleting"
	BindingStateRetiring     BindingState = "retiring"
	BindingStateFailed       BindingState = "failed"
	BindingStateDeleted      BindingState = "deleted"
)

type Binding struct {
	ConnectionLimit      int64
	ID                   string
	AccountID            string
	DatabaseAccountID    string
	DatabaseID           string
	AppID                string
	Scope                string
	EnvironmentKey       string
	Access               CredentialAccess
	ProviderIdentityID   string
	CredentialRef        string
	CredentialGeneration int64
	// RotationPreviousGeneration and RotationWakeID retain the old provider
	// identity until the runtime has completed its rolling credential refresh.
	// RotationCleanupReady is set by the scheduler only after that cutover.
	RotationPreviousGeneration int64
	RotationWakeID             string
	RotationCleanupReady       bool
	State                      BindingState
	LastErrorCode              string
	LeaseToken                 string
	LeaseUntil                 time.Time
	AttemptCount               int32
	RetryAt                    time.Time
	CreatedAt                  time.Time
	UpdatedAt                  time.Time
	DeletedAt                  *time.Time
	// appBindingLimit is the reservation's per-app ceiling, read by
	// ReserveBinding and never stored; zero leaves the count unbounded.
	appBindingLimit int
	// rehearsalCopy authorizes the worker's reservation on a hidden owned
	// restore copy. The reservation store does not persist this intent.
	rehearsalCopy *AppRehearsalCopy
}

// CredentialSink is implemented by the app-secret subsystem. Put must seal
// material before returning an opaque reference and be idempotent for a
// binding ID + generation. It is intentionally separate from Store.
type CredentialSink interface {
	Put(context.Context, Binding, CredentialMaterial) (string, error)
	// Delete receives the whole binding so a sink can recover the
	// deterministic reference after a crash between Put and catalog commit.
	Delete(context.Context, Binding) error
}

type Store interface {
	Reserve(context.Context, Database, int) (Database, bool, error)
	FindByName(context.Context, string, string) (Database, error)
	Get(context.Context, string, string) (Database, error)
	List(context.Context, string) ([]Database, error)
	Due(context.Context, bool, int, time.Time) ([]Database, error)
	Claim(context.Context, string, string, string, State, time.Time, time.Time) (Database, error)
	// ClaimDelete serializes the deleting transition with binding and restore
	// reservations. It must reject active bindings or restore descendants before
	// returning so callers can safely perform irreversible provider deletion.
	ClaimDelete(context.Context, string, string, string, time.Time, time.Time) (Database, error)
	BeginAccounting(context.Context, string, string, time.Time) error
	RecordProviderResource(context.Context, string, string, string, time.Time) error
	FinishProvision(context.Context, string, string, time.Time) (Database, error)
	Release(context.Context, string, string, State, string, time.Time, time.Time) error
	FinishDelete(context.Context, string, string, time.Time) (Database, error)
}

// CustomerDatabaseStore excludes operation-owned targets until the owning
// clone has published them. Internal lifecycle and accounting readers still
// need the complete catalogue, including private pending targets.
type CustomerDatabaseStore interface {
	GetCustomerDatabase(context.Context, string, string) (Database, error)
	ListCustomerDatabases(context.Context, string) ([]Database, error)
}

// UsageDatabaseCursor is the keyset position of the last database a usage
// sweep listed. The zero value lists from the beginning.
type UsageDatabaseCursor struct {
	UpdatedAt time.Time
	ID        string
}

func (c UsageDatabaseCursor) isZero() bool { return c.ID == "" && c.UpdatedAt.IsZero() }

// UsageStore is the durable metering boundary. It is separate from Store so
// lifecycle test doubles remain small while production PostgreSQL can provide
// an atomic, idempotent usage ledger and account snapshot.
type UsageStore interface {
	// ListUsageDatabases returns up to limit known provider resources ordered by
	// (updated_at, id), strictly after the cursor. The zero cursor starts
	// from the beginning; a sweep pages until a short page.
	ListUsageDatabases(ctx context.Context, after UsageDatabaseCursor, limit int) ([]Database, error)
	// RecordDiscoveredResource fences placement and active lifecycle leases.
	// Legacy unknown tombstones require explicit reconciliation, not discovery.
	RecordDiscoveredResource(context.Context, Database, string, time.Time) error
	Get(context.Context, string, string) (Database, error)
	UsageProgress(context.Context, string, string, time.Duration) (UsageProgress, error)
	// RecordUsage atomically replaces one complete window and advances coverage
	// only when the window is contiguous with the previously committed series.
	RecordUsage(context.Context, []UsageRecord) error
	// RecordSharedUsage links a restore to its independently metered root.
	RecordSharedUsage(context.Context, string, string, string, time.Duration) error
	UsageSnapshot(context.Context, string, time.Time) (UsageSnapshot, error)
}

// BindingStore persists the saga that connects one ready database to one app
// secret target. The lease token fences stale reconcilers; credential material
// itself never crosses this interface.
type BindingStore interface {
	ReserveBinding(context.Context, Binding) (Binding, bool, error)
	GetBinding(context.Context, string, string) (Binding, error)
	ListBindings(context.Context, string, string) ([]Binding, error)
	DueBindings(context.Context, bool, int, time.Time) ([]Binding, error)
	BeginBindingRotation(context.Context, string, string, string, time.Time) (Binding, bool, error)
	ClaimBinding(context.Context, string, string, string, BindingState, time.Time, time.Time) (Binding, error)
	// A rotated serving credential commits its ready receipt with a durable
	// runtime refresh, or permits cleanup when no old runtime remains.
	FinishBindingProvision(context.Context, string, string, string, string, time.Time) (Binding, error)
	FinishBindingRotationCleanup(context.Context, string, string, string, time.Time) (Binding, error)
	ReleaseBinding(context.Context, string, string, BindingState, string, time.Time, time.Time) error
	FinishBindingDelete(context.Context, string, string, time.Time) (Binding, error)
}

func ValidName(name string) bool {
	return api.ValidManagedPostgresDatabaseName(name)
}

// errInvalidName explains ValidName's rule in API problems.
var errInvalidName = fmt.Errorf("%w: name must start with a lowercase letter and use at most 63 lowercase letters, digits and hyphens", ErrInvalid)

func validBindingScope(scope string) bool {
	if !utf8.ValidString(scope) {
		return false
	}
	validScope := regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	return validScope.MatchString(scope)
}

// customerBindingEnvironmentKeyError refuses keys a workload would never see
// or that would shadow a platform setting (ADR-20261110120000): guest-init
// accepts only keys that start with a letter and drops platform identity
// keys, and PORT, GREGALE_* and FAAS_* belong to the platform.
func customerBindingEnvironmentKeyError(key string) error {
	if api.ValidateEnvKey(key) != nil {
		return fmt.Errorf("%w: environment key %q must start with a letter and contain only A-Z, 0-9 and underscore", ErrInvalid, key)
	}
	if api.PlatformProvidedEnvKey(key) {
		return fmt.Errorf("%w: environment key %q is set by the platform (PORT, GREGALE_*, FAAS_* and identity keys are reserved)", ErrInvalid, key)
	}
	return nil
}

func validEnvironmentKey(key string) bool {
	if !utf8.ValidString(key) {
		return false
	}
	validKey := regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,126}$`)
	return validKey.MatchString(key)
}

func validOpaqueID(value string) bool {
	if value == "" || len(value) > 255 || !utf8.ValidString(value) {
		return false
	}
	for _, character := range value {
		if character < 0x20 || character == 0x7f {
			return false
		}
	}
	return true
}

func validErrorCode(code string) bool {
	if code == "" {
		return true
	}
	validCode := regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	return validCode.MatchString(code)
}

func normalizeProviderError(err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return ErrNotFound
	case errors.Is(err, ErrConflict):
		return ErrConflict
	case errors.Is(err, ErrInvalid):
		return ErrInvalid
	case errors.Is(err, ErrUnsupported):
		return ErrUnsupported
	case errors.Is(err, ErrQuotaExceeded):
		return ErrQuotaExceeded
	default:
		return ErrUnavailable
	}
}

func providerErrorCode(err error) string {
	normalized := normalizeProviderError(err)
	switch {
	case errors.Is(normalized, ErrNotFound):
		return "not_found"
	case errors.Is(normalized, ErrConflict):
		return "conflict"
	case errors.Is(normalized, ErrInvalid):
		return "invalid"
	case errors.Is(normalized, ErrUnsupported):
		return "unsupported"
	case errors.Is(normalized, ErrQuotaExceeded):
		return "quota_exceeded"
	default:
		return "unavailable"
	}
}

func validMeter(meter Meter) bool {
	switch meter {
	case MeterActiveSeconds, MeterComputeUnitSeconds, MeterStorageByteSeconds, MeterHistoryByteSeconds, MeterSnapshotByteSeconds, MeterEgressBytes, MeterOperations:
		return true
	default:
		return false
	}
}

func contains[T comparable](items []T, target T) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func hasDuplicates[T comparable](items []T) bool {
	seen := make(map[T]struct{}, len(items))
	for _, item := range items {
		if _, ok := seen[item]; ok {
			return true
		}
		seen[item] = struct{}{}
	}
	return false
}
