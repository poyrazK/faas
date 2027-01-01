package scheddgrpc

import (
	"context"
	"errors"
	"slices"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dbguest"
	"github.com/onebox-faas/faas/pkg/dbguest/extensionpb"
	"github.com/onebox-faas/faas/pkg/dbrefusal"
	"github.com/onebox-faas/faas/pkg/dbsched"
	"github.com/onebox-faas/faas/pkg/pgextension"
)

// Platform client identities allowed on the database RPCs.
const (
	callerAPID    = "apid.faas"
	callerPgproxy = "pgproxyd.faas"
)

// DatabaseScheduler is schedd's database scheduler (ADR-1027);
// *dbsched.Scheduler satisfies it.
type DatabaseScheduler interface {
	StartProvision(ctx context.Context, req dbsched.ProvisionRequest) (dbsched.VM, error)
	Wake(ctx context.Context, id string) (dbsched.VM, error)
	Park(ctx context.Context, id string) error
	Touch(ctx context.Context, id string) error
	Admin(ctx context.Context, id, sql string) (dbguest.Response, error)
	Delete(ctx context.Context, id string) error
	Get(ctx context.Context, id string) (dbsched.VM, error)
	SetAlwaysOn(ctx context.Context, id string, alwaysOn bool) (dbsched.VM, error)
	Restore(ctx context.Context, req dbsched.RestoreRequest) (dbsched.VM, error)
	Usage(ctx context.Context, id string, from, to time.Time) (dbsched.Usage, error)
	RecordEgress(ctx context.Context, id string, bytes int64) error
	Resize(ctx context.Context, id string, shape dbsched.Shape) (dbsched.VM, error)
	StartUpgrade(ctx context.Context, id string, major int, operation string) (dbsched.VM, error)
	Import(ctx context.Context, id string, spec dbsched.ImportSpec) (dbguest.ImportStatus, error)
	ImportStatus(ctx context.Context, id string) (dbguest.ImportStatus, error)
	CaptureSnapshot(ctx context.Context, id, name string, point time.Time) (dbsched.Snapshot, error)
	GetSnapshot(ctx context.Context, id, name string) (dbsched.Snapshot, error)
	DeleteSnapshot(ctx context.Context, id, name string) error
	SetHold(ctx context.Context, id string, held bool) (dbsched.VM, error)
	SetComputeQuota(ctx context.Context, id string, quotaUnitSeconds int64) (dbsched.VM, error)
	SetIdleTimeout(ctx context.Context, id string, timeout time.Duration) (dbsched.VM, error)
	ComputeRuns(ctx context.Context, id string, from, to time.Time) (dbsched.ComputeRuns, error)
}

// WithDatabases enables the database RPCs.
func (s *Server) WithDatabases(d DatabaseScheduler) *Server {
	s.databases = d
	return s
}

// requireCaller admits an mTLS client whose certificate names one of
// allowed. A caller without TLS reached schedd's unix socket, whose
// permissions are the boundary there.
func requireCaller(ctx context.Context, allowed ...string) error {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return status.Error(codes.PermissionDenied, "database rpc: no peer")
	}
	tlsInfo, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok {
		return nil
	}
	certs := tlsInfo.State.PeerCertificates
	if len(certs) == 0 || !slices.Contains(allowed, certs[0].Subject.CommonName) {
		return status.Error(codes.PermissionDenied, "database rpc: caller not allowed")
	}
	return nil
}

func (s *Server) databaseScheduler(ctx context.Context, allowed ...string) (DatabaseScheduler, error) {
	if s.databases == nil {
		return nil, status.Error(codes.Unimplemented, "database scheduler is not enabled")
	}
	if err := requireCaller(ctx, allowed...); err != nil {
		return nil, err
	}
	return s.databases, nil
}

func databaseRuntime(vm dbsched.VM) *scheddpb.DatabaseRuntime {
	rt := &scheddpb.DatabaseRuntime{
		DatabaseId: vm.DatabaseID, NodeId: vm.NodeID, State: string(vm.State),
		Bootstrapped: vm.Bootstrapped, LastError: vm.LastError, VmmdTarget: vm.NodeTarget,
		PostgresMajor: int32(vm.Major), VcpuCount: int32(vm.VcpuCount), MemMib: int32(vm.MemMiB), VolumeBytes: vm.VolumeBytes,
		AlwaysOn: vm.AlwaysOn, RestoreWindowSeconds: vm.RestoreWindowSeconds, RestoreSourceId: vm.RestoreSource,
		ResizePending: vm.ResizePending, Replicated: vm.Replicated, StandbyNodeId: vm.StandbyNode, StandbySynced: vm.StandbySynced,
		MajorHistoryComplete: true, Held: vm.Held, ComputeQuotaUnitSeconds: vm.ComputeQuotaUnitSeconds,
		ReplicaVmmdTarget: vm.ReplicaTarget, PrimaryEpochMicros: vm.StateChangedAt.UnixMicro(),
		IdleTimeoutSeconds: int64(vm.IdleTimeout / time.Second),
	}
	for _, span := range vm.MajorHistory {
		rt.MajorHistory = append(rt.MajorHistory, &scheddpb.DatabaseMajorSpan{PostgresMajor: int32(span.Major), Until: timestamppb.New(span.Until)}) //nolint:gosec // persisted majors are 14-18
	}
	if vm.RestoreSource != "" {
		rt.RestoreTarget = timestamppb.New(vm.RestoreTarget)
	}
	if !vm.RestoreRecoveredTo.IsZero() {
		rt.RestoreRecoveredTo = timestamppb.New(vm.RestoreRecoveredTo)
	}
	if !vm.CreatedAt.IsZero() {
		rt.CreatedAt = timestamppb.New(vm.CreatedAt)
	}
	if up := vm.Upgrade; up.Operation != "" {
		state := up.Result
		if state == "" {
			state = "running"
		}
		rt.Upgrade = &scheddpb.DatabaseUpgrade{OperationId: up.Operation, FromMajor: int32(up.From), ToMajor: int32(up.To), State: state} //nolint:gosec // majors are 14-18
	}
	return rt
}

func provisionRequest(req *scheddpb.ProvisionDatabaseRequest) dbsched.ProvisionRequest {
	return dbsched.ProvisionRequest{
		DatabaseID: req.GetDatabaseId(), Major: int(req.GetPostgresMajor()), VcpuCount: int(req.GetVcpuCount()),
		MemMiB: int(req.GetMemMib()), VolumeBytes: req.GetVolumeBytes(), AlwaysOn: req.GetAlwaysOn(),
		RestoreWindowSeconds: req.GetRestoreWindowSeconds(), Replicated: req.GetReplicated(),
	}
}

// ProvisionDatabase places a database; schedd bootstraps it in the
// background and GetDatabase reports it provisioning until it is parked.
func (s *Server) ProvisionDatabase(ctx context.Context, req *scheddpb.ProvisionDatabaseRequest) (*scheddpb.DatabaseRuntime, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	pr := provisionRequest(req)
	if err := pr.Validate(); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	vm, err := d.StartProvision(ctx, pr)
	if err != nil {
		return nil, s.databaseStatus("provision", err)
	}
	return databaseRuntime(vm), nil
}

// RestoreDatabase places a point-in-time restore; schedd runs it in the
// background and GetDatabase reports it provisioning until it is done.
func (s *Server) RestoreDatabase(ctx context.Context, req *scheddpb.RestoreDatabaseRequest) (*scheddpb.DatabaseRuntime, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	return s.restoreDatabase(ctx, d, req, "", 0)
}

func (s *Server) RestoreDatabaseFromRecovery(ctx context.Context, req *scheddpb.RestoreDatabaseFromRecoveryRequest) (*scheddpb.DatabaseRuntime, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	if !dbsched.ValidRecoveryRegion(req.GetRecoveryRegion()) {
		return nil, status.Error(codes.InvalidArgument, "invalid recovery region")
	}
	return s.restoreDatabase(ctx, d, req.GetRestore(), req.GetRecoveryRegion(), req.GetRecoveryTimeline())
}

func (s *Server) restoreDatabase(ctx context.Context, d DatabaseScheduler, req *scheddpb.RestoreDatabaseRequest, region string, timeline uint32) (*scheddpb.DatabaseRuntime, error) {
	if req.GetDatabase() == nil || req.GetPointInTime().CheckValid() != nil {
		return nil, status.Error(codes.InvalidArgument, "restore needs a database and a point in time")
	}
	rr := dbsched.RestoreRequest{ProvisionRequest: provisionRequest(req.GetDatabase()), Source: req.GetSourceDatabaseId(), Target: req.GetPointInTime().AsTime(),
		Snapshot: req.GetSnapshot(), RecoveryRegion: region, RecoveryTimeline: timeline}
	if err := rr.Validate(); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	vm, err := d.Restore(ctx, rr)
	if err != nil {
		return nil, s.databaseStatus("restore", err)
	}
	return databaseRuntime(vm), nil
}

func (s *Server) WakeDatabase(ctx context.Context, req *scheddpb.DatabaseRef) (*scheddpb.DatabaseRuntime, error) {
	d, err := s.databaseScheduler(ctx, callerAPID, callerPgproxy)
	if err != nil {
		return nil, err
	}
	vm, err := d.Wake(ctx, req.GetDatabaseId())
	if err != nil {
		return nil, s.databaseStatus("wake", err)
	}
	return databaseRuntime(vm), nil
}

func (s *Server) ParkDatabase(ctx context.Context, req *scheddpb.DatabaseRef) (*scheddpb.DatabaseRuntime, error) {
	d, err := s.databaseScheduler(ctx, callerAPID, callerPgproxy)
	if err != nil {
		return nil, err
	}
	if err := d.Park(ctx, req.GetDatabaseId()); err != nil {
		return nil, s.databaseStatus("park", err)
	}
	vm, err := d.Get(ctx, req.GetDatabaseId())
	if err != nil {
		return nil, s.databaseStatus("park", err)
	}
	return databaseRuntime(vm), nil
}

// TouchDatabase records activity and the egress pgproxyd counted since its
// last touch. The egress lands first: pgproxyd never resends it, and a
// database that stopped running still sent those bytes.
func (s *Server) TouchDatabase(ctx context.Context, req *scheddpb.TouchDatabaseRequest) (*scheddpb.TouchDatabaseResponse, error) {
	d, err := s.databaseScheduler(ctx, callerAPID, callerPgproxy)
	if err != nil {
		return nil, err
	}
	if err := d.RecordEgress(ctx, req.GetDatabaseId(), req.GetEgressBytes()); err != nil {
		return nil, s.databaseStatus("record egress", err)
	}
	if err := d.Touch(ctx, req.GetDatabaseId()); err != nil {
		return nil, s.databaseStatus("touch", err)
	}
	return &scheddpb.TouchDatabaseResponse{}, nil
}

// ResizeDatabase changes a database's shape for the managed-Postgres
// driver; schedd restarts a running database on it.
func (s *Server) ResizeDatabase(ctx context.Context, req *scheddpb.ResizeDatabaseRequest) (*scheddpb.DatabaseRuntime, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	shape := dbsched.Shape{VcpuCount: int(req.GetVcpuCount()), MemMiB: int(req.GetMemMib()), VolumeBytes: req.GetVolumeBytes()}
	if req.Replicated != nil {
		shape.Replicated = req.GetReplicated()
	} else {
		cur, err := d.Get(ctx, req.GetDatabaseId())
		if err != nil {
			return nil, s.databaseStatus("resize", err)
		}
		shape.Replicated = cur.Replicated
	}
	vm, err := d.Resize(ctx, req.GetDatabaseId(), shape)
	if err != nil {
		return nil, s.databaseStatus("resize", err)
	}
	return databaseRuntime(vm), nil
}

// UpgradeDatabase starts, or reports, an in-place major upgrade for the
// managed-Postgres driver.
func (s *Server) UpgradeDatabase(ctx context.Context, req *scheddpb.UpgradeDatabaseRequest) (*scheddpb.DatabaseRuntime, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	var vm dbsched.VM
	if req.GetDatabaseName() == "" {
		vm, err = d.StartUpgrade(ctx, req.GetDatabaseId(), int(req.GetPostgresMajor()), req.GetOperationId())
	} else {
		checked, ok := d.(interface {
			StartUpgradeChecked(context.Context, string, int, string, string) (dbsched.VM, error)
		})
		if !ok {
			return nil, status.Error(codes.Unimplemented, "database extension check is unavailable")
		}
		vm, err = checked.StartUpgradeChecked(ctx, req.GetDatabaseId(), int(req.GetPostgresMajor()), req.GetOperationId(), req.GetDatabaseName())
	}
	if errors.Is(err, dbsched.ErrUpgradeExtensions) {
		return nil, status.Error(codes.FailedPrecondition, pgextension.UpgradeUnavailable)
	}
	if err != nil {
		return nil, s.databaseStatus("upgrade", err)
	}
	return databaseRuntime(vm), nil
}

// DatabaseUsage reports metered consumption for the managed-Postgres
// driver.
func (s *Server) DatabaseUsage(ctx context.Context, req *scheddpb.DatabaseUsageRequest) (*scheddpb.DatabaseUsageResponse, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	if req.GetFrom().CheckValid() != nil || req.GetTo().CheckValid() != nil {
		return nil, status.Error(codes.InvalidArgument, "usage needs a window")
	}
	u, err := d.Usage(ctx, req.GetDatabaseId(), req.GetFrom().AsTime(), req.GetTo().AsTime())
	if err != nil {
		return nil, s.databaseStatus("usage", err)
	}
	return &scheddpb.DatabaseUsageResponse{
		ActiveSeconds: u.ActiveSeconds, ComputeUnitSeconds: u.ComputeUnitSeconds, StorageByteSeconds: u.StorageByteSeconds,
		HistoryByteSeconds: u.HistoryByteSeconds, EgressBytes: u.EgressBytes,
	}, nil
}

// DatabaseAdmin relays a superuser SQL batch. The SQL can carry role
// passwords and is never logged.
func (s *Server) DatabaseAdmin(ctx context.Context, req *scheddpb.DatabaseAdminRequest) (*scheddpb.DatabaseAdminResponse, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	if err := (dbguest.Request{Op: dbguest.OpAdminSQL, SQL: req.GetSql()}).Validate(); err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid admin sql")
	}
	resp, err := d.Admin(ctx, req.GetDatabaseId(), req.GetSql())
	if err != nil {
		return nil, s.databaseStatus("admin", err)
	}
	return &scheddpb.DatabaseAdminResponse{ErrorCode: resp.Error, Sqlstate: resp.SQLState}, nil
}

func (s *Server) DeleteDatabase(ctx context.Context, req *scheddpb.DatabaseRef) (*scheddpb.DeleteDatabaseResponse, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	if err := d.Delete(ctx, req.GetDatabaseId()); err != nil {
		return nil, s.databaseStatus("delete", err)
	}
	return &scheddpb.DeleteDatabaseResponse{}, nil
}

func (s *Server) GetDatabase(ctx context.Context, req *scheddpb.DatabaseRef) (*scheddpb.DatabaseRuntime, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	vm, err := d.Get(ctx, req.GetDatabaseId())
	if err != nil {
		return nil, s.databaseStatus("get", err)
	}
	return databaseRuntime(vm), nil
}

func (s *Server) GetDatabaseReplica(ctx context.Context, req *scheddpb.DatabaseRef) (*scheddpb.DatabaseReplicaStatus, error) {
	d, err := s.databaseScheduler(ctx, callerAPID, callerPgproxy)
	if err != nil {
		return nil, err
	}
	reader, ok := d.(interface {
		ReadReplica(context.Context, string) (dbsched.ReplicaStatus, error)
	})
	if !ok {
		return nil, status.Error(codes.Unimplemented, "database replica routing is disabled")
	}
	replica, err := reader.ReadReplica(ctx, req.GetDatabaseId())
	if err != nil {
		return nil, s.databaseStatus("read replica status", err)
	}
	out := &scheddpb.DatabaseReplicaStatus{
		Available: replica.Available, ReplayLagBytes: replica.ReplayLagBytes,
		StandbyNodeId: replica.StandbyNode, ReplicaVmmdTarget: replica.ReplicaTarget,
	}
	if !replica.ObservedAt.IsZero() {
		out.ObservedAt = timestamppb.New(replica.ObservedAt)
	}
	return out, nil
}

func (s *Server) SetDatabaseAlwaysOn(ctx context.Context, req *scheddpb.SetDatabaseAlwaysOnRequest) (*scheddpb.DatabaseRuntime, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	vm, err := d.SetAlwaysOn(ctx, req.GetDatabaseId(), req.GetAlwaysOn())
	if err != nil {
		return nil, s.databaseStatus("set always-on", err)
	}
	return databaseRuntime(vm), nil
}

// HoldDatabase holds or releases a database for apid's delete grace period
// and compute cap sweep (ADR-1027 amendment 2026-11-10).
func (s *Server) HoldDatabase(ctx context.Context, req *scheddpb.HoldDatabaseRequest) (*scheddpb.DatabaseRuntime, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	vm, err := d.SetHold(ctx, req.GetDatabaseId(), req.GetHeld())
	if err != nil {
		return nil, s.databaseStatus("hold", err)
	}
	return databaseRuntime(vm), nil
}

// SetDatabaseComputeQuota sets a database's monthly compute quota, the
// compute cap's backstop between sweeps.
func (s *Server) SetDatabaseComputeQuota(ctx context.Context, req *scheddpb.SetDatabaseComputeQuotaRequest) (*scheddpb.DatabaseRuntime, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	if req.GetQuotaUnitSeconds() < 0 {
		return nil, status.Error(codes.InvalidArgument, "a compute quota is not negative")
	}
	vm, err := d.SetComputeQuota(ctx, req.GetDatabaseId(), req.GetQuotaUnitSeconds())
	if err != nil {
		return nil, s.databaseStatus("set compute quota", err)
	}
	return databaseRuntime(vm), nil
}

// SetDatabaseIdleTimeout sets how long a scale-to-zero database stays up
// after its last activity (ADR-1027 amendment 2026-12-30).
func (s *Server) SetDatabaseIdleTimeout(ctx context.Context, req *scheddpb.SetDatabaseIdleTimeoutRequest) (*scheddpb.DatabaseRuntime, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	seconds := req.GetIdleTimeoutSeconds()
	if seconds < 0 || seconds > api.ManagedPostgresSuspendTimeoutPolicyMaxSeconds {
		return nil, status.Error(codes.InvalidArgument, "the idle timeout is out of range")
	}
	vm, err := d.SetIdleTimeout(ctx, req.GetDatabaseId(), time.Duration(seconds)*time.Second)
	if err != nil {
		return nil, s.databaseStatus("set idle timeout", err)
	}
	return databaseRuntime(vm), nil
}

// DatabaseComputeRuns reports when a database's VM started and stopped.
func (s *Server) DatabaseComputeRuns(ctx context.Context, req *scheddpb.DatabaseUsageRequest) (*scheddpb.DatabaseComputeRunsResponse, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	if req.GetFrom().CheckValid() != nil || req.GetTo().CheckValid() != nil {
		return nil, status.Error(codes.InvalidArgument, "compute runs need a window")
	}
	runs, err := d.ComputeRuns(ctx, req.GetDatabaseId(), req.GetFrom().AsTime(), req.GetTo().AsTime())
	if err != nil {
		return nil, s.databaseStatus("compute runs", err)
	}
	out := &scheddpb.DatabaseComputeRunsResponse{IdleTimeoutSeconds: int64(runs.IdleTimeout / time.Second)}
	for _, run := range runs.Runs {
		item := &scheddpb.DatabaseComputeRun{StartedAt: timestamppb.New(run.Start), ComputeUnits: run.Units}
		if !run.End.IsZero() {
			item.EndedAt = timestamppb.New(run.End)
		}
		out.Runs = append(out.Runs, item)
	}
	return out, nil
}

// CaptureDatabaseSnapshot holds a database's archive at an instant for
// the managed-Postgres driver's environment clones.
func (s *Server) CaptureDatabaseSnapshot(ctx context.Context, req *scheddpb.CaptureDatabaseSnapshotRequest) (*scheddpb.DatabaseSnapshot, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	if req.GetPointInTime().CheckValid() != nil {
		return nil, status.Error(codes.InvalidArgument, "a snapshot needs a point in time")
	}
	snap, err := d.CaptureSnapshot(ctx, req.GetDatabaseId(), req.GetName(), req.GetPointInTime().AsTime())
	if err != nil {
		return nil, s.databaseStatus("capture snapshot", err)
	}
	return databaseSnapshot(snap), nil
}

func (s *Server) GetDatabaseSnapshot(ctx context.Context, req *scheddpb.DatabaseSnapshotRef) (*scheddpb.DatabaseSnapshot, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	snap, err := d.GetSnapshot(ctx, req.GetDatabaseId(), req.GetName())
	if err != nil {
		return nil, s.databaseStatus("get snapshot", err)
	}
	return databaseSnapshot(snap), nil
}

func (s *Server) DeleteDatabaseSnapshot(ctx context.Context, req *scheddpb.DatabaseSnapshotRef) (*scheddpb.DeleteDatabaseSnapshotResponse, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	if err := d.DeleteSnapshot(ctx, req.GetDatabaseId(), req.GetName()); err != nil {
		return nil, s.databaseStatus("delete snapshot", err)
	}
	return &scheddpb.DeleteDatabaseSnapshotResponse{}, nil
}

func databaseSnapshot(snap dbsched.Snapshot) *scheddpb.DatabaseSnapshot {
	return &scheddpb.DatabaseSnapshot{DatabaseId: snap.DatabaseID, Name: snap.Name,
		PointInTime: timestamppb.New(snap.PointInTime), CreatedAt: timestamppb.New(snap.CreatedAt)}
}

// databaseStatus maps scheduler errors to stable codes and logs the
// unexpected ones; internal detail never reaches the caller.
func (s *Server) databaseStatus(op string, err error) error {
	var code codes.Code
	switch {
	case errors.Is(err, dbsched.ErrHeld):
		return dbrefusal.Status(op, dbrefusal.Held)
	case errors.Is(err, dbsched.ErrComputeQuota):
		return dbrefusal.Status(op, dbrefusal.ComputeQuota)
	case errors.Is(err, dbsched.ErrNotFound):
		code = codes.NotFound
	case errors.Is(err, dbsched.ErrNoCapacity), errors.Is(err, dbsched.ErrBootSlotsBusy):
		code = codes.ResourceExhausted
	case errors.Is(err, dbsched.ErrConflict):
		code = codes.FailedPrecondition
	case errors.Is(err, dbsched.ErrNodeUnavailable), errors.Is(err, dbsched.ErrStorageResizePending):
		code = codes.Unavailable
	case errors.Is(err, dbsched.ErrInvalid):
		code = codes.InvalidArgument
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		code = codes.DeadlineExceeded
	default:
		if s.log != nil {
			s.log.Error("schedd: database rpc failed", "op", op, "err", err)
		}
		return status.Errorf(codes.Internal, "database %s failed", op)
	}
	return status.Errorf(code, "database %s: %v", op, err)
}

// ImportDatabase starts copying another PostgreSQL database into one of
// ours (ADR-1027 migration off Neon). The request carries the source's
// password; it is never logged.
func (s *Server) ImportDatabase(ctx context.Context, req *scheddpb.ImportDatabaseRequest) (*scheddpb.DatabaseImportProgress, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	spec := importSpec(req)
	if err := spec.Validate(); err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid import source")
	}
	progress, err := d.Import(ctx, req.GetDatabaseId(), spec)
	if err != nil {
		return nil, s.databaseStatus("import", err)
	}
	return importProgress(progress), nil
}

func (s *Server) CustomerDatabaseImport(ctx context.Context, req *scheddpb.CustomerDatabaseImportRequest) (*scheddpb.DatabaseImportProgress, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	client, ok := d.(interface {
		CustomerImport(context.Context, string, dbsched.ImportSpec, bool) (dbguest.ImportStatus, error)
	})
	if !ok {
		return nil, status.Error(codes.Unimplemented, "customer import is unavailable")
	}
	source := req.GetSource()
	if source == nil {
		return nil, status.Error(codes.InvalidArgument, "an import source is required")
	}
	spec := importSpec(source)
	if err := spec.Validate(); err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid import source")
	}
	progress, err := client.CustomerImport(ctx, source.GetDatabaseId(), spec, req.GetCheckOnly())
	if errors.Is(err, dbsched.ErrImportUnsupported) {
		return nil, status.Error(codes.Unimplemented, "customer import is unavailable")
	}
	if err != nil {
		return nil, s.databaseStatus("customer import", err)
	}
	return importProgress(progress), nil
}

func (s *Server) CheckDatabaseMigration(ctx context.Context, req *scheddpb.ImportDatabaseRequest) (*vmmdpb.DatabaseMigrationCheck, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	client, ok := d.(interface {
		CheckMigration(context.Context, string, dbsched.ImportSpec) (*vmmdpb.DatabaseMigrationCheck, error)
	})
	if !ok {
		return nil, status.Error(codes.Unimplemented, "migration check is unavailable")
	}
	spec := importSpec(req)
	if err := spec.Validate(); err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid migration source")
	}
	check, err := client.CheckMigration(ctx, req.GetDatabaseId(), spec)
	if errors.Is(err, dbsched.ErrImportUnsupported) {
		return nil, status.Error(codes.Unimplemented, "migration check is unavailable")
	}
	if err != nil {
		return nil, s.databaseStatus("migration check", err)
	}
	return check, nil
}

func importSpec(req *scheddpb.ImportDatabaseRequest) dbsched.ImportSpec {
	return dbsched.ImportSpec{Host: req.GetHost(), Port: int(req.GetPort()), Source: dbguest.ImportSource{
		Database: req.GetSourceDatabase(), User: req.GetUser(), Password: req.GetPassword(),
		TargetDatabase: req.GetTargetDatabase(), Owner: req.GetOwner(), SkipExtensions: req.GetSkipExtensions(),
		OperationID: req.GetOperationId(),
	}}
}

func (s *Server) DatabaseImportStatus(ctx context.Context, req *scheddpb.DatabaseRef) (*scheddpb.DatabaseImportProgress, error) {
	d, err := s.databaseScheduler(ctx, callerAPID)
	if err != nil {
		return nil, err
	}
	progress, err := d.ImportStatus(ctx, req.GetDatabaseId())
	if err != nil {
		return nil, s.databaseStatus("import status", err)
	}
	return importProgress(progress), nil
}

func importProgress(in dbguest.ImportStatus) *scheddpb.DatabaseImportProgress {
	out := &scheddpb.DatabaseImportProgress{State: string(in.State), ErrorCode: in.Error, SourceMajor: int32(in.SourceMajor), OperationId: in.OperationID, //nolint:gosec // a PostgreSQL major
		MissingExtensions: in.MissingExtensions, RequiredVolumeBytes: in.RequiredVolumeBytes,
		IncompatibleExtensions: extensionpb.EncodeInstalled(in.IncompatibleExtensions)}
	if !in.StartedAt.IsZero() {
		out.StartedAt = timestamppb.New(in.StartedAt)
	}
	if !in.FinishedAt.IsZero() {
		out.FinishedAt = timestamppb.New(in.FinishedAt)
	}
	return out
}
