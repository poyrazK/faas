// Package firecracker is the native managed-PostgreSQL backend (ADR-1027):
// one Firecracker VM per database on Gregale's own database nodes, provisioned
// through schedd's database scheduler and reached through pgproxyd. It
// implements managedpostgres.Provider. The driver never stores a password:
// credentials are SCRAM verifiers set inside the VM and published to the
// proxy.
package firecracker

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/dataapiinspectioncommand"
	"github.com/onebox-faas/faas/pkg/dbguest"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/pgextension"
	"github.com/onebox-faas/faas/pkg/pgscram"
)

// Scheduler is the schedd surface the driver uses; scheddpb.ScheddClient
// satisfies it.
type Scheduler interface {
	ProvisionDatabase(ctx context.Context, in *scheddpb.ProvisionDatabaseRequest, opts ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error)
	GetDatabase(ctx context.Context, in *scheddpb.DatabaseRef, opts ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error)
	DatabaseAdmin(ctx context.Context, in *scheddpb.DatabaseAdminRequest, opts ...grpc.CallOption) (*scheddpb.DatabaseAdminResponse, error)
	DeleteDatabase(ctx context.Context, in *scheddpb.DatabaseRef, opts ...grpc.CallOption) (*scheddpb.DeleteDatabaseResponse, error)
	SetDatabaseAlwaysOn(ctx context.Context, in *scheddpb.SetDatabaseAlwaysOnRequest, opts ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error)
	// WakeDatabase starts a database with its app (compute_start.go).
	WakeDatabase(ctx context.Context, in *scheddpb.DatabaseRef, opts ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error)
	// ParkDatabase suspends a database; only the scale-to-zero prober uses it.
	ParkDatabase(ctx context.Context, in *scheddpb.DatabaseRef, opts ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error)
	RestoreDatabase(ctx context.Context, in *scheddpb.RestoreDatabaseRequest, opts ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error)
	DatabaseUsage(ctx context.Context, in *scheddpb.DatabaseUsageRequest, opts ...grpc.CallOption) (*scheddpb.DatabaseUsageResponse, error)
	ResizeDatabase(ctx context.Context, in *scheddpb.ResizeDatabaseRequest, opts ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error)
	UpgradeDatabase(ctx context.Context, in *scheddpb.UpgradeDatabaseRequest, opts ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error)
	ImportDatabase(ctx context.Context, in *scheddpb.ImportDatabaseRequest, opts ...grpc.CallOption) (*scheddpb.DatabaseImportProgress, error)
	DatabaseImportStatus(ctx context.Context, in *scheddpb.DatabaseRef, opts ...grpc.CallOption) (*scheddpb.DatabaseImportProgress, error)
	CaptureDatabaseSnapshot(ctx context.Context, in *scheddpb.CaptureDatabaseSnapshotRequest, opts ...grpc.CallOption) (*scheddpb.DatabaseSnapshot, error)
	GetDatabaseSnapshot(ctx context.Context, in *scheddpb.DatabaseSnapshotRef, opts ...grpc.CallOption) (*scheddpb.DatabaseSnapshot, error)
	DeleteDatabaseSnapshot(ctx context.Context, in *scheddpb.DatabaseSnapshotRef, opts ...grpc.CallOption) (*scheddpb.DeleteDatabaseSnapshotResponse, error)
	// HoldDatabase and SetDatabaseComputeQuota carry the compute cap and
	// the delete grace period's hold (compute_cap.go).
	HoldDatabase(ctx context.Context, in *scheddpb.HoldDatabaseRequest, opts ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error)
	SetDatabaseComputeQuota(ctx context.Context, in *scheddpb.SetDatabaseComputeQuotaRequest, opts ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error)
	// SetDatabaseIdleTimeout and DatabaseComputeRuns carry the suspend
	// timeout and the compute activity (suspend_timeout.go, idle_tail.go).
	SetDatabaseIdleTimeout(ctx context.Context, in *scheddpb.SetDatabaseIdleTimeoutRequest, opts ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error)
	DatabaseComputeRuns(ctx context.Context, in *scheddpb.DatabaseUsageRequest, opts ...grpc.CallOption) (*scheddpb.DatabaseComputeRunsResponse, error)
}

// Verifiers publishes role verifiers to pgproxyd; *dbcreds.VerifierStore
// satisfies it.
type Verifiers interface {
	Put(ctx context.Context, databaseID, role string, v pgscram.Verifier) error
	Delete(ctx context.Context, databaseID, role string) error
	DeleteDatabase(ctx context.Context, databaseID string) error
}

// shape is one service class's VM size.
type shape struct {
	vcpus  int
	memMiB int
	// replicated runs a synchronous standby on a second node (ADR-1027
	// production class).
	replicated bool
}

// Config is the driver's view of its BackendConfig.
type Config struct {
	Region     string
	HostSuffix string
	Port       uint16
	TLSMode    string
	// DataAPIInspectionTrustSHA256 pins the CA set authorized for inspection.
	DataAPIInspectionTrustSHA256 string
	Database                     string
	Majors                       []int
	Classes                      map[managedpostgres.ServiceClass]shape
	MaxStorageBytes              int64
	// MaxRestoreWindowSeconds turns point-in-time restore on when positive
	// (set only where dbbackupd archives the database nodes' WAL) and bounds
	// a spec's restore window.
	MaxRestoreWindowSeconds int64
	// CredentialKey derives each credential's password and SCRAM salt
	// (at least 32 bytes, from the variable secret_env["credential-key"] names).
	// Issuing the same identity again yields the same login, which the
	// provider contract requires, while no password is ever stored.
	CredentialKey []byte
	// DataAPI issues data_api logins (the backend's data_api_enabled,
	// ADR-650): DML on schema api only, under the Data API's statement
	// timeout.
	DataAPI bool
	// Session issues direct session logins (the backend's session_enabled,
	// ADR-20261110120000).
	Session bool
}

// MinCredentialKeyBytes is the shortest accepted credential key.
const MinCredentialKeyBytes = 32

// Settings keys in BackendConfig.Settings.
const (
	settingHostSuffix = "host_suffix"
	settingPort       = "port"
	settingTLSMode    = "tls_mode"
	settingDatabase   = "database_name"
	settingMajors     = "postgres_majors"
	settingMaxStorage = "max_storage_bytes"
	settingMaxRestore = "max_restore_window_seconds"
)

// ParseConfig reads the backend settings. Class shapes are fixed and
// distinct, so Inspect can derive a database's class from its VM size.
func ParseConfig(backend managedpostgres.BackendConfig) (Config, error) {
	s := backend.Settings
	cfg := Config{
		Region: backend.Region, HostSuffix: strings.TrimPrefix(strings.ToLower(s[settingHostSuffix]), "."), DataAPI: backend.DataAPIEnabled, Session: backend.SessionEnabled,
		// Every major database nodes build bases for by default (the
		// database_vmmd role's pins); postgres_majors narrows it.
		Port: 5432, TLSMode: "verify-full", Database: "gregale", Majors: []int{15, 16, 17, 18}, MaxStorageBytes: 100 << 30,
		Classes: map[managedpostgres.ServiceClass]shape{
			managedpostgres.ClassDevelopment: {vcpus: 1, memMiB: 512},
			managedpostgres.ClassBurstable:   {vcpus: 2, memMiB: 1024},
			// Production keeps a synchronous standby on a second database
			// node: no acknowledged commit is lost with a node.
			managedpostgres.ClassProduction: {vcpus: 2, memMiB: 2048, replicated: true},
		},
	}
	if cfg.HostSuffix == "" {
		return Config{}, errors.New("firecracker: settings.host_suffix is required")
	}
	if v := s[settingPort]; v != "" {
		port, err := strconv.ParseUint(v, 10, 16)
		if err != nil || port == 0 {
			return Config{}, fmt.Errorf("firecracker: invalid port %q", v)
		}
		cfg.Port = uint16(port)
	}
	if v := s[settingTLSMode]; v != "" {
		if v != "require" && v != "verify-ca" && v != "verify-full" {
			return Config{}, fmt.Errorf("firecracker: invalid tls_mode %q", v)
		}
		cfg.TLSMode = v
	}
	if v := backend.DataAPIInspectionTrustSHA256; v != "" {
		if !dataapiinspectioncommand.ValidTrustBundleFingerprint(v) {
			return Config{}, errors.New("firecracker: invalid data_api_inspection_trust_sha256")
		}
		cfg.DataAPIInspectionTrustSHA256 = v
	}
	if v := s[settingDatabase]; v != "" {
		if !identifierPattern.MatchString(v) || v == "postgres" {
			return Config{}, fmt.Errorf("firecracker: invalid database_name %q", v)
		}
		cfg.Database = v
	}
	if v := s[settingMajors]; v != "" {
		cfg.Majors = nil
		for _, field := range strings.Split(v, ",") {
			major, err := strconv.Atoi(strings.TrimSpace(field))
			if err != nil || major < 14 || major > 18 {
				return Config{}, fmt.Errorf("firecracker: invalid postgres_majors %q", v)
			}
			cfg.Majors = append(cfg.Majors, major)
		}
	}
	if v := s[settingMaxStorage]; v != "" {
		max, err := strconv.ParseInt(v, 10, 64)
		if err != nil || max < 1<<30 {
			return Config{}, fmt.Errorf("firecracker: invalid max_storage_bytes %q", v)
		}
		cfg.MaxStorageBytes = max
	}
	if v := s[settingMaxRestore]; v != "" {
		window, err := strconv.ParseInt(v, 10, 64)
		if err != nil || window < 0 {
			return Config{}, fmt.Errorf("firecracker: invalid max_restore_window_seconds %q", v)
		}
		cfg.MaxRestoreWindowSeconds = window
	}
	return cfg, nil
}

// Connector opens a SQL session with issued credentials. Qualification
// probes use it; the default dials the material's endpoint (pgproxyd).
type Connector func(ctx context.Context, material managedpostgres.CredentialMaterial) (*pgx.Conn, error)

// Provider is the native backend.
type Provider struct {
	cfg       Config
	scheduler Scheduler
	verifiers Verifiers
	connect   Connector
	poll      time.Duration
}

// New builds a Provider over a schedd client and the verifier store.
func New(cfg Config, scheduler Scheduler, verifiers Verifiers) (*Provider, error) {
	if scheduler == nil || verifiers == nil {
		return nil, errors.New("firecracker: scheduler and verifier store are required")
	}
	if len(cfg.CredentialKey) < MinCredentialKeyBytes {
		return nil, fmt.Errorf("firecracker: the credential key needs at least %d bytes", MinCredentialKeyBytes)
	}
	return &Provider{cfg: cfg, scheduler: scheduler, verifiers: verifiers, connect: connectEndpoint, poll: 500 * time.Millisecond}, nil
}

// WithConnector replaces how probes reach the database (tests, or an
// operator host that reaches pgproxyd differently).
func (p *Provider) WithConnector(c Connector) *Provider {
	p.connect = c
	return p
}

var _ managedpostgres.Provider = (*Provider)(nil)

// Capabilities states what the backend does today. Point-in-time restore is
// on where the deployment archives WAL (max_restore_window_seconds). Usage
// comes from schedd's ledger, and a restore is its own database, metered
// apart from its source. A database switches between scale-to-zero and
// always-on in place, and its storage limit grows in place.
func (p *Provider) Capabilities() managedpostgres.Capabilities {
	classes := make([]managedpostgres.ServiceClass, 0, len(p.cfg.Classes))
	for _, class := range []managedpostgres.ServiceClass{managedpostgres.ClassDevelopment, managedpostgres.ClassBurstable, managedpostgres.ClassProduction} {
		if _, ok := p.cfg.Classes[class]; ok {
			classes = append(classes, class)
		}
	}
	access := []managedpostgres.CredentialAccess{managedpostgres.CredentialReadWrite, managedpostgres.CredentialReadOnly, managedpostgres.CredentialMigration}
	if p.cfg.Session {
		access = append(access, managedpostgres.CredentialSession)
	}
	if p.cfg.DataAPI {
		access = append(access, managedpostgres.CredentialDataAPI)
	}
	return managedpostgres.Capabilities{
		PostgresMajors:          append([]int(nil), p.cfg.Majors...),
		ServiceClasses:          classes,
		Availability:            []managedpostgres.Availability{managedpostgres.AvailabilitySingleZone},
		CredentialAccess:        access,
		ScaleToZero:             true,
		ScaleToZeroUpdate:       true,
		PooledConnections:       true,
		ClassResize:             len(classes) > 1,
		StorageResize:           true,
		MajorUpgrade:            len(p.cfg.Majors) > 1,
		MaxStorageBytes:         p.cfg.MaxStorageBytes,
		PointInTimeRestore:      p.cfg.MaxRestoreWindowSeconds > 0,
		MaxRestoreWindowSeconds: p.cfg.MaxRestoreWindowSeconds,
		RestoreUsageIsolated:    p.cfg.MaxRestoreWindowSeconds > 0,
		UsageMeters:             append([]managedpostgres.Meter(nil), usageMeters...),
	}
}

// usageMeters are the meters schedd's ledger answers for (ADR-1027): VM run
// time, vCPU-seconds, provisioned volume byte-seconds, archive byte-seconds
// and bytes pgproxyd sent to clients.
var usageMeters = []managedpostgres.Meter{
	managedpostgres.MeterActiveSeconds, managedpostgres.MeterComputeUnitSeconds, managedpostgres.MeterStorageByteSeconds,
	managedpostgres.MeterHistoryByteSeconds, managedpostgres.MeterEgressBytes,
}

// Provision places the database VM. Schedd bootstraps it in the background
// (ADR-1027 amendment 2026-11-02), so the database is pending until
// InspectProvision finds it bootstrapped and has created its customer
// database. Schedd placement is idempotent per resource id, and so is the
// init batch.
func (p *Provider) Provision(ctx context.Context, req managedpostgres.ProvisionRequest) (managedpostgres.ObservedDatabase, error) {
	if err := p.supports(req.Spec); err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	rt, err := p.scheduler.ProvisionDatabase(ctx, p.provisionRequest(resourceUUID(req.ResourceID), req.Spec))
	if err != nil {
		return managedpostgres.ObservedDatabase{}, providerError(err)
	}
	return p.initialized(ctx, p.observed(rt))
}

var _ managedpostgres.ProvisionInspector = (*Provider)(nil)

// InspectProvision is Inspect for a database still being provisioned: once
// schedd has bootstrapped it, it creates the customer database before
// reporting it ready. Inspect never does, since it must not wake the VM.
func (p *Provider) InspectProvision(ctx context.Context, providerResourceID string) (managedpostgres.ObservedDatabase, error) {
	obs, err := p.Inspect(ctx, providerResourceID)
	if err != nil {
		return obs, err
	}
	return p.initialized(ctx, obs)
}

// initialized runs the init batch on a bootstrapped database and observes
// it again; any other observation is returned as it is.
func (p *Provider) initialized(ctx context.Context, obs managedpostgres.ObservedDatabase) (managedpostgres.ObservedDatabase, error) {
	if obs.Status != managedpostgres.ProviderStatusReady {
		return obs, nil
	}
	init, err := initSQL(p.cfg.Database)
	if err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	if err := p.admin(ctx, obs.ProviderResourceID, init); err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	return p.Inspect(ctx, obs.ProviderResourceID)
}

func (p *Provider) provisionRequest(id string, spec managedpostgres.Spec) *scheddpb.ProvisionDatabaseRequest {
	shape := p.cfg.Classes[spec.Class]
	return &scheddpb.ProvisionDatabaseRequest{
		DatabaseId: id, PostgresMajor: int32(spec.PostgresMajor), VcpuCount: int32(shape.vcpus),
		MemMib: int32(shape.memMiB), VolumeBytes: spec.StorageLimitBytes, AlwaysOn: !spec.ScaleToZero,
		RestoreWindowSeconds: spec.RestoreWindowSeconds, Replicated: shape.replicated,
	}
}

// resourceNamespace scopes the database ids derived from resource ids.
var resourceNamespace = uuid.MustParse("6f1b7c2e-0d4a-5e8f-9b3c-1a2d3e4f5a6b")

// resourceUUID is the schedd database id of a resource id: the id itself
// when it is a UUID (Gregale's database ids are), otherwise a name-based
// UUID of it, so a retry with the same resource id names the same VM.
func resourceUUID(resourceID string) string {
	if id, err := uuid.Parse(resourceID); err == nil && len(resourceID) == 36 {
		return id.String()
	}
	return uuid.NewSHA1(resourceNamespace, []byte(resourceID)).String()
}

// supports admits only specs Inspect reports back unchanged, since the
// service fails a database whose observed spec differs. An unbounded volume
// has no VM equivalent.
func (p *Provider) supports(spec managedpostgres.Spec) error {
	if err := p.Capabilities().Supports(spec); err != nil {
		return err
	}
	if spec.Region != p.cfg.Region || spec.StorageLimitBytes <= 0 {
		return managedpostgres.ErrUnsupported
	}
	return nil
}

// Inspect reports the database and the spec it implements, derived from
// the VM schedd runs.
func (p *Provider) Inspect(ctx context.Context, providerResourceID string) (managedpostgres.ObservedDatabase, error) {
	rt, err := p.scheduler.GetDatabase(ctx, &scheddpb.DatabaseRef{DatabaseId: providerResourceID})
	if err != nil {
		return managedpostgres.ObservedDatabase{}, providerError(err)
	}
	return p.observed(rt), nil
}

func (p *Provider) observed(rt *scheddpb.DatabaseRuntime) managedpostgres.ObservedDatabase {
	// The dataset is the database's volume, which only this resource id
	// names; a restore creates a new id.
	obs := managedpostgres.ObservedDatabase{ProviderResourceID: rt.GetDatabaseId(), DataResourceID: rt.GetDatabaseId(), ComputeState: managedpostgres.ComputeStateUnknown}
	if rt.GetRestoreSourceId() != "" && rt.GetRestoreTarget() != nil {
		// Schedd's record of what the volume was recovered from, fixed when
		// the restore was placed.
		obs.RestoreLineage = &managedpostgres.RestoreLineage{SourceResourceID: rt.GetRestoreSourceId(), PointInTime: rt.GetRestoreTarget().AsTime()}
	}
	switch {
	case rt.GetResizePending():
		obs.Status = managedpostgres.ProviderStatusPending
	case rt.GetState() == "parked":
		obs.Status, obs.ComputeState = managedpostgres.ProviderStatusReady, managedpostgres.ComputeStateSuspended
	case rt.GetState() == "running":
		obs.Status, obs.ComputeState = managedpostgres.ProviderStatusReady, managedpostgres.ComputeStateActive
	case rt.GetState() == "waking", rt.GetState() == "parking", rt.GetState() == "maintenance_handoff":
		obs.Status, obs.ComputeState = managedpostgres.ProviderStatusReady, managedpostgres.ComputeStateWaking
	case rt.GetState() == "moving", rt.GetState() == "upgrading":
		obs.Status = managedpostgres.ProviderStatusPending
	case rt.GetState() == "deleting":
		obs.Status = managedpostgres.ProviderStatusDeleting
	case rt.GetState() == "failed":
		obs.Status = managedpostgres.ProviderStatusFailed
	default:
		obs.Status = managedpostgres.ProviderStatusPending
	}
	obs.Spec = p.specFor(rt)
	return obs
}

// specFor derives the portable spec from the stored VM shape.
func (p *Provider) specFor(rt *scheddpb.DatabaseRuntime) managedpostgres.Spec {
	spec := managedpostgres.Spec{
		Region: p.cfg.Region, PostgresMajor: int(rt.GetPostgresMajor()), Availability: managedpostgres.AvailabilitySingleZone,
		ScaleToZero: !rt.GetAlwaysOn(), StorageLimitBytes: rt.GetVolumeBytes(), RestoreWindowSeconds: rt.GetRestoreWindowSeconds(),
	}
	for class, s := range p.cfg.Classes {
		if int32(s.vcpus) == rt.GetVcpuCount() && int32(s.memMiB) == rt.GetMemMib() && s.replicated == rt.GetReplicated() {
			spec.Class = class
		}
	}
	return spec
}

var _ managedpostgres.UpdateObserver = (*Provider)(nil)

// ObserveUpdate reads schedd's configuration and resize-pending state.
func (p *Provider) ObserveUpdate(ctx context.Context, req managedpostgres.UpdateRequest) (managedpostgres.ObservedDatabase, error) {
	return p.Inspect(ctx, req.ResourceID)
}

// Update changes a database's class, storage limit or compute policy in
// place, or upgrades it to a later major (upgrade). The region and restore
// window are fixed, and storage only grows. A class or storage change resizes the VM through schedd, which
// restarts a running database on the new shape; the observation stays
// pending until that is done, and repeating the request resumes it.
// Moving into the production class gives the database a synchronous
// standby on another node, which attaches once it runs; moving out
// retires the standby.
// Turning always-on on leaves a parked database to schedd's keep-warm
// sweep, so the observation may still be suspended for one sweep.
func (p *Provider) Update(ctx context.Context, req managedpostgres.UpdateRequest) (managedpostgres.ObservedDatabase, error) {
	if req.ResourceID == "" || (req.DataResourceID != "" && req.DataResourceID != req.ResourceID) {
		return managedpostgres.ObservedDatabase{}, managedpostgres.ErrInvalid
	}
	if req.AutomaticResize {
		return p.autoGrowStorage(ctx, req)
	}
	if req.Spec.PostgresMajor != req.PreviousSpec.PostgresMajor {
		return p.upgrade(ctx, req)
	}
	changeable := req.PreviousSpec
	changeable.ScaleToZero, changeable.Class, changeable.StorageLimitBytes = req.Spec.ScaleToZero, req.Spec.Class, req.Spec.StorageLimitBytes
	if changeable != req.Spec || req.Spec.StorageLimitBytes < req.PreviousSpec.StorageLimitBytes {
		return managedpostgres.ObservedDatabase{}, managedpostgres.ErrUnsupported
	}
	if err := p.supports(req.Spec); err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	id := resourceUUID(req.ResourceID)
	rt, err := p.scheduler.SetDatabaseAlwaysOn(ctx, &scheddpb.SetDatabaseAlwaysOnRequest{DatabaseId: id, AlwaysOn: !req.Spec.ScaleToZero})
	if err != nil {
		return managedpostgres.ObservedDatabase{}, providerError(err)
	}
	if req.Spec.Class != req.PreviousSpec.Class || req.Spec.StorageLimitBytes != req.PreviousSpec.StorageLimitBytes || rt.GetResizePending() {
		shape := p.cfg.Classes[req.Spec.Class]
		rt, err = p.scheduler.ResizeDatabase(ctx, &scheddpb.ResizeDatabaseRequest{
			DatabaseId: id, VcpuCount: int32(shape.vcpus), MemMib: int32(shape.memMiB), VolumeBytes: req.Spec.StorageLimitBytes,
			Replicated: &shape.replicated,
		})
		if err != nil {
			return managedpostgres.ObservedDatabase{}, providerError(err)
		}
	}
	return p.observed(rt), nil
}

// upgradeNamespace derives an upgrade's operation id from the request's
// idempotency key, so every retry of one journaled change names the same
// upgrade.
var upgradeNamespace = uuid.MustParse("9e2b7c41-5d3a-4f86-b1c0-7a4e6d2f8b35")

// upgrade upgrades the database in place to a later major with pg_upgrade
// (ADR-1027). Nothing else changes with it. Schedd parks the database for
// it and reports it pending until the new major serves. The idempotency key
// names the upgrade, so repeating the request reads its progress or
// outcome and never upgrades twice: a refusal or a broken cluster is a
// *ChangeRejectedError.
func (p *Provider) upgrade(ctx context.Context, req managedpostgres.UpdateRequest) (managedpostgres.ObservedDatabase, error) {
	rest := req.Spec
	rest.PostgresMajor = req.PreviousSpec.PostgresMajor
	if rest != req.PreviousSpec || req.Spec.PostgresMajor <= req.PreviousSpec.PostgresMajor || req.IdempotencyKey == "" {
		return managedpostgres.ObservedDatabase{}, managedpostgres.ErrUnsupported
	}
	if err := p.supports(req.Spec); err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	operation := uuid.NewSHA1(upgradeNamespace, []byte(req.IdempotencyKey)).String()
	rt, err := p.scheduler.UpgradeDatabase(ctx, &scheddpb.UpgradeDatabaseRequest{
		DatabaseId: resourceUUID(req.ResourceID), PostgresMajor: int32(req.Spec.PostgresMajor), OperationId: operation, DatabaseName: p.cfg.Database, //nolint:gosec // majors are validated
	})
	if err != nil {
		if st := status.Convert(err); st.Code() == codes.FailedPrecondition && st.Message() == pgextension.UpgradeUnavailable {
			return managedpostgres.ObservedDatabase{}, &managedpostgres.ChangeRejectedError{Code: pgextension.UpgradeUnavailable}
		}
		return managedpostgres.ObservedDatabase{}, providerError(err)
	}
	switch rt.GetUpgrade().GetState() {
	case "refused":
		return managedpostgres.ObservedDatabase{}, &managedpostgres.ChangeRejectedError{Code: "upgrade_refused"}
	case "failed":
		return managedpostgres.ObservedDatabase{}, &managedpostgres.ChangeRejectedError{Code: "upgrade_failed"}
	}
	return p.observed(rt), nil
}

// Restore creates the database as the source recovered to the point in
// time, from the source's archived WAL and base backups (ADR-1027
// durability). Schedd restores it in the background: the database reports
// pending until it has recovered, promoted and taken its own first base
// backup. Repeating the request returns the same database.
func (p *Provider) Restore(ctx context.Context, req managedpostgres.RestoreRequest) (managedpostgres.ObservedDatabase, error) {
	if req.ResourceID == "" || req.SourceResourceID == "" || req.ResourceID == req.SourceResourceID || req.PointInTime.IsZero() {
		return managedpostgres.ObservedDatabase{}, managedpostgres.ErrInvalid
	}
	if !p.Capabilities().PointInTimeRestore {
		return managedpostgres.ObservedDatabase{}, managedpostgres.ErrUnsupported
	}
	if err := p.supports(req.Spec); err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	request := &scheddpb.RestoreDatabaseRequest{
		Database: p.provisionRequest(resourceUUID(req.ResourceID), req.Spec), SourceDatabaseId: req.SourceResourceID,
		PointInTime: timestamppb.New(req.PointInTime),
	}
	var rt *scheddpb.DatabaseRuntime
	var err error
	if req.FromRecoveryArchive {
		scheduler, ok := p.scheduler.(interface {
			RestoreDatabaseFromRecovery(context.Context, *scheddpb.RestoreDatabaseFromRecoveryRequest, ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error)
		})
		if !ok {
			return managedpostgres.ObservedDatabase{}, managedpostgres.ErrUnsupported
		}
		rt, err = scheduler.RestoreDatabaseFromRecovery(ctx, &scheddpb.RestoreDatabaseFromRecoveryRequest{Restore: request, RecoveryRegion: p.cfg.Region, RecoveryTimeline: req.RecoveryTimeline})
	} else {
		rt, err = p.scheduler.RestoreDatabase(ctx, request)
	}
	if err != nil {
		return managedpostgres.ObservedDatabase{}, providerError(err)
	}
	return p.observed(rt), nil
}

var _ managedpostgres.ResourceDiscoverer = (*Provider)(nil)

// Discover finds the database a resource id names when its creation may
// have succeeded without an acknowledgement (a timed-out Provision or
// Restore). The database id derives from the resource id, so it is
// schedd's record under that id; absent is ErrNotFound, which the service
// does not take as proof that nothing will appear. A record restored from
// another source is not this restore.
func (p *Provider) Discover(ctx context.Context, req managedpostgres.ResourceDiscoveryRequest) (string, error) {
	if req.ResourceID == "" || len(req.ResourceID) > 255 {
		return "", managedpostgres.ErrInvalid
	}
	id := resourceUUID(req.ResourceID)
	rt, err := p.scheduler.GetDatabase(ctx, &scheddpb.DatabaseRef{DatabaseId: id})
	if err != nil {
		return "", providerError(err)
	}
	if rt.GetDatabaseId() != id || rt.GetRestoreSourceId() != req.RestoreSourceResourceID {
		return "", managedpostgres.ErrConflict
	}
	return id, nil
}

// Delete removes the VM, its volume and every published verifier.
func (p *Provider) Delete(ctx context.Context, req managedpostgres.DeleteRequest) (managedpostgres.DeleteResult, error) {
	id := req.ProviderResourceID
	if id == "" {
		id = resourceUUID(req.ResourceID)
	}
	if _, err := p.scheduler.DeleteDatabase(ctx, &scheddpb.DatabaseRef{DatabaseId: id}); err != nil && status.Code(err) != codes.NotFound {
		return managedpostgres.DeleteResult{}, providerError(err)
	}
	if err := p.verifiers.DeleteDatabase(ctx, id); err != nil {
		return managedpostgres.DeleteResult{}, err
	}
	return managedpostgres.DeleteResult{Done: true}, nil
}

// IssueCredentials sets the binding's password on its role, as a verifier,
// and publishes the same verifier to pgproxyd. Issuing the same identity
// again returns the same login (the contract's idempotency); the password
// is derived, never stored.
func (p *Provider) IssueCredentials(ctx context.Context, req managedpostgres.CredentialRequest) (managedpostgres.CredentialMaterial, error) {
	if req.ProviderResourceID == "" || req.IdentityKey == "" {
		return managedpostgres.CredentialMaterial{}, managedpostgres.ErrInvalid
	}
	if req.Access == managedpostgres.CredentialReplicaOnly {
		rt, err := p.scheduler.GetDatabase(ctx, &scheddpb.DatabaseRef{DatabaseId: req.ProviderResourceID})
		if err != nil {
			return managedpostgres.CredentialMaterial{}, providerError(err)
		}
		if !rt.GetReplicated() {
			return managedpostgres.CredentialMaterial{}, managedpostgres.ErrUnsupported
		}
	} else if !slices.Contains(p.Capabilities().CredentialAccess, req.Access) {
		return managedpostgres.CredentialMaterial{}, managedpostgres.ErrUnsupported
	}
	password, salt := p.derive(req)
	return p.issue(ctx, req, password, salt)
}

// issue sets password on the request's role, as a verifier, publishes the
// same verifier to pgproxyd and returns the login.
func (p *Provider) issue(ctx context.Context, req managedpostgres.CredentialRequest, password string, salt []byte) (managedpostgres.CredentialMaterial, error) {
	role := credentialRoleName(req.ProviderResourceID, req.IdentityKey, req.Access)
	verifier, err := pgscram.NewVerifierWithSalt(password, salt, pgscram.DefaultIterations)
	if err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	scope := credentialScope(req.ProviderResourceID, p.cfg.Database)
	batch, err := credentialSQL(p.cfg.Database, role, scope, req.Access, verifier.String())
	if err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	// Declared custom roles, and the Data API fence (ADR-20261116213000).
	fence, grants, err := customRoleLoginSQL(p.cfg.Database, role, scope, req.Access, req.CustomRoles.Names(), req.CustomRoleDefault)
	if err != nil {
		return managedpostgres.CredentialMaterial{}, managedpostgres.ErrInvalid
	}
	batch = fence + batch + grants
	if req.TimeoutPolicy.Revision != 0 {
		if req.Access != managedpostgres.CredentialReadWrite && req.Access != managedpostgres.CredentialReadOnly {
			return managedpostgres.CredentialMaterial{}, managedpostgres.ErrUnsupported
		}
		settings, err := bindingTimeoutSQL(p.cfg.Database, role, req.TimeoutPolicy)
		if err != nil {
			return managedpostgres.CredentialMaterial{}, err
		}
		batch += settings
	}
	if err := p.admin(ctx, req.ProviderResourceID, batch); err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	if err := p.verifiers.Put(ctx, req.ProviderResourceID, role, verifier); err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	material := managedpostgres.CredentialMaterial{
		ProviderIdentityID: role, Username: role, Password: password, Database: p.cfg.Database, TLSMode: p.cfg.TLSMode,
		// The pooled endpoint shares a few server connections among many
		// clients, transaction by transaction; runtime credentials use it,
		// migrations the direct one. Read-only credentials use the pooled
		// read-only endpoint, served by the database's standby while it
		// holds every acknowledged commit, else by the primary (ADR-1027
		// amendment 2026-11-11).
		Endpoints: []managedpostgres.Endpoint{
			{Role: managedpostgres.EndpointDirect, Host: req.ProviderResourceID + "." + p.cfg.HostSuffix, Port: p.cfg.Port},
			{Role: managedpostgres.EndpointPooled, Host: req.ProviderResourceID + "-pooler." + p.cfg.HostSuffix, Port: p.cfg.Port},
			{Role: managedpostgres.EndpointReadOnly, Host: req.ProviderResourceID + "-ro-pooler." + p.cfg.HostSuffix, Port: p.cfg.Port},
		},
	}
	if req.Access == managedpostgres.CredentialReplicaOnly {
		material.Endpoints = []managedpostgres.Endpoint{{
			Role: managedpostgres.EndpointReplicaOnly,
			Host: req.ProviderResourceID + dbguest.ReplicaOnlySuffix + "-pooler." + p.cfg.HostSuffix,
			Port: p.cfg.Port,
		}}
	}
	return material, material.Validate()
}

// RevokeCredentials disables the role and removes its verifier, so the
// proxy refuses it before anything wakes.
func (p *Provider) RevokeCredentials(ctx context.Context, req managedpostgres.CredentialRequest) error {
	role := credentialRoleName(req.ProviderResourceID, req.IdentityKey, req.Access)
	if err := p.verifiers.Delete(ctx, req.ProviderResourceID, role); err != nil {
		return err
	}
	batch, err := revokeSQL(role)
	if err != nil {
		return err
	}
	err = p.admin(ctx, req.ProviderResourceID, batch)
	if errors.Is(err, managedpostgres.ErrNotFound) {
		return nil
	}
	return err
}

// Usage reads the window from schedd's ledger, which outlives the database
// so its last windows stay collectable after deletion. Asking again for a
// past window gives the same answer.
func (p *Provider) Usage(ctx context.Context, providerResourceID string, window managedpostgres.UsageWindow) (managedpostgres.Usage, error) {
	if providerResourceID == "" || window.From.IsZero() || !window.To.After(window.From) {
		return managedpostgres.Usage{}, managedpostgres.ErrInvalid
	}
	resp, err := p.scheduler.DatabaseUsage(ctx, &scheddpb.DatabaseUsageRequest{
		DatabaseId: providerResourceID, From: timestamppb.New(window.From), To: timestamppb.New(window.To),
	})
	if err != nil {
		return managedpostgres.Usage{}, providerError(err)
	}
	usage := managedpostgres.Usage{Window: window, Readings: []managedpostgres.MeterReading{
		{Meter: managedpostgres.MeterActiveSeconds, Quantity: resp.GetActiveSeconds()},
		{Meter: managedpostgres.MeterComputeUnitSeconds, Quantity: resp.GetComputeUnitSeconds()},
		{Meter: managedpostgres.MeterStorageByteSeconds, Quantity: resp.GetStorageByteSeconds()},
		{Meter: managedpostgres.MeterHistoryByteSeconds, Quantity: resp.GetHistoryByteSeconds()},
		{Meter: managedpostgres.MeterEgressBytes, Quantity: resp.GetEgressBytes()},
	}}
	if err := usage.Validate(); err != nil {
		return managedpostgres.Usage{}, managedpostgres.ErrUnavailable
	}
	return usage, nil
}

// admin runs a batch through schedd, which wakes the database first.
func (p *Provider) admin(ctx context.Context, databaseID, sql string) error {
	resp, err := p.scheduler.DatabaseAdmin(ctx, &scheddpb.DatabaseAdminRequest{DatabaseId: databaseID, Sql: sql})
	if err != nil {
		return providerError(err)
	}
	if resp.GetErrorCode() != "" {
		// P0001 is the batch's own privilege assertion; anything else is
		// an unexpected SQL failure. Neither carries PostgreSQL output.
		if resp.GetSqlstate() == "P0001" {
			return managedpostgres.ErrConflict
		}
		if resp.GetSqlstate() == sqlstateBypassRLSConflict {
			return managedpostgres.ErrBypassRLSConflict
		}
		return fmt.Errorf("%w: admin batch failed (sqlstate %s)", managedpostgres.ErrUnavailable, resp.GetSqlstate())
	}
	return nil
}

// derive returns the credential's password and SCRAM salt. Both are keyed
// HMACs of the binding (database, identity, access), so a re-issue is
// byte-identical: the same password and the same verifier, so pgproxyd's
// cached verifier never goes stale. A rotation is a new identity key, hence
// a new role and password. The password is URL-safe base64: printable
// ASCII, for which SASLprep is the identity.
func (p *Provider) derive(req managedpostgres.CredentialRequest) (string, []byte) {
	mac := func(label string) []byte {
		h := hmac.New(sha256.New, p.cfg.CredentialKey)
		h.Write([]byte(label + "\x00" + req.ProviderResourceID + "\x00" + req.IdentityKey + "\x00" + string(req.Access)))
		return h.Sum(nil)
	}
	return base64.RawURLEncoding.EncodeToString(mac("firecracker-password-v1")), mac("firecracker-scram-salt-v1")[:16]
}

// providerError normalizes schedd errors to the package sentinels. Schedd's
// status messages carry ids and states, never credentials.
func providerError(err error) error {
	sentinel := managedpostgres.ErrUnavailable
	st := status.Convert(err)
	switch st.Code() {
	case codes.NotFound:
		sentinel = managedpostgres.ErrNotFound
	case codes.InvalidArgument:
		sentinel = managedpostgres.ErrInvalid
	case codes.FailedPrecondition:
		sentinel = managedpostgres.ErrConflict
	case codes.ResourceExhausted:
		sentinel = managedpostgres.ErrQuotaExceeded
	}
	return fmt.Errorf("%w: schedd %s: %s", sentinel, st.Code(), st.Message())
}

var _ managedpostgres.DatabaseObserver = (*Provider)(nil)

// Observe reports the database for the health collector. It reads schedd's
// record only, as Inspect does: it never wakes the VM or connects to
// PostgreSQL, so a parked database stays parked.
func (p *Provider) Observe(ctx context.Context, providerResourceID string) (managedpostgres.ObservedDatabase, error) {
	if providerResourceID == "" {
		return managedpostgres.ObservedDatabase{}, managedpostgres.ErrInvalid
	}
	return p.Inspect(ctx, providerResourceID)
}
