package dbsched

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/dbarchive"
	"github.com/onebox-faas/faas/pkg/dbguest"
	"github.com/onebox-faas/faas/pkg/dbguest/diagnosticspb"
	"github.com/onebox-faas/faas/pkg/dbguest/extensionpb"
	"github.com/onebox-faas/faas/pkg/dbmigration"
	"github.com/onebox-faas/faas/pkg/overlay"
	"github.com/onebox-faas/faas/pkg/wire"
)

// DialFunc opens a gRPC connection to a database node's vmmd.
type DialFunc func(ctx context.Context, target string, tlsCfg *tls.Config) (*grpc.ClientConn, error)

// GRPCVMM drives each database node's vmmd over gRPC. It dials lazily and
// keeps one connection per target.
type GRPCVMM struct {
	tls   *tls.Config
	dial  DialFunc
	mu    sync.Mutex
	conns map[connKey]*grpc.ClientConn
}

// connKey keys a connection by node and target: a connection authenticated
// as one node never serves another that shares its target_url.
type connKey struct{ node, target string }

// NodeCN is the CN a database node's vmmd leaf carries: <id>.faas
// (`gregalectl pki issue-bundle --box-role database --cn <id>`).
func NodeCN(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || strings.HasSuffix(id, ".faas") {
		return id
	}
	return id + ".faas"
}

// NewGRPCVMM dials vmmd through the overlay like schedd's app VM router.
// tlsCfg is schedd's vmmd client mTLS config; nil suits unix sockets.
func NewGRPCVMM(tlsCfg *tls.Config) *GRPCVMM {
	return NewGRPCVMMWithDial(tlsCfg, func(ctx context.Context, target string, tlsCfg *tls.Config) (*grpc.ClientConn, error) {
		return overlay.Dial(ctx, overlay.New(target), tlsCfg, wire.FastReconnect())
	})
}

// NewGRPCVMMWithDial is NewGRPCVMM with an injected dialer.
func NewGRPCVMMWithDial(tlsCfg *tls.Config, dial DialFunc) *GRPCVMM {
	return &GRPCVMM{tls: tlsCfg, dial: dial, conns: map[connKey]*grpc.ClientConn{}}
}

var _ VMM = (*GRPCVMM)(nil)

func (g *GRPCVMM) client(ctx context.Context, node Node) (vmmdpb.VmmdClient, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	key := connKey{node: node.ID, target: node.TargetURL}
	conn, ok := g.conns[key]
	if !ok {
		var err error
		// Only this node's vmmd leaf answers for it: the stored target_url
		// alone does not prove which node is listening (ADR-20261108124106).
		if conn, err = g.dial(ctx, node.TargetURL, wire.ExpectPeerCN(g.tls, NodeCN(node.ID))); err != nil {
			return nil, err
		}
		g.conns[key] = conn
	}
	return vmmdpb.NewVmmdClient(conn), nil
}

// Close releases every connection.
func (g *GRPCVMM) Close() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	for key, conn := range g.conns {
		_ = conn.Close()
		delete(g.conns, key)
	}
	return nil
}

// tolerate turns the given codes into success, so a retried step converges.
func tolerate(err error, ok ...codes.Code) error {
	code := status.Code(err)
	for _, c := range ok {
		if code == c {
			return nil
		}
	}
	return err
}

func (g *GRPCVMM) CreateVolume(ctx context.Context, node Node, id string, sizeBytes int64) error {
	c, err := g.client(ctx, node)
	if err != nil {
		return err
	}
	_, err = c.CreateDatabaseVolume(ctx, &vmmdpb.CreateDatabaseVolumeRequest{DatabaseId: id, SizeBytes: sizeBytes})
	return tolerate(err, codes.AlreadyExists)
}

func (g *GRPCVMM) DeleteVolume(ctx context.Context, node Node, id string) error {
	c, err := g.client(ctx, node)
	if err != nil {
		return err
	}
	// Deleting a database deletes its archive with the volume.
	_, err = c.DeleteDatabaseVolume(ctx, &vmmdpb.DeleteDatabaseVolumeRequest{DatabaseId: id, Archive: true})
	return err
}

// DropArchive deletes only the database's archive, through node's
// dbbackupd.
func (g *GRPCVMM) DropArchive(ctx context.Context, node Node, id string) error {
	c, err := g.client(ctx, node)
	if err != nil {
		return err
	}
	_, err = c.DeleteDatabaseVolume(ctx, &vmmdpb.DeleteDatabaseVolumeRequest{DatabaseId: id, Archive: true, ArchiveOnly: true})
	return err
}

// PruneArchive prunes a database's bucket archive through node's
// dbbackupd.
func (g *GRPCVMM) PruneArchive(ctx context.Context, node Node, id string, windowSeconds int64) error {
	c, err := g.client(ctx, node)
	if err != nil {
		return err
	}
	_, err = c.PruneDatabaseArchive(ctx, &vmmdpb.PruneDatabaseArchiveRequest{DatabaseId: id, RestoreWindowSeconds: windowSeconds})
	return err
}

// PutHold places a hold on a database's archive through node's dbbackupd.
func (g *GRPCVMM) PutHold(ctx context.Context, node Node, id, name string, point time.Time) (ArchiveHold, error) {
	return g.hold(ctx, node, &vmmdpb.DatabaseArchiveHoldRequest{DatabaseId: id, Name: name,
		Action: vmmdpb.DatabaseArchiveHoldAction_DATABASE_ARCHIVE_HOLD_ACTION_PUT, PointInTime: timestamppb.New(point)})
}

// GetHold reads a hold on a database's archive through node's dbbackupd.
func (g *GRPCVMM) GetHold(ctx context.Context, node Node, id, name string) (ArchiveHold, error) {
	return g.hold(ctx, node, &vmmdpb.DatabaseArchiveHoldRequest{DatabaseId: id, Name: name,
		Action: vmmdpb.DatabaseArchiveHoldAction_DATABASE_ARCHIVE_HOLD_ACTION_GET})
}

// DeleteHold removes a hold on a database's archive through node's
// dbbackupd.
func (g *GRPCVMM) DeleteHold(ctx context.Context, node Node, id, name string) error {
	_, err := g.hold(ctx, node, &vmmdpb.DatabaseArchiveHoldRequest{DatabaseId: id, Name: name,
		Action: vmmdpb.DatabaseArchiveHoldAction_DATABASE_ARCHIVE_HOLD_ACTION_DELETE})
	return err
}

func (g *GRPCVMM) hold(ctx context.Context, node Node, req *vmmdpb.DatabaseArchiveHoldRequest) (ArchiveHold, error) {
	c, err := g.client(ctx, node)
	if err != nil {
		return ArchiveHold{}, err
	}
	resp, err := c.DatabaseArchiveHold(ctx, req)
	switch status.Code(err) {
	case codes.OK:
	case codes.NotFound:
		return ArchiveHold{}, fmt.Errorf("%w: %w", ErrNotFound, err)
	case codes.AlreadyExists:
		return ArchiveHold{}, fmt.Errorf("%w: %w", ErrConflict, err)
	default:
		return ArchiveHold{}, err
	}
	if req.GetAction() == vmmdpb.DatabaseArchiveHoldAction_DATABASE_ARCHIVE_HOLD_ACTION_DELETE {
		return ArchiveHold{}, nil
	}
	if resp.GetPointInTime() == nil || resp.GetCreatedAt() == nil {
		return ArchiveHold{}, errors.New("dbsched: hold response without its times")
	}
	return ArchiveHold{PointInTime: resp.GetPointInTime().AsTime(), CreatedAt: resp.GetCreatedAt().AsTime()}, nil
}

// ArchiveBytes sizes the databases' archives on node.
func (g *GRPCVMM) ArchiveBytes(ctx context.Context, node Node, ids []string) (map[string]int64, error) {
	c, err := g.client(ctx, node)
	if err != nil {
		return nil, err
	}
	resp, err := c.DatabaseArchiveBytes(ctx, &vmmdpb.DatabaseArchiveBytesRequest{DatabaseIds: ids})
	if err != nil {
		return nil, err
	}
	return resp.GetBytes(), nil
}

// GrowVolume enlarges a stopped database's volume on node.
func (g *GRPCVMM) GrowVolume(ctx context.Context, node Node, id string, sizeBytes int64) error {
	c, err := g.client(ctx, node)
	if err != nil {
		return err
	}
	_, err = c.GrowDatabaseVolume(ctx, &vmmdpb.GrowDatabaseVolumeRequest{DatabaseId: id, SizeBytes: sizeBytes})
	return err
}

// ListVolumes reports node's database volumes.
func (g *GRPCVMM) ListVolumes(ctx context.Context, node Node) ([]NodeVolume, error) {
	c, err := g.client(ctx, node)
	if err != nil {
		return nil, err
	}
	resp, err := c.ListDatabaseVolumes(ctx, &vmmdpb.ListDatabaseVolumesRequest{})
	if err != nil {
		return nil, err
	}
	out := make([]NodeVolume, 0, len(resp.GetVolumes()))
	for _, v := range resp.GetVolumes() {
		out = append(out, NodeVolume{DatabaseID: v.GetDatabaseId(), Running: v.GetRunning()})
	}
	return out, nil
}

// Start boots the VM; a VM that is already running counts as started.
func (g *GRPCVMM) Start(ctx context.Context, node Node, vm VM) error {
	c, err := g.client(ctx, node)
	if err != nil {
		return err
	}
	req := &vmmdpb.StartDatabaseRequest{
		DatabaseId: vm.DatabaseID, PostgresMajor: int32(vm.Major), VcpuCount: int32(vm.VcpuCount), MemSizeMib: int32(vm.MemMiB),
		RestoreWindowSeconds: vm.RestoreWindowSeconds, QueryInsights: vm.QueryInsights,
	}
	// Only the first boot of a restored database recovers; once
	// bootstrapped it boots from its own volume.
	if vm.RestoreSource != "" && !vm.Bootstrapped {
		req.RestoreSource, req.RestoreTarget = vm.RestoreSource, timestamppb.New(vm.RestoreTarget)
		req.RestoreUntilEnd, req.RestoreTimeline = vm.RestoreUntilEnd, vm.RestoreTimeline
		if vm.RestoreFromRecovery {
			req.RestoreSource = dbarchive.RecoverySource(vm.RestoreSource)
		}
	}
	req.Promote = vm.PromotePending
	req.UpgradeFromMajor = int32(vm.UpgradeFrom) //nolint:gosec // majors are 14-18
	_, err = c.StartDatabase(ctx, req)
	return tolerate(err, codes.FailedPrecondition)
}

// StartStandby boots the database's standby on node. Unlike Start it
// tolerates nothing: a standby left running is stopped first.
func (g *GRPCVMM) StartStandby(ctx context.Context, node, primary Node, vm VM) error {
	c, err := g.client(ctx, node)
	if err != nil {
		return err
	}
	_, err = c.StartDatabase(ctx, &vmmdpb.StartDatabaseRequest{
		DatabaseId: vm.DatabaseID, PostgresMajor: int32(vm.Major), VcpuCount: int32(vm.VcpuCount), MemSizeMib: int32(vm.MemMiB),
		RestoreWindowSeconds: vm.RestoreWindowSeconds, PrimaryNode: primary.ID, PrimaryTarget: primary.TargetURL,
	})
	return err
}

// Replication sets and reports a running primary's replication.
func (g *GRPCVMM) Replication(ctx context.Context, node Node, id string, mode dbguest.ReplicationMode, standbyNode string) (dbguest.ReplicationStatus, error) {
	c, err := g.client(ctx, node)
	if err != nil {
		return dbguest.ReplicationStatus{}, err
	}
	resp, err := c.DatabaseControl(ctx, &vmmdpb.DatabaseControlRequest{DatabaseId: id, Op: string(dbguest.OpReplication), Replication: string(mode), StandbyNode: standbyNode})
	if status.Code(err) == codes.FailedPrecondition {
		return dbguest.ReplicationStatus{}, fmt.Errorf("%w: %w", ErrVMNotRunning, err)
	}
	if err != nil {
		return dbguest.ReplicationStatus{}, err
	}
	if resp.GetErrorCode() != "" {
		return dbguest.ReplicationStatus{}, fmt.Errorf("guest error %s", resp.GetErrorCode())
	}
	r := resp.GetReplication()
	if r == nil {
		return dbguest.ReplicationStatus{}, nil
	}
	return dbguest.ReplicationStatus{Mode: dbguest.ReplicationMode(r.GetMode()), Streaming: r.GetStreaming(), Synchronous: r.GetSynchronous(), LagBytes: r.GetLagBytes(), ReplayLagBytes: r.ReplayLagBytes}, nil
}

// Stop parks the VM; a VM that is not running counts as stopped.
func (g *GRPCVMM) Stop(ctx context.Context, node Node, id string) error {
	c, err := g.client(ctx, node)
	if err != nil {
		return err
	}
	_, err = c.StopDatabase(ctx, &vmmdpb.StopDatabaseRequest{DatabaseId: id})
	return tolerate(err, codes.FailedPrecondition)
}

func (g *GRPCVMM) Control(ctx context.Context, node Node, id string, req dbguest.Request) (dbguest.Response, error) {
	c, err := g.client(ctx, node)
	if err != nil {
		return dbguest.Response{}, err
	}
	in := &vmmdpb.DatabaseControlRequest{DatabaseId: id, Op: string(req.Op), Sql: req.SQL, Drill: req.Drill, DiagnosticDatabase: req.DiagnosticDatabase, EnableExtension: req.EnableExtension, TableHealthOptions: diagnosticspb.EncodeTableHealthOptions(req.TableHealthOptions),
		AutovacuumProfile: string(req.AutovacuumProfile), AutovacuumRevision: req.AutovacuumRevision, SessionPid: req.SessionPID}
	if !req.After.IsZero() {
		in.After = timestamppb.New(req.After)
	}
	resp, err := c.DatabaseControl(ctx, in)
	if status.Code(err) == codes.FailedPrecondition {
		return dbguest.Response{}, fmt.Errorf("%w: %w", ErrVMNotRunning, err)
	}
	if err != nil {
		return dbguest.Response{}, err
	}
	out := dbguest.Response{State: dbguest.State(resp.GetState()), Major: int(resp.GetPostgresMajor()), Error: resp.GetErrorCode(), SQLState: resp.GetSqlstate(), Backup: resp.GetBackup(), MigrationRunning: resp.GetMigrationRunning(),
		Stale: resp.GetStale(), RunningImage: resp.GetRunningImage(), DesiredImage: resp.GetDesiredImage(), Activity: diagnosticspb.Decode(resp.GetActivity()),
		TableHealth: diagnosticspb.DecodeTableHealth(resp.GetTableHealth()), Autovacuum: diagnosticspb.DecodeAutovacuum(resp.GetAutovacuum()), Sessions: diagnosticspb.DecodeSessions(resp.GetSessions()),
		QueryInsightsSupported: resp.GetQueryInsightsSupported(), QueryInsightsConfigured: resp.GetQueryInsightsConfigured(), QuerySample: diagnosticspb.DecodeQuerySample(resp.GetQuerySample()),
		Extensions: extensionpb.Decode(resp.GetExtensions())}
	out.RestoreTimeline = resp.GetRestoreTimeline()
	if resp.GetRecoveredTo() != nil {
		out.RecoveredTo = resp.GetRecoveredTo().AsTime()
	}
	if resp.GetMarkedAt() != nil {
		out.MarkedAt = resp.GetMarkedAt().AsTime()
	}
	if resp.GetImport() != nil {
		status := importStatus(resp.GetImport())
		out.Import = &status
	}
	if st := resp.GetStorage(); st != nil {
		out.Storage = &dbguest.StorageStatus{TotalBytes: st.GetTotalBytes(), FreeBytes: st.GetFreeBytes(), ReadOnly: st.GetReadOnly(), Low: st.GetLow()}
	}
	return out, nil
}

// Import starts the database's import through its node's vmmd, which keeps
// the endpoint and forwards the login to the guest.
func (g *GRPCVMM) Import(ctx context.Context, node Node, id string, spec ImportSpec) (dbguest.ImportStatus, error) {
	return g.controlImport(ctx, node, id, spec, dbguest.OpImport)
}

func (g *GRPCVMM) CustomerImport(ctx context.Context, node Node, id string, spec ImportSpec, checkOnly bool) (dbguest.ImportStatus, error) {
	op := dbguest.OpCustomerImport
	if checkOnly {
		op = dbguest.OpImportCheck
	}
	return g.controlImport(ctx, node, id, spec, op)
}

func (g *GRPCVMM) controlImport(ctx context.Context, node Node, id string, spec ImportSpec, op dbguest.Op) (dbguest.ImportStatus, error) {
	resp, err := g.sourceControl(ctx, node, id, spec, op)
	return importStatus(resp.GetImport()), err
}

func (g *GRPCVMM) CheckMigration(ctx context.Context, node Node, id string, spec ImportSpec) (*vmmdpb.DatabaseMigrationCheck, error) {
	resp, err := g.sourceControl(ctx, node, id, spec, dbguest.OpMigrationCheck)
	if err != nil {
		return nil, err
	}
	if resp.GetMigration() == nil {
		return nil, ErrImportUnsupported
	}
	return resp.GetMigration(), nil
}

func (g *GRPCVMM) LiveMigration(ctx context.Context, node Node, id string, spec ImportSpec, stop bool) (*vmmdpb.DatabaseMigrationProgress, error) {
	op := dbguest.OpMigrationStart
	if stop {
		op = dbguest.OpMigrationStop
	}
	return g.controlLiveMigration(ctx, node, id, spec, op)
}

func (g *GRPCVMM) PrepareMigration(ctx context.Context, node Node, id string, spec ImportSpec) (*vmmdpb.DatabaseMigrationProgress, error) {
	return g.controlLiveMigration(ctx, node, id, spec, dbguest.OpMigrationPrepare)
}

func (g *GRPCVMM) controlLiveMigration(ctx context.Context, node Node, id string, spec ImportSpec, op dbguest.Op) (*vmmdpb.DatabaseMigrationProgress, error) {
	resp, err := g.sourceControl(ctx, node, id, spec, op)
	if err != nil {
		return nil, err
	}
	if resp.GetMigrationProgress() == nil {
		return nil, ErrImportUnsupported
	}
	return resp.GetMigrationProgress(), nil
}

func (g *GRPCVMM) VerifyMigration(ctx context.Context, node Node, id string, spec ImportSpec, verification string) (*vmmdpb.DatabaseMigrationProgress, error) {
	resp, err := g.sourceControlRequest(ctx, node, id, spec, dbguest.Request{
		Op: dbguest.OpMigrationVerify, VerificationID: verification, SourceWritesPaused: true,
	})
	if err != nil {
		return nil, err
	}
	if resp.GetMigrationProgress().GetVerification() == nil {
		return nil, ErrImportUnsupported
	}
	return resp.GetMigrationProgress(), nil
}

func (g *GRPCVMM) ControlMigrationActivation(ctx context.Context, node Node, id string, op dbguest.Op, a dbmigration.Activation) error {
	c, err := g.client(ctx, node)
	if err != nil {
		return err
	}
	resp, err := c.DatabaseControl(ctx, &vmmdpb.DatabaseControlRequest{DatabaseId: id, Op: string(op),
		Activation: &vmmdpb.DatabaseMigrationActivation{SwitchId: a.SwitchID, OperationId: a.OperationID,
			SourcePin: a.SourcePin, SourceDatabase: a.SourceDatabase, Roles: a.Roles},
	})
	if status.Code(err) == codes.Unimplemented || status.Code(err) == codes.InvalidArgument || resp.GetErrorCode() == dbguest.ErrCodeInvalidRequest {
		return ErrImportUnsupported
	}
	if err != nil {
		return err
	}
	switch resp.GetErrorCode() {
	case "":
		return nil
	case dbguest.ErrCodeImportOperationMismatch:
		return ErrConflict
	default:
		return ErrNodeUnavailable
	}
}

func (g *GRPCVMM) MigrationStatus(ctx context.Context, node Node, id string) (*vmmdpb.DatabaseMigrationProgress, error) {
	c, err := g.client(ctx, node)
	if err != nil {
		return nil, err
	}
	resp, err := c.DatabaseControl(ctx, &vmmdpb.DatabaseControlRequest{DatabaseId: id, Op: string(dbguest.OpMigrationStatus)})
	switch status.Code(err) {
	case codes.InvalidArgument, codes.Unimplemented:
		return nil, ErrImportUnsupported
	case codes.FailedPrecondition:
		return nil, ErrVMNotRunning
	}
	if err != nil {
		return nil, err
	}
	if resp.GetErrorCode() == dbguest.ErrCodeNotReady {
		return nil, ErrNodeUnavailable
	}
	if resp.GetMigrationProgress() == nil {
		return nil, ErrImportUnsupported
	}
	return resp.GetMigrationProgress(), nil
}

func (g *GRPCVMM) sourceControl(ctx context.Context, node Node, id string, spec ImportSpec, op dbguest.Op) (*vmmdpb.DatabaseControlResponse, error) {
	return g.sourceControlRequest(ctx, node, id, spec, dbguest.Request{Op: op})
}

func (g *GRPCVMM) sourceControlRequest(ctx context.Context, node Node, id string, spec ImportSpec, request dbguest.Request) (*vmmdpb.DatabaseControlResponse, error) {
	op := request.Op
	c, err := g.client(ctx, node)
	if err != nil {
		return nil, err
	}
	src := spec.Source
	resp, err := c.DatabaseControl(ctx, &vmmdpb.DatabaseControlRequest{DatabaseId: id, Op: string(op),
		VerificationId: request.VerificationID, SourceWritesPaused: request.SourceWritesPaused,
		Import: &vmmdpb.DatabaseImport{
			Host: spec.Host, Port: int32(spec.Port), Database: src.Database, User: src.User, Password: src.Password, //nolint:gosec // port validated
			TargetDatabase: src.TargetDatabase, Owner: src.Owner, SkipExtensions: src.SkipExtensions, OperationId: src.OperationID,
		}})
	if op != dbguest.OpImport && (status.Code(err) == codes.InvalidArgument || status.Code(err) == codes.Unimplemented ||
		resp.GetErrorCode() == dbguest.ErrCodeInvalidRequest) {
		return nil, ErrImportUnsupported
	}
	if status.Code(err) == codes.Aborted {
		return nil, ErrConflict
	}
	if status.Code(err) == codes.FailedPrecondition {
		return nil, fmt.Errorf("%w: %w", ErrVMNotRunning, err)
	}
	if err != nil {
		return nil, err
	}
	if resp.GetErrorCode() == dbguest.ErrCodeImportOperationMismatch {
		if op.IsMigrationMutation() {
			return resp, fmt.Errorf("%w: the migration operation or source does not match the target binding", ErrConflict)
		}
		return resp, fmt.Errorf("%w: another import is running or done in this database", ErrConflict)
	}
	if op.IsMigrationMutation() &&
		(resp.GetErrorCode() == dbguest.ErrCodeSourceDown || resp.GetErrorCode() == dbguest.ErrCodeNotReady) {
		return nil, ErrNodeUnavailable
	}
	if resp.GetErrorCode() != "" {
		return nil, fmt.Errorf("guest error %s", resp.GetErrorCode())
	}
	return resp, nil
}

func importStatus(in *vmmdpb.DatabaseImportStatus) dbguest.ImportStatus {
	if in == nil {
		return noImport
	}
	out := dbguest.ImportStatus{State: dbguest.ImportState(in.GetState()), Error: in.GetErrorCode(), SourceMajor: int(in.GetSourceMajor()), OperationID: in.GetOperationId(),
		MissingExtensions: dbguest.ReportableExtensions(in.GetMissingExtensions()), RequiredVolumeBytes: max(in.GetRequiredVolumeBytes(), 0),
		IncompatibleExtensions: extensionpb.DecodeInstalled(in.GetIncompatibleExtensions())}
	if in.GetStartedAt() != nil {
		out.StartedAt = in.GetStartedAt().AsTime()
	}
	if in.GetFinishedAt() != nil {
		out.FinishedAt = in.GetFinishedAt().AsTime()
	}
	return out
}

// CopyVolume relays one node's volume export into another's import. The
// importer checks the transfer digest, so a stream cut short or garbled
// installs nothing.
func (g *GRPCVMM) CopyVolume(ctx context.Context, from, to Node, id string) error {
	src, err := g.client(ctx, from)
	if err != nil {
		return err
	}
	dst, err := g.client(ctx, to)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	out, err := src.ExportDatabaseVolume(ctx, &vmmdpb.ExportDatabaseVolumeRequest{DatabaseId: id})
	if err != nil {
		return fmt.Errorf("export from %s: %w", from.ID, err)
	}
	in, err := dst.ImportDatabaseVolume(ctx)
	if err != nil {
		return fmt.Errorf("import on %s: %w", to.ID, err)
	}
	for {
		chunk, err := out.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("export from %s: %w", from.ID, err)
		}
		if err := in.Send(chunk); err != nil {
			// The importer ended the stream; CloseAndRecv says why.
			break
		}
	}
	if _, err := in.CloseAndRecv(); err != nil {
		return fmt.Errorf("import on %s: %w", to.ID, err)
	}
	return nil
}

// SyncArchive ships node's copy of the database's archive to the bucket.
func (g *GRPCVMM) SyncArchive(ctx context.Context, node Node, id string) error {
	c, err := g.client(ctx, node)
	if err != nil {
		return err
	}
	_, err = c.SyncDatabaseArchive(ctx, &vmmdpb.SyncDatabaseArchiveRequest{DatabaseId: id})
	return err
}

// DiscardVolume deletes only the volume; the archive is untouched.
func (g *GRPCVMM) DiscardVolume(ctx context.Context, node Node, id string) error {
	c, err := g.client(ctx, node)
	if err != nil {
		return err
	}
	_, err = c.DeleteDatabaseVolume(ctx, &vmmdpb.DeleteDatabaseVolumeRequest{DatabaseId: id})
	return err
}

// ReleaseVolume deletes a moved database's old volume and releases node's
// copy of its archive to the bucket.
func (g *GRPCVMM) ReleaseVolume(ctx context.Context, node Node, id string) error {
	c, err := g.client(ctx, node)
	if err != nil {
		return err
	}
	_, err = c.DeleteDatabaseVolume(ctx, &vmmdpb.DeleteDatabaseVolumeRequest{DatabaseId: id, ReleaseArchive: true})
	return err
}
