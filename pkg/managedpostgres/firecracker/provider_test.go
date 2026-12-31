// adr: 1027
package firecracker

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/pgscram"
)

const testDatabaseID = "0b7d3c5e-8f43-4c7a-9d0e-5a1f2b3c4d5e"

// fakeScheduler is schedd's database scheduler: one VM per id.
type fakeScheduler struct {
	mu            sync.Mutex
	vms           map[string]*scheddpb.DatabaseRuntime
	provision     []*scheddpb.ProvisionDatabaseRequest
	restores      []*scheddpb.RestoreDatabaseRequest
	resizes       []*scheddpb.ResizeDatabaseRequest
	resizePending bool
	// runs answers DatabaseComputeRuns; idleErr fails it and
	// SetDatabaseIdleTimeout.
	runs    *scheddpb.DatabaseComputeRunsResponse
	idleErr error
	// usage answers DatabaseUsage (nil: NotFound); usageReq is the last ask.
	usage    *scheddpb.DatabaseUsageResponse
	usageReq *scheddpb.DatabaseUsageRequest
	admin    []string
	// adminRun, when set, executes admin batches (the pg test runs them
	// through psql); otherwise they succeed.
	adminRun     func(sql string) (*scheddpb.DatabaseAdminResponse, error)
	provisionErr error
	deleteErr    error
	failVM       bool
	// bootstrapping places new databases provisioning, as schedd does
	// before bootstrapping them in the background; otherwise they are
	// parked at once (a retry after schedd finished).
	bootstrapping bool
	// imports are the import requests; importState is what they report.
	imports       []*scheddpb.ImportDatabaseRequest
	importState   string
	importMissing []string
	// importRequired is the volume size a target_too_small status reports.
	importRequired int64
	// snapshots are held snapshots by database/name.
	snapshots map[string]*scheddpb.DatabaseSnapshot
	// upgrades are the upgrade requests. A running upgrade ends when asked
	// again, in upgradeOutcome (empty: ok), unless upgradeHeld keeps it
	// running.
	upgrades       []*scheddpb.UpgradeDatabaseRequest
	upgradeOutcome string
	upgradeHeld    bool
	// wakes counts WakeDatabase calls, which wakeErr fails.
	wakes   int
	wakeErr error
}

func (f *fakeScheduler) WakeDatabase(_ context.Context, in *scheddpb.DatabaseRef, _ ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.wakes++
	rt, ok := f.vms[in.GetDatabaseId()]
	switch {
	case !ok:
		return nil, status.Error(codes.NotFound, "dbsched: database not found")
	case f.wakeErr != nil:
		return nil, f.wakeErr
	}
	rt.State = "running"
	return rt, nil
}

// UpgradeDatabase models schedd's: a new operation starts an upgrade, the
// same one reports it, ending it in upgradeOutcome.
func (f *fakeScheduler) UpgradeDatabase(_ context.Context, in *scheddpb.UpgradeDatabaseRequest, _ ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.upgrades = append(f.upgrades, in)
	rt, ok := f.vms[in.GetDatabaseId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "dbsched: database not found")
	}
	up := rt.GetUpgrade()
	switch {
	case up.GetOperationId() == in.GetOperationId() && up.GetState() == "running" && !f.upgradeHeld:
		up.State, rt.State = cmp.Or(f.upgradeOutcome, "ok"), "parked"
		switch up.State {
		case "ok":
			rt.PostgresMajor = up.GetToMajor()
		case "failed":
			rt.State = "failed"
		}
	case up.GetOperationId() == in.GetOperationId():
	case rt.GetState() == "upgrading":
		return nil, status.Error(codes.FailedPrecondition, "dbsched: database is in another state")
	case in.GetPostgresMajor() <= rt.GetPostgresMajor():
		return nil, status.Error(codes.InvalidArgument, "dbsched: invalid request")
	default:
		rt.State = "upgrading"
		rt.Upgrade = &scheddpb.DatabaseUpgrade{OperationId: in.GetOperationId(), FromMajor: rt.GetPostgresMajor(), ToMajor: in.GetPostgresMajor(), State: "running"}
	}
	return rt, nil
}

func (f *fakeScheduler) ImportDatabase(_ context.Context, in *scheddpb.ImportDatabaseRequest, _ ...grpc.CallOption) (*scheddpb.DatabaseImportProgress, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.vms[in.GetDatabaseId()]; !ok {
		return nil, status.Error(codes.NotFound, "no database")
	}
	f.imports = append(f.imports, in)
	f.importState = "running"
	return &scheddpb.DatabaseImportProgress{State: f.importState}, nil
}

func (f *fakeScheduler) DatabaseImportStatus(_ context.Context, in *scheddpb.DatabaseRef, _ ...grpc.CallOption) (*scheddpb.DatabaseImportProgress, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.vms[in.GetDatabaseId()]; !ok {
		return nil, status.Error(codes.NotFound, "no database")
	}
	return &scheddpb.DatabaseImportProgress{State: f.importState, SourceMajor: 16, MissingExtensions: f.importMissing, RequiredVolumeBytes: f.importRequired}, nil
}

func newFakeScheduler() *fakeScheduler {
	return &fakeScheduler{vms: map[string]*scheddpb.DatabaseRuntime{}}
}

func (f *fakeScheduler) ProvisionDatabase(_ context.Context, in *scheddpb.ProvisionDatabaseRequest, _ ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.provision = append(f.provision, in)
	if f.provisionErr != nil {
		return nil, f.provisionErr
	}
	state := "parked"
	switch {
	case f.failVM:
		state = "failed"
	case f.bootstrapping:
		state = "provisioning"
	}
	rt := &scheddpb.DatabaseRuntime{DatabaseId: in.GetDatabaseId(), State: state, PostgresMajor: in.GetPostgresMajor(),
		VcpuCount: in.GetVcpuCount(), MemMib: in.GetMemMib(), VolumeBytes: in.GetVolumeBytes(), AlwaysOn: in.GetAlwaysOn(),
		RestoreWindowSeconds: in.GetRestoreWindowSeconds(), Replicated: in.GetReplicated()}
	f.vms[in.GetDatabaseId()] = rt
	if f.usage == nil {
		f.usage = &scheddpb.DatabaseUsageResponse{} // the ledger opens at placement
	}
	return rt, nil
}

// ResizeDatabase applies the shape at once, unless resizePending holds it
// pending (a resize schedd has recorded but not finished).
func (f *fakeScheduler) ResizeDatabase(_ context.Context, in *scheddpb.ResizeDatabaseRequest, _ ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resizes = append(f.resizes, in)
	rt, ok := f.vms[in.GetDatabaseId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "dbsched: database not found")
	}
	if in.GetVolumeBytes() < rt.GetVolumeBytes() {
		return nil, status.Error(codes.InvalidArgument, "dbsched: a volume cannot shrink")
	}
	rt.VcpuCount, rt.MemMib, rt.VolumeBytes, rt.ResizePending = in.GetVcpuCount(), in.GetMemMib(), in.GetVolumeBytes(), f.resizePending
	if in.Replicated != nil {
		rt.Replicated = in.GetReplicated()
	}
	return rt, nil
}

func (f *fakeScheduler) DatabaseUsage(_ context.Context, in *scheddpb.DatabaseUsageRequest, _ ...grpc.CallOption) (*scheddpb.DatabaseUsageResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.usageReq = in
	if f.usage == nil {
		return nil, status.Error(codes.NotFound, "dbsched: database not found")
	}
	return f.usage, nil
}

// RestoreDatabase places the restore provisioning, as schedd does before
// restoring it in the background.
func (f *fakeScheduler) RestoreDatabase(_ context.Context, in *scheddpb.RestoreDatabaseRequest, _ ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restores = append(f.restores, in)
	if _, ok := f.vms[in.GetSourceDatabaseId()]; !ok {
		return nil, status.Error(codes.NotFound, "dbsched: database not found")
	}
	d := in.GetDatabase()
	if rt, ok := f.vms[d.GetDatabaseId()]; ok {
		return rt, nil
	}
	if name := in.GetSnapshot(); name != "" {
		snap, ok := f.snapshots[in.GetSourceDatabaseId()+"/"+name]
		if !ok {
			return nil, status.Error(codes.NotFound, "dbsched: no such snapshot")
		}
		if !snap.GetPointInTime().AsTime().Equal(in.GetPointInTime().AsTime()) {
			return nil, status.Error(codes.FailedPrecondition, "dbsched: snapshot holds another point")
		}
	}
	rt := &scheddpb.DatabaseRuntime{DatabaseId: d.GetDatabaseId(), State: "provisioning", PostgresMajor: d.GetPostgresMajor(),
		VcpuCount: d.GetVcpuCount(), MemMib: d.GetMemMib(), VolumeBytes: d.GetVolumeBytes(), AlwaysOn: d.GetAlwaysOn(),
		RestoreWindowSeconds: d.GetRestoreWindowSeconds(), RestoreSourceId: in.GetSourceDatabaseId(), RestoreTarget: in.GetPointInTime(),
		CreatedAt: timestamppb.New(time.Now().Truncate(time.Microsecond))}
	f.vms[d.GetDatabaseId()] = rt
	return rt, nil
}

func (f *fakeScheduler) GetDatabase(_ context.Context, in *scheddpb.DatabaseRef, _ ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rt, ok := f.vms[in.GetDatabaseId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "dbsched: database not found")
	}
	return rt, nil
}

func (f *fakeScheduler) DatabaseAdmin(_ context.Context, in *scheddpb.DatabaseAdminRequest, _ ...grpc.CallOption) (*scheddpb.DatabaseAdminResponse, error) {
	f.mu.Lock()
	_, ok := f.vms[in.GetDatabaseId()]
	f.admin = append(f.admin, in.GetSql())
	run := f.adminRun
	f.mu.Unlock()
	if !ok {
		return nil, status.Error(codes.NotFound, "dbsched: database not found")
	}
	if run != nil {
		return run(in.GetSql())
	}
	return &scheddpb.DatabaseAdminResponse{}, nil
}

func (f *fakeScheduler) DeleteDatabase(_ context.Context, in *scheddpb.DatabaseRef, _ ...grpc.CallOption) (*scheddpb.DeleteDatabaseResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleteErr != nil {
		return nil, f.deleteErr
	}
	if _, ok := f.vms[in.GetDatabaseId()]; !ok {
		return nil, status.Error(codes.NotFound, "dbsched: database not found")
	}
	delete(f.vms, in.GetDatabaseId())
	return &scheddpb.DeleteDatabaseResponse{}, nil
}

func (f *fakeScheduler) HoldDatabase(_ context.Context, in *scheddpb.HoldDatabaseRequest, _ ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rt, ok := f.vms[in.GetDatabaseId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "dbsched: database not found")
	}
	rt.Held = in.GetHeld()
	if rt.Held && rt.State == "running" {
		rt.State = "parked"
	}
	return rt, nil
}

// held reports a hold; pgproxyd refuses such a database's connections.
func (f *fakeScheduler) held(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.vms[id].GetHeld()
}

func (f *fakeScheduler) SetDatabaseComputeQuota(_ context.Context, in *scheddpb.SetDatabaseComputeQuotaRequest, _ ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rt, ok := f.vms[in.GetDatabaseId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "dbsched: database not found")
	}
	rt.ComputeQuotaUnitSeconds = in.GetQuotaUnitSeconds()
	return rt, nil
}

func (f *fakeScheduler) SetDatabaseIdleTimeout(_ context.Context, in *scheddpb.SetDatabaseIdleTimeoutRequest, _ ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.idleErr != nil {
		return nil, f.idleErr
	}
	rt, ok := f.vms[in.GetDatabaseId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "dbsched: database not found")
	}
	rt.IdleTimeoutSeconds = in.GetIdleTimeoutSeconds()
	return rt, nil
}

func (f *fakeScheduler) DatabaseComputeRuns(context.Context, *scheddpb.DatabaseUsageRequest, ...grpc.CallOption) (*scheddpb.DatabaseComputeRunsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runs, f.idleErr
}

func (f *fakeScheduler) SetDatabaseAlwaysOn(_ context.Context, in *scheddpb.SetDatabaseAlwaysOnRequest, _ ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rt, ok := f.vms[in.GetDatabaseId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "dbsched: database not found")
	}
	rt.AlwaysOn = in.GetAlwaysOn()
	return rt, nil
}

func (f *fakeScheduler) ParkDatabase(_ context.Context, in *scheddpb.DatabaseRef, _ ...grpc.CallOption) (*scheddpb.DatabaseRuntime, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rt, ok := f.vms[in.GetDatabaseId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "dbsched: database not found")
	}
	rt.State = "parked"
	return rt, nil
}

// setState stands in for schedd moving a database (pgproxyd waking it).
func (f *fakeScheduler) setState(id, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if rt, ok := f.vms[id]; ok {
		rt.State = state
	}
}

func (f *fakeScheduler) lastAdmin() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.admin) == 0 {
		return ""
	}
	return f.admin[len(f.admin)-1]
}

// fakeVerifiers is the verifier table pgproxyd reads.
type fakeVerifiers struct {
	mu   sync.Mutex
	byID map[string]map[string]pgscram.Verifier
	// ops records Put/Delete order against admin batches.
	ops    []string
	putErr error
}

func newFakeVerifiers() *fakeVerifiers {
	return &fakeVerifiers{byID: map[string]map[string]pgscram.Verifier{}}
}

func (f *fakeVerifiers) Put(_ context.Context, databaseID, role string, v pgscram.Verifier) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops = append(f.ops, "put "+role)
	if f.putErr != nil {
		return f.putErr
	}
	if f.byID[databaseID] == nil {
		f.byID[databaseID] = map[string]pgscram.Verifier{}
	}
	f.byID[databaseID][role] = v
	return nil
}

func (f *fakeVerifiers) Delete(_ context.Context, databaseID, role string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops = append(f.ops, "delete "+role)
	delete(f.byID[databaseID], role)
	return nil
}

func (f *fakeVerifiers) DeleteDatabase(_ context.Context, databaseID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops = append(f.ops, "delete-database")
	delete(f.byID, databaseID)
	return nil
}

func (f *fakeVerifiers) get(databaseID, role string) (pgscram.Verifier, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.byID[databaseID][role]
	return v, ok
}

func testConfig(t *testing.T) Config {
	t.Helper()
	cfg, err := ParseConfig(managedpostgres.BackendConfig{Region: "eu-central", Settings: map[string]string{settingHostSuffix: "db.gregale.test"}})
	if err != nil {
		t.Fatal(err)
	}
	cfg.CredentialKey = testCredentialKey
	return cfg
}

var testCredentialKey = []byte("test-credential-key-0123456789abcdef")

func newTestProvider(t *testing.T) (*Provider, *fakeScheduler, *fakeVerifiers) {
	t.Helper()
	sched, verifiers := newFakeScheduler(), newFakeVerifiers()
	p, err := New(testConfig(t), sched, verifiers)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(Config{}, sched, verifiers); err == nil {
		t.Fatal("a provider without a credential key was built")
	}
	return p, sched, verifiers
}

func devSpec() managedpostgres.Spec {
	return managedpostgres.Spec{Region: "eu-central", PostgresMajor: 17, Class: managedpostgres.ClassDevelopment,
		Availability: managedpostgres.AvailabilitySingleZone, ScaleToZero: true, StorageLimitBytes: 1 << 30}
}

// passwordMatches checks a password against a verifier the way PostgreSQL
// does (RFC 5802 StoredKey).
func passwordMatches(t *testing.T, v pgscram.Verifier, password string) bool {
	t.Helper()
	salted, err := pbkdf2.Key(sha256.New, password, v.Salt, v.Iterations, sha256.Size)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, salted)
	mac.Write([]byte("Client Key"))
	stored := sha256.Sum256(mac.Sum(nil))
	return bytes.Equal(stored[:], v.StoredKey)
}

func TestParseConfig(t *testing.T) {
	base := func(kv ...string) managedpostgres.BackendConfig {
		s := map[string]string{settingHostSuffix: ".DB.Gregale.Test"}
		for i := 0; i+1 < len(kv); i += 2 {
			s[kv[i]] = kv[i+1]
		}
		return managedpostgres.BackendConfig{Region: "eu-central", Settings: s}
	}
	cfg, err := ParseConfig(base())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HostSuffix != "db.gregale.test" || cfg.Port != 5432 || cfg.TLSMode != "verify-full" || cfg.Database != "gregale" ||
		!slices.Equal(cfg.Majors, []int{15, 16, 17, 18}) || cfg.MaxStorageBytes != 100<<30 {
		t.Fatalf("defaults = %+v", cfg)
	}
	cfg, err = ParseConfig(base(settingPort, "6432", settingTLSMode, "require", settingDatabase, "app_db", settingMajors, "16, 17", settingMaxStorage, "2147483648"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != 6432 || cfg.TLSMode != "require" || cfg.Database != "app_db" || len(cfg.Majors) != 2 || cfg.MaxStorageBytes != 2<<30 {
		t.Fatalf("overrides = %+v", cfg)
	}
	if cfg.MaxRestoreWindowSeconds != 0 {
		t.Fatalf("point-in-time restore on by default: %+v", cfg)
	}
	if cfg, err = ParseConfig(base(settingMaxRestore, "604800")); err != nil || cfg.MaxRestoreWindowSeconds != 604800 {
		t.Fatalf("restore window = %+v, %v", cfg, err)
	}

	invalid := []struct {
		name string
		cfg  managedpostgres.BackendConfig
	}{
		{"no host suffix", managedpostgres.BackendConfig{Settings: map[string]string{}}},
		{"port zero", base(settingPort, "0")},
		{"port overflow", base(settingPort, "70000")},
		{"tls disable", base(settingTLSMode, "disable")},
		{"database postgres", base(settingDatabase, "postgres")},
		{"database uppercase", base(settingDatabase, "App")},
		{"database injection", base(settingDatabase, "x; drop")},
		{"major too old", base(settingMajors, "13")},
		{"major not a number", base(settingMajors, "17,x")},
		{"storage under 1 GiB", base(settingMaxStorage, "1048576")},
		{"negative restore window", base(settingMaxRestore, "-1")},
		{"restore window not a number", base(settingMaxRestore, "7d")},
	}
	for _, tc := range invalid {
		if _, err := ParseConfig(tc.cfg); err == nil {
			t.Errorf("%s: accepted", tc.name)
		}
	}
}

func TestCapabilitiesAreValidAndHonest(t *testing.T) {
	p, _, _ := newTestProvider(t)
	caps := p.Capabilities()
	if err := caps.Validate(); err != nil {
		t.Fatalf("capabilities invalid: %v", err)
	}
	if caps.PointInTimeRestore || caps.RestoreUsageIsolated || len(caps.UsageMeters) != 5 || !caps.ScaleToZero || !caps.ScaleToZeroUpdate || !caps.ClassResize || !caps.StorageResize {
		t.Fatalf("capabilities claim more than the backend does: %+v", caps)
	}
	if err := caps.Supports(devSpec()); err != nil {
		t.Fatalf("dev spec unsupported: %v", err)
	}
	if slices.Contains(caps.CredentialAccess, managedpostgres.CredentialDataAPI) {
		t.Fatal("data_api advertised without data_api_enabled")
	}
	enabled, err := ParseConfig(managedpostgres.BackendConfig{Region: "eu-central", Settings: map[string]string{settingHostSuffix: "db.test"}, DataAPIEnabled: true})
	if err != nil || !enabled.DataAPI {
		t.Fatalf("data_api_enabled not read: %+v, %v", enabled, err)
	}
	p.cfg.DataAPI = true
	if caps := p.Capabilities(); !slices.Contains(caps.CredentialAccess, managedpostgres.CredentialDataAPI) || caps.Validate() != nil {
		t.Fatalf("data_api capabilities = %+v", caps.CredentialAccess)
	}
	withPITR := devSpec()
	withPITR.RestoreWindowSeconds = 86400
	if err := caps.Supports(withPITR); !errors.Is(err, managedpostgres.ErrUnsupported) {
		t.Fatalf("restore window admitted: %v", err)
	}
}

func TestProvisionCreatesVMAndDatabase(t *testing.T) {
	p, sched, _ := newTestProvider(t)
	ctx := context.Background()
	spec := devSpec()
	obs, err := p.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	if obs.ProviderResourceID != testDatabaseID || obs.Status != managedpostgres.ProviderStatusReady || obs.ComputeState != managedpostgres.ComputeStateSuspended {
		t.Fatalf("observed = %+v", obs)
	}
	if obs.Spec != spec {
		t.Fatalf("observed spec %+v != requested %+v; the service would fail it as spec_mismatch", obs.Spec, spec)
	}
	req := sched.provision[0]
	if req.GetVcpuCount() != 1 || req.GetMemMib() != 512 || req.GetVolumeBytes() != 1<<30 || req.GetPostgresMajor() != 17 {
		t.Fatalf("provision request = %+v", req)
	}
	if init := sched.lastAdmin(); !strings.Contains(init, "CREATE DATABASE gregale OWNER gregale_schema_owner") {
		t.Fatalf("init batch = %q", init)
	}

	burstable := spec
	burstable.Class = managedpostgres.ClassBurstable
	obs, err = p.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: "1b7d3c5e-8f43-4c7a-9d0e-5a1f2b3c4d5e", Spec: burstable})
	if err != nil || obs.Spec != burstable {
		t.Fatalf("burstable observed = %+v, %v", obs.Spec, err)
	}
}

// Schedd bootstraps a new database in the background (ADR-1027 amendment
// 2026-11-02): Provision reports it pending, Inspect never runs the init
// batch, and InspectProvision runs it once the VM is bootstrapped, before
// reporting the database ready.
func TestProvisionWaitsForTheBackgroundBootstrap(t *testing.T) {
	p, sched, _ := newTestProvider(t)
	sched.bootstrapping = true
	ctx := context.Background()
	obs, err := p.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: devSpec()})
	if err != nil || obs.Status != managedpostgres.ProviderStatusPending || obs.ProviderResourceID != testDatabaseID {
		t.Fatalf("provision = %+v, %v; want pending under its id", obs, err)
	}
	if obs, err = p.InspectProvision(ctx, testDatabaseID); err != nil || obs.Status != managedpostgres.ProviderStatusPending || len(sched.admin) != 0 {
		t.Fatalf("while bootstrapping = %+v, %v; %d admin batches", obs, err, len(sched.admin))
	}
	sched.vms[testDatabaseID].State = "parked"
	if obs, err = p.Inspect(ctx, testDatabaseID); err != nil || obs.Status != managedpostgres.ProviderStatusReady || len(sched.admin) != 0 {
		t.Fatalf("inspect = %+v, %v; ran %d admin batches", obs, err, len(sched.admin))
	}
	obs, err = p.InspectProvision(ctx, testDatabaseID)
	if err != nil || obs.Status != managedpostgres.ProviderStatusReady || obs.Spec != devSpec() {
		t.Fatalf("bootstrapped = %+v, %v", obs, err)
	}
	if init := sched.lastAdmin(); len(sched.admin) != 1 || !strings.Contains(init, "CREATE DATABASE gregale OWNER gregale_schema_owner") {
		t.Fatalf("admin batches %d, last %q", len(sched.admin), init)
	}
	sched.vms[testDatabaseID].State = "failed"
	if obs, err = p.InspectProvision(ctx, testDatabaseID); err != nil || obs.Status != managedpostgres.ProviderStatusFailed || len(sched.admin) != 1 {
		t.Fatalf("failed bootstrap = %+v, %v; %d admin batches", obs, err, len(sched.admin))
	}
}

func TestProvisionRejectsSpecsItCannotReportBack(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*managedpostgres.Spec)
		want   error
	}{
		{"restore window", func(s *managedpostgres.Spec) { s.RestoreWindowSeconds = 3600 }, managedpostgres.ErrUnsupported},
		{"other region", func(s *managedpostgres.Spec) { s.Region = "us-east" }, managedpostgres.ErrUnsupported},
		{"unbounded storage", func(s *managedpostgres.Spec) { s.StorageLimitBytes = 0 }, managedpostgres.ErrUnsupported},
		{"storage over max", func(s *managedpostgres.Spec) { s.StorageLimitBytes = 200 << 30 }, managedpostgres.ErrUnsupported},
		{"major not offered", func(s *managedpostgres.Spec) { s.PostgresMajor = 13 }, managedpostgres.ErrUnsupported},
		{"highly available", func(s *managedpostgres.Spec) { s.Availability = managedpostgres.AvailabilityHighlyAvailable }, managedpostgres.ErrUnsupported},
		{"invalid class", func(s *managedpostgres.Spec) { s.Class = "huge" }, managedpostgres.ErrInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, sched, _ := newTestProvider(t)
			spec := devSpec()
			tc.mutate(&spec)
			_, err := p.Provision(context.Background(), managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: spec})
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if len(sched.provision) != 0 {
				t.Fatal("an unsupported spec reached schedd")
			}
		})
	}
}

func TestAlwaysOnRoundTripsAndToggles(t *testing.T) {
	p, sched, _ := newTestProvider(t)
	ctx := context.Background()
	always := devSpec()
	always.ScaleToZero = false
	obs, err := p.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: always})
	if err != nil {
		t.Fatal(err)
	}
	if obs.Spec != always || !sched.provision[0].GetAlwaysOn() {
		t.Fatalf("always-on provision: observed %+v, request %+v", obs.Spec, sched.provision[0])
	}
	if obs.DataResourceID != testDatabaseID {
		t.Fatalf("DataResourceID = %q; the service needs it for compute-policy changes", obs.DataResourceID)
	}

	toScale := devSpec()
	obs, err = p.Update(ctx, managedpostgres.UpdateRequest{ResourceID: testDatabaseID, DataResourceID: testDatabaseID, PreviousSpec: always, Spec: toScale})
	if err != nil || obs.Spec != toScale || sched.vms[testDatabaseID].GetAlwaysOn() {
		t.Fatalf("to scale-to-zero: %+v, %v", obs.Spec, err)
	}
	obs, err = p.Update(ctx, managedpostgres.UpdateRequest{ResourceID: testDatabaseID, PreviousSpec: toScale, Spec: always})
	if err != nil || obs.Spec != always {
		t.Fatalf("back to always-on: %+v, %v", obs.Spec, err)
	}

	otherMajor := always
	otherMajor.PostgresMajor = 16
	for name, req := range map[string]managedpostgres.UpdateRequest{
		"major change":        {ResourceID: testDatabaseID, PreviousSpec: always, Spec: otherMajor},
		"other data resource": {ResourceID: testDatabaseID, DataResourceID: "other", PreviousSpec: always, Spec: toScale},
		"missing resource id": {PreviousSpec: always, Spec: toScale},
	} {
		if _, err := p.Update(ctx, req); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := p.Update(ctx, managedpostgres.UpdateRequest{ResourceID: "2b7d3c5e-8f43-4c7a-9d0e-5a1f2b3c4d5e", PreviousSpec: always, Spec: toScale}); !errors.Is(err, managedpostgres.ErrNotFound) {
		t.Fatalf("unknown database = %v", err)
	}
}

func TestProvisionFailedVMSkipsInit(t *testing.T) {
	p, sched, _ := newTestProvider(t)
	sched.failVM = true
	obs, err := p.Provision(context.Background(), managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: devSpec()})
	if err != nil || obs.Status != managedpostgres.ProviderStatusFailed {
		t.Fatalf("observed = %+v, %v", obs, err)
	}
	if len(sched.admin) != 0 {
		t.Fatal("init batch ran on a failed VM")
	}
}

func TestObservedStates(t *testing.T) {
	cases := map[string]struct {
		status  managedpostgres.ProviderStatus
		compute managedpostgres.ComputeState
	}{
		"provisioning": {managedpostgres.ProviderStatusPending, managedpostgres.ComputeStateUnknown},
		"parked":       {managedpostgres.ProviderStatusReady, managedpostgres.ComputeStateSuspended},
		"waking":       {managedpostgres.ProviderStatusReady, managedpostgres.ComputeStateWaking},
		"running":      {managedpostgres.ProviderStatusReady, managedpostgres.ComputeStateActive},
		"parking":      {managedpostgres.ProviderStatusReady, managedpostgres.ComputeStateWaking},
		"deleting":     {managedpostgres.ProviderStatusDeleting, managedpostgres.ComputeStateUnknown},
		"failed":       {managedpostgres.ProviderStatusFailed, managedpostgres.ComputeStateUnknown},
	}
	p, sched, _ := newTestProvider(t)
	for state, want := range cases {
		sched.vms[testDatabaseID] = &scheddpb.DatabaseRuntime{DatabaseId: testDatabaseID, State: state}
		obs, err := p.Inspect(context.Background(), testDatabaseID)
		if err != nil || obs.Status != want.status || obs.ComputeState != want.compute {
			t.Errorf("%s: observed %s/%s, %v; want %s/%s", state, obs.Status, obs.ComputeState, err, want.status, want.compute)
		}
	}
	if _, err := p.Inspect(context.Background(), "2b7d3c5e-8f43-4c7a-9d0e-5a1f2b3c4d5e"); !errors.Is(err, managedpostgres.ErrNotFound) {
		t.Fatalf("missing database = %v", err)
	}
}

func TestIssueCredentialsPublishesOnlyAVerifier(t *testing.T) {
	p, sched, verifiers := newTestProvider(t)
	ctx := context.Background()
	if _, err := p.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: devSpec()}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.IssueCredentials(ctx, managedpostgres.CredentialRequest{ProviderResourceID: testDatabaseID, IdentityKey: "api-1", Access: managedpostgres.CredentialDataAPI}); !errors.Is(err, managedpostgres.ErrUnsupported) {
		t.Fatalf("data_api without data_api_enabled = %v, want ErrUnsupported", err)
	}
	p.cfg.DataAPI = true
	for _, access := range []managedpostgres.CredentialAccess{managedpostgres.CredentialReadWrite, managedpostgres.CredentialReadOnly, managedpostgres.CredentialMigration, managedpostgres.CredentialDataAPI} {
		req := managedpostgres.CredentialRequest{ProviderResourceID: testDatabaseID, IdentityKey: "binding-1", Access: access}
		material, err := p.IssueCredentials(ctx, req)
		if err != nil {
			t.Fatalf("%s: %v", access, err)
		}
		if err := material.Validate(); err != nil {
			t.Fatalf("%s: material invalid: %v", access, err)
		}
		if material.Username != credentialRoleName(testDatabaseID, "binding-1", access) || material.Database != "gregale" || material.TLSMode != "verify-full" {
			t.Fatalf("%s: material = %+v", access, material)
		}
		want := []managedpostgres.Endpoint{
			{Role: managedpostgres.EndpointDirect, Host: testDatabaseID + ".db.gregale.test", Port: 5432},
			{Role: managedpostgres.EndpointPooled, Host: testDatabaseID + "-pooler.db.gregale.test", Port: 5432},
			{Role: managedpostgres.EndpointReadOnly, Host: testDatabaseID + "-ro-pooler.db.gregale.test", Port: 5432},
		}
		if !reflect.DeepEqual(material.Endpoints, want) {
			t.Fatalf("%s: endpoints = %+v", access, material.Endpoints)
		}
		batch := sched.lastAdmin()
		if strings.Contains(batch, material.Password) {
			t.Fatalf("%s: the password reached the VM", access)
		}
		if marker := "gregale:credential:v1:" + credentialScope(testDatabaseID, "gregale") + ":" + string(access); !strings.Contains(batch, marker) {
			t.Fatalf("%s: role not marked %s", access, marker)
		}
		v, ok := verifiers.get(testDatabaseID, material.Username)
		if !ok || !passwordMatches(t, v, material.Password) {
			t.Fatalf("%s: published verifier does not match the issued password", access)
		}
		if !strings.Contains(batch, v.String()) {
			t.Fatalf("%s: the VM and the proxy hold different verifiers", access)
		}

		// The contract: re-issuing the same identity recovers the same login,
		// byte for byte, so the VM and pgproxyd keep one verifier.
		again, err := p.IssueCredentials(ctx, req)
		if err != nil || again.Username != material.Username || again.Password != material.Password {
			t.Fatalf("%s: re-issue must return the same login: %v", access, err)
		}
		if v2, _ := verifiers.get(testDatabaseID, material.Username); v2.String() != v.String() {
			t.Fatalf("%s: re-issue changed the verifier", access)
		}
		rotated, err := p.IssueCredentials(ctx, managedpostgres.CredentialRequest{ProviderResourceID: testDatabaseID, IdentityKey: "binding-2", Access: access})
		if err != nil || rotated.Username == material.Username || rotated.Password == material.Password {
			t.Fatalf("%s: a new identity must be a new role and password: %v", access, err)
		}
	}

	invalid := []managedpostgres.CredentialRequest{
		{IdentityKey: "binding-1", Access: managedpostgres.CredentialReadWrite},
		{ProviderResourceID: testDatabaseID, Access: managedpostgres.CredentialReadWrite},
	}
	for _, req := range invalid {
		if _, err := p.IssueCredentials(ctx, req); !errors.Is(err, managedpostgres.ErrInvalid) {
			t.Errorf("%+v: err = %v", req, err)
		}
	}
	if _, err := p.IssueCredentials(ctx, managedpostgres.CredentialRequest{ProviderResourceID: testDatabaseID, IdentityKey: "k", Access: "owner"}); !errors.Is(err, managedpostgres.ErrUnsupported) {
		t.Fatalf("unknown access = %v", err)
	}
}

func TestIssueCredentialsFailuresPublishNothing(t *testing.T) {
	cases := []struct {
		name string
		resp *scheddpb.DatabaseAdminResponse
		err  error
		want error
	}{
		{"privilege assertion", &scheddpb.DatabaseAdminResponse{ErrorCode: "sql_failed", Sqlstate: "P0001"}, nil, managedpostgres.ErrConflict},
		{"sql failure", &scheddpb.DatabaseAdminResponse{ErrorCode: "sql_failed", Sqlstate: "42601"}, nil, managedpostgres.ErrUnavailable},
		{"database gone", nil, status.Error(codes.NotFound, "gone"), managedpostgres.ErrNotFound},
		{"no capacity", nil, status.Error(codes.ResourceExhausted, "full"), managedpostgres.ErrQuotaExceeded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, sched, verifiers := newTestProvider(t)
			sched.vms[testDatabaseID] = &scheddpb.DatabaseRuntime{DatabaseId: testDatabaseID, State: "parked"}
			sched.adminRun = func(string) (*scheddpb.DatabaseAdminResponse, error) { return tc.resp, tc.err }
			_, err := p.IssueCredentials(context.Background(), managedpostgres.CredentialRequest{ProviderResourceID: testDatabaseID, IdentityKey: "k", Access: managedpostgres.CredentialReadWrite})
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if len(verifiers.ops) != 0 {
				t.Fatalf("published %v after a failed batch", verifiers.ops)
			}
		})
	}
}

func TestRevokeCredentialsRemovesVerifierFirst(t *testing.T) {
	p, sched, verifiers := newTestProvider(t)
	ctx := context.Background()
	if _, err := p.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: devSpec()}); err != nil {
		t.Fatal(err)
	}
	req := managedpostgres.CredentialRequest{ProviderResourceID: testDatabaseID, IdentityKey: "binding-1", Access: managedpostgres.CredentialReadOnly}
	material, err := p.IssueCredentials(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	var orderAtAdmin []string
	sched.adminRun = func(string) (*scheddpb.DatabaseAdminResponse, error) {
		orderAtAdmin = append([]string(nil), verifiers.ops...)
		return &scheddpb.DatabaseAdminResponse{}, nil
	}
	if err := p.RevokeCredentials(ctx, req); err != nil {
		t.Fatal(err)
	}
	if _, ok := verifiers.get(testDatabaseID, material.Username); ok {
		t.Fatal("verifier still published")
	}
	if len(orderAtAdmin) == 0 || orderAtAdmin[len(orderAtAdmin)-1] != "delete "+material.Username {
		t.Fatalf("the proxy must refuse the role before the VM is woken to disable it; ops at admin = %v", orderAtAdmin)
	}
	if batch := sched.lastAdmin(); !strings.Contains(batch, "ALTER ROLE "+material.Username+" NOLOGIN") {
		t.Fatalf("revoke batch = %q", batch)
	}

	delete(sched.vms, testDatabaseID)
	if err := p.RevokeCredentials(ctx, req); err != nil {
		t.Fatalf("revoke on a deleted database = %v, want nil", err)
	}
}

func TestDeleteRemovesVMAndVerifiers(t *testing.T) {
	p, sched, verifiers := newTestProvider(t)
	ctx := context.Background()
	if _, err := p.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: devSpec()}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.IssueCredentials(ctx, managedpostgres.CredentialRequest{ProviderResourceID: testDatabaseID, IdentityKey: "k", Access: managedpostgres.CredentialReadWrite}); err != nil {
		t.Fatal(err)
	}
	for range 2 { // a repeat finds the VM gone and still succeeds
		res, err := p.Delete(ctx, managedpostgres.DeleteRequest{ResourceID: testDatabaseID})
		if err != nil || !res.Done {
			t.Fatalf("delete = %+v, %v", res, err)
		}
	}
	if len(verifiers.byID[testDatabaseID]) != 0 || len(sched.vms) != 0 {
		t.Fatal("delete left a VM or verifiers behind")
	}
	sched.deleteErr = status.Error(codes.Unavailable, "schedd down")
	if _, err := p.Delete(ctx, managedpostgres.DeleteRequest{ProviderResourceID: testDatabaseID}); !errors.Is(err, managedpostgres.ErrUnavailable) {
		t.Fatalf("delete with schedd down = %v", err)
	}
}

func TestUnsupportedOperations(t *testing.T) {
	p, _, _ := newTestProvider(t)
	ctx := context.Background()
	restore := managedpostgres.RestoreRequest{ResourceID: "1b7d3c5e-8f43-4c7a-9d0e-5a1f2b3c4d5e", SourceResourceID: testDatabaseID, Spec: devSpec(), PointInTime: time.Now()}
	if _, err := p.Restore(ctx, restore); !errors.Is(err, managedpostgres.ErrUnsupported) {
		t.Errorf("restore without point-in-time restore configured = %v", err)
	}
	if _, err := p.Usage(ctx, testDatabaseID, managedpostgres.UsageWindow{}); !errors.Is(err, managedpostgres.ErrInvalid) {
		t.Errorf("usage without a window = %v", err)
	}
}

// TestUsageReadsTheLedger: every advertised meter comes back for the exact
// window asked, and an unknown database is ErrNotFound.
func TestUsageReadsTheLedger(t *testing.T) {
	p, sched, _ := newTestProvider(t)
	ctx := context.Background()
	from := time.Date(2026, 10, 13, 10, 0, 0, 0, time.UTC)
	window := managedpostgres.UsageWindow{From: from, To: from.Add(time.Hour)}
	sched.usage = &scheddpb.DatabaseUsageResponse{ActiveSeconds: 600, ComputeUnitSeconds: 1200, StorageByteSeconds: 7, HistoryByteSeconds: 8, EgressBytes: 9}
	usage, err := p.Usage(ctx, testDatabaseID, window)
	if err != nil || usage.Window != window {
		t.Fatalf("usage = %+v, %v", usage, err)
	}
	got := map[managedpostgres.Meter]int64{}
	for _, r := range usage.Readings {
		got[r.Meter] = r.Quantity
	}
	for _, meter := range p.Capabilities().UsageMeters {
		if _, ok := got[meter]; !ok {
			t.Errorf("advertised meter %s missing", meter)
		}
	}
	if got[managedpostgres.MeterComputeUnitSeconds] != 1200 || got[managedpostgres.MeterEgressBytes] != 9 {
		t.Fatalf("readings = %v", got)
	}
	if !sched.usageReq.GetFrom().AsTime().Equal(from) || sched.usageReq.GetDatabaseId() != testDatabaseID {
		t.Fatalf("request = %v", sched.usageReq)
	}
	sched.usage = nil
	if _, err := p.Usage(ctx, testDatabaseID, window); !errors.Is(err, managedpostgres.ErrNotFound) {
		t.Fatalf("unknown database = %v", err)
	}
}

func TestProviderErrorKeepsScheddContext(t *testing.T) {
	err := providerError(status.Error(codes.FailedPrecondition, "dbsched: database is deleting"))
	if !errors.Is(err, managedpostgres.ErrConflict) || !strings.Contains(err.Error(), "database is deleting") {
		t.Fatalf("err = %v", err)
	}
	if err := providerError(errors.New("transport closed")); !errors.Is(err, managedpostgres.ErrUnavailable) {
		t.Fatalf("non-status err = %v", err)
	}
}

// A Data API login carries exactly the Data API's statement and lock
// deadlines; the lock deadline once took the statement deadline's value.
func TestDataAPICredentialSQLSetsBothDeadlines(t *testing.T) {
	role := credentialRoleName(testDatabaseID, "k", managedpostgres.CredentialDataAPI)
	v, err := pgscram.NewVerifier("pw", pgscram.DefaultIterations)
	if err != nil {
		t.Fatal(err)
	}
	sql, err := credentialSQL("gregale", role, credentialScope(testDatabaseID, "gregale"), managedpostgres.CredentialDataAPI, v.String())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		fmt.Sprintf("ALTER ROLE %s RESET ALL;\n", role),
		fmt.Sprintf("ALTER ROLE %s SET statement_timeout = %d;\n", role, api.DataAPIQueryTimeoutMS),
		fmt.Sprintf("ALTER ROLE %s SET lock_timeout = %d;\n", role, api.DataAPILockTimeoutMS),
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("credential SQL lacks %q", want)
		}
	}
}

func TestSQLBatchesRefuseUnvalidatedInput(t *testing.T) {
	role := credentialRoleName(testDatabaseID, "k", managedpostgres.CredentialReadWrite)
	v, err := pgscram.NewVerifier("pw", pgscram.DefaultIterations)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := initSQL("gregale'; DROP DATABASE postgres; --"); err == nil {
		t.Error("initSQL accepted an injected name")
	}
	if _, err := initSQL("postgres"); err == nil {
		t.Error("initSQL accepted the maintenance database")
	}
	scope := credentialScope(testDatabaseID, "gregale")
	bad := []struct{ database, role, scope, verifier string }{
		{"gregale", "postgres", scope, v.String()},
		{"gregale", role + "'", scope, v.String()},
		{"gregale", role, scope, "md5abc"},
		{"gregale", role, scope, v.String() + "'; DROP ROLE x; --"},
		{"Bad", role, scope, v.String()},
		{"gregale", role, scope + "'", v.String()},
		{"gregale", role, "", v.String()},
	}
	for _, tc := range bad {
		if _, err := credentialSQL(tc.database, tc.role, tc.scope, managedpostgres.CredentialReadWrite, tc.verifier); err == nil {
			t.Errorf("credentialSQL(%q, %q, %q, %q) accepted", tc.database, tc.role, tc.scope, tc.verifier)
		}
	}
	if _, err := revokeSQL("postgres"); err == nil {
		t.Error("revokeSQL accepted a non-gregale role")
	}
	for _, access := range []managedpostgres.CredentialAccess{managedpostgres.CredentialReadWrite, managedpostgres.CredentialReadOnly, managedpostgres.CredentialMigration, managedpostgres.CredentialDataAPI} {
		name := credentialRoleName(testDatabaseID, "k", access)
		if !rolePattern.MatchString(name) {
			t.Errorf("%s role %q fails its own pattern", access, name)
		}
	}
}

func newPITRProvider(t *testing.T) (*Provider, *fakeScheduler) {
	t.Helper()
	cfg := testConfig(t)
	cfg.MaxRestoreWindowSeconds = 7 * 86400
	sched := newFakeScheduler()
	p, err := New(cfg, sched, newFakeVerifiers())
	if err != nil {
		t.Fatal(err)
	}
	return p, sched
}

func TestCapabilitiesWithPointInTimeRestore(t *testing.T) {
	p, _ := newPITRProvider(t)
	caps := p.Capabilities()
	if err := caps.Validate(); err != nil || !caps.PointInTimeRestore || caps.MaxRestoreWindowSeconds != 7*86400 {
		t.Fatalf("capabilities = %+v, %v", caps, err)
	}
	spec := devSpec()
	spec.RestoreWindowSeconds = 86400
	if err := caps.Supports(spec); err != nil {
		t.Fatalf("window within the maximum unsupported: %v", err)
	}
	spec.RestoreWindowSeconds = 8 * 86400
	if err := caps.Supports(spec); !errors.Is(err, managedpostgres.ErrUnsupported) {
		t.Fatalf("window over the maximum = %v", err)
	}
}

// TestRestoreRelaysAndReportsLineage pins what the service checks: the
// lineage comes back from schedd's record, the spec (window included)
// round-trips, and the restore is pending until schedd parks it.
func TestRestoreRelaysAndReportsLineage(t *testing.T) {
	p, sched := newPITRProvider(t)
	ctx := context.Background()
	spec := devSpec()
	spec.RestoreWindowSeconds = 86400
	if _, err := p.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: spec}); err != nil {
		t.Fatal(err)
	}
	if obs, err := p.Inspect(ctx, testDatabaseID); err != nil || obs.Spec != spec || obs.RestoreLineage != nil {
		t.Fatalf("source = %+v, %v", obs, err)
	}
	const target = "1b7d3c5e-8f43-4c7a-9d0e-5a1f2b3c4d5e"
	point := time.Date(2026, 10, 13, 9, 30, 0, 0, time.UTC)
	req := managedpostgres.RestoreRequest{ResourceID: target, SourceResourceID: testDatabaseID, Spec: spec, PointInTime: point, IdempotencyKey: "restore-x"}
	obs, err := p.Restore(ctx, req)
	if err != nil || obs.ProviderResourceID != target || obs.Status != managedpostgres.ProviderStatusPending || obs.Spec != spec {
		t.Fatalf("restore = %+v, %v", obs, err)
	}
	if obs.RestoreLineage == nil || obs.RestoreLineage.SourceResourceID != testDatabaseID || !obs.RestoreLineage.PointInTime.Equal(point) {
		t.Fatalf("lineage = %+v", obs.RestoreLineage)
	}
	sent := sched.restores[0]
	if sent.GetSourceDatabaseId() != testDatabaseID || !sent.GetPointInTime().AsTime().Equal(point) || sent.GetDatabase().GetMemMib() != 512 || sent.GetDatabase().GetRestoreWindowSeconds() != 86400 {
		t.Fatalf("restore request = %+v", sent)
	}
	sched.setState(target, "parked")
	if obs, err := p.Inspect(ctx, target); err != nil || obs.Status != managedpostgres.ProviderStatusReady || obs.RestoreLineage == nil || obs.Spec != spec {
		t.Fatalf("restored = %+v, %v", obs, err)
	}

	for name, mutate := range map[string]func(*managedpostgres.RestoreRequest){
		"no source":   func(r *managedpostgres.RestoreRequest) { r.SourceResourceID = "" },
		"no point":    func(r *managedpostgres.RestoreRequest) { r.PointInTime = time.Time{} },
		"into itself": func(r *managedpostgres.RestoreRequest) { r.ResourceID = r.SourceResourceID },
	} {
		bad := req
		mutate(&bad)
		if _, err := p.Restore(ctx, bad); !errors.Is(err, managedpostgres.ErrInvalid) {
			t.Errorf("%s: %v, want ErrInvalid", name, err)
		}
	}
	tooLong := req
	tooLong.Spec.RestoreWindowSeconds = 30 * 86400
	if _, err := p.Restore(ctx, tooLong); !errors.Is(err, managedpostgres.ErrUnsupported) {
		t.Errorf("window over the maximum = %v", err)
	}
	missing := req
	missing.ResourceID, missing.SourceResourceID = "2b7d3c5e-8f43-4c7a-9d0e-5a1f2b3c4d5e", "3b7d3c5e-8f43-4c7a-9d0e-5a1f2b3c4d5e"
	if _, err := p.Restore(ctx, missing); !errors.Is(err, managedpostgres.ErrNotFound) {
		t.Errorf("missing source = %v", err)
	}
}

func TestResourceUUIDIsStable(t *testing.T) {
	if got := resourceUUID(testDatabaseID); got != testDatabaseID {
		t.Fatalf("a UUID resource id changed: %s", got)
	}
	if got := resourceUUID(strings.ToUpper(testDatabaseID)); got != testDatabaseID {
		t.Fatalf("an upper-case UUID was not canonicalized: %s", got)
	}
	a, b := resourceUUID("qualification-restore-0123"), resourceUUID("qualification-restore-0123")
	if a != b || a == resourceUUID("qualification-restore-0124") {
		t.Fatalf("derived ids not stable and distinct: %s %s", a, b)
	}
	if _, err := uuid.Parse(a); err != nil {
		t.Fatal(err)
	}
}

// TestUpdateResizesClassAndStorage: a class or storage change becomes one
// schedd resize with the class's fixed shape; storage never shrinks; the
// fixed fields never change; a pending resize observes as pending.
// An upgrade changes only the major, under an operation named by the
// change's idempotency key: repeats read its progress and outcome, and a
// refusal or a broken cluster is a final rejection.
func TestUpdateUpgradesTheMajor(t *testing.T) {
	p, sched, _ := newTestProvider(t)
	sched.upgradeHeld = true
	ctx := context.Background()
	spec := devSpec()
	spec.PostgresMajor = 15
	if _, err := p.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: spec}); err != nil {
		t.Fatal(err)
	}
	target := spec
	target.PostgresMajor = 17
	req := managedpostgres.UpdateRequest{ResourceID: testDatabaseID, PreviousSpec: spec, Spec: target, Generation: 2, IdempotencyKey: "resize-0f1e2d3c-4b5a-4968-8778-695a4b3c2d1e"}
	obs, err := p.Update(ctx, req)
	if err != nil || obs.Status != managedpostgres.ProviderStatusPending || obs.Spec != spec {
		t.Fatalf("upgrade = %+v, %v; want pending on the old major", obs, err)
	}
	first := sched.upgrades[0]
	if first.GetPostgresMajor() != 17 || first.GetDatabaseId() != resourceUUID(testDatabaseID) || uuid.MustParse(first.GetOperationId()).String() != first.GetOperationId() {
		t.Fatalf("upgrade request = %v", first)
	}
	if _, err := p.Update(ctx, req); err != nil || sched.upgrades[1].GetOperationId() != first.GetOperationId() {
		t.Fatalf("a repeat named another upgrade: %v, %v", sched.upgrades, err)
	}
	sched.upgradeHeld = false
	if obs, err := p.Update(ctx, req); err != nil || obs.Status != managedpostgres.ProviderStatusReady || obs.Spec != target {
		t.Fatalf("finished upgrade = %+v, %v", obs, err)
	}

	for name, mutate := range map[string]func(*managedpostgres.UpdateRequest){
		"with a class change": func(r *managedpostgres.UpdateRequest) { r.Spec.Class = managedpostgres.ClassBurstable },
		"to an earlier major": func(r *managedpostgres.UpdateRequest) { r.Spec.PostgresMajor = 16 },
		"without a key":       func(r *managedpostgres.UpdateRequest) { r.IdempotencyKey = "" },
	} {
		bad := managedpostgres.UpdateRequest{ResourceID: testDatabaseID, PreviousSpec: target, Spec: target, Generation: 3, IdempotencyKey: "resize-x"}
		bad.Spec.PostgresMajor = 18
		mutate(&bad)
		if _, err := p.Update(ctx, bad); !errors.Is(err, managedpostgres.ErrUnsupported) {
			t.Errorf("upgrade %s = %v, want ErrUnsupported", name, err)
		}
	}

	for _, outcome := range []string{"refused", "failed"} {
		sched.vms[resourceUUID(testDatabaseID)].State = "parked"
		sched.upgradeHeld = true
		next := managedpostgres.UpdateRequest{ResourceID: testDatabaseID, PreviousSpec: target, Spec: target, Generation: 4, IdempotencyKey: "resize-" + outcome}
		next.Spec.PostgresMajor = 18
		if _, err := p.Update(ctx, next); err != nil {
			t.Fatal(err)
		}
		sched.upgradeHeld, sched.upgradeOutcome = false, outcome
		_, err := p.Update(ctx, next)
		var rejected *managedpostgres.ChangeRejectedError
		if !errors.As(err, &rejected) || rejected.Code != "upgrade_"+outcome || !errors.Is(err, managedpostgres.ErrConflict) {
			t.Fatalf("%s upgrade = %v", outcome, err)
		}
	}
}

func TestUpdateResizesClassAndStorage(t *testing.T) {
	p, sched, _ := newTestProvider(t)
	ctx := context.Background()
	spec := devSpec()
	if _, err := p.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: spec}); err != nil {
		t.Fatal(err)
	}
	target := spec
	target.Class, target.StorageLimitBytes = managedpostgres.ClassBurstable, 4<<30
	req := managedpostgres.UpdateRequest{ResourceID: testDatabaseID, PreviousSpec: spec, Spec: target, Generation: 2}
	obs, err := p.Update(ctx, req)
	if err != nil || obs.Status != managedpostgres.ProviderStatusReady || obs.Spec != target {
		t.Fatalf("resize = %+v, %v", obs, err)
	}
	if r := sched.resizes[len(sched.resizes)-1]; r.GetVcpuCount() != 2 || r.GetMemMib() != 1024 || r.GetVolumeBytes() != 4<<30 {
		t.Fatalf("resize request = %v", r)
	}
	// A repeat with the change applied asks schedd nothing new.
	before := len(sched.resizes)
	if _, err := p.Update(ctx, managedpostgres.UpdateRequest{ResourceID: testDatabaseID, PreviousSpec: target, Spec: target, Generation: 3}); err != nil || len(sched.resizes) != before {
		t.Fatalf("no-op update = %v, resizes %d -> %d", err, before, len(sched.resizes))
	}
	sched.resizePending = true
	back := managedpostgres.UpdateRequest{ResourceID: testDatabaseID, PreviousSpec: target, Spec: spec, Generation: 4}
	back.Spec.StorageLimitBytes = target.StorageLimitBytes
	if obs, err := p.Update(ctx, back); err != nil || obs.Status != managedpostgres.ProviderStatusPending {
		t.Fatalf("pending resize = %+v, %v", obs, err)
	}
	for name, mutate := range map[string]func(*managedpostgres.Spec){
		"shrink storage": func(s *managedpostgres.Spec) { s.StorageLimitBytes = 1 << 30 },
		"change major":   func(s *managedpostgres.Spec) { s.PostgresMajor = 16 },
		"change window":  func(s *managedpostgres.Spec) { s.RestoreWindowSeconds = 60 },
	} {
		bad := target
		mutate(&bad)
		if _, err := p.Update(ctx, managedpostgres.UpdateRequest{ResourceID: testDatabaseID, PreviousSpec: target, Spec: bad, Generation: 5}); !errors.Is(err, managedpostgres.ErrUnsupported) {
			t.Errorf("%s = %v, want ErrUnsupported", name, err)
		}
	}
}

// A described backend has the real backend's capabilities but reaches
// nothing: approval tooling can read it without schedd, a database or the
// credential key.
func TestDescribeFactoryReadsCapabilitiesAndReachesNothing(t *testing.T) {
	backend := managedpostgres.BackendConfig{Region: "eu-central", Settings: map[string]string{settingHostSuffix: "db.gregale.test", settingMaxRestore: "86400"}}
	described, err := DescribeFactory()(backend, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	real, _, _ := newTestProvider(t)
	cfg, err := ParseConfig(backend)
	if err != nil {
		t.Fatal(err)
	}
	real.cfg = cfg
	if !reflect.DeepEqual(described.Capabilities(), real.Capabilities()) {
		t.Fatalf("described %+v, real %+v", described.Capabilities(), real.Capabilities())
	}
	ctx := context.Background()
	if _, err := described.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: devSpec()}); !errors.Is(err, managedpostgres.ErrUnavailable) {
		t.Fatalf("provision through a described backend = %v, want ErrUnavailable", err)
	}
	if _, err := described.IssueCredentials(ctx, managedpostgres.CredentialRequest{ProviderResourceID: testDatabaseID, IdentityKey: "k", Access: managedpostgres.CredentialReadWrite}); err == nil {
		t.Fatal("a described backend issued credentials")
	}
}

// The production class runs a synchronous standby on a second node: schedd
// is asked for a replicated database, and the class reads back from it.
// Leaving or joining the class resizes in place and turns the standby off
// or on in the same request.
func TestProductionClassIsReplicated(t *testing.T) {
	p, sched, _ := newTestProvider(t)
	ctx := context.Background()
	spec := devSpec()
	spec.Class = managedpostgres.ClassProduction
	obs, err := p.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	if len(sched.provision) != 1 || !sched.provision[0].GetReplicated() || sched.provision[0].GetMemMib() != 2048 {
		t.Fatalf("schedd got %+v; want a replicated 2 GiB database", sched.provision)
	}
	if obs.Spec.Class != managedpostgres.ClassProduction {
		t.Fatalf("observed class %q", obs.Spec.Class)
	}
	burstable := spec
	burstable.Class = managedpostgres.ClassBurstable
	obs, err = p.Update(ctx, managedpostgres.UpdateRequest{ResourceID: testDatabaseID, PreviousSpec: spec, Spec: burstable})
	last := sched.resizes[len(sched.resizes)-1]
	if err != nil || obs.Spec.Class != managedpostgres.ClassBurstable || last.Replicated == nil || last.GetReplicated() || last.GetMemMib() != 1024 {
		t.Fatalf("production to burstable = %+v, %v (schedd got %+v)", obs.Spec, err, last)
	}
	obs, err = p.Update(ctx, managedpostgres.UpdateRequest{ResourceID: testDatabaseID, PreviousSpec: burstable, Spec: spec})
	last = sched.resizes[len(sched.resizes)-1]
	if err != nil || obs.Spec.Class != managedpostgres.ClassProduction || !last.GetReplicated() || last.GetMemMib() != 2048 {
		t.Fatalf("burstable to production = %+v, %v (schedd got %+v)", obs.Spec, err, last)
	}
	if !slices.Contains(p.Capabilities().ServiceClasses, managedpostgres.ClassProduction) {
		t.Fatal("capabilities omit the production class")
	}
}

// An import copies into the configured customer database as the schema
// owner, so the usual credentials reach it; the source travels to schedd
// and is never printed.
func TestImportCopiesIntoTheCustomerDatabaseAsItsOwner(t *testing.T) {
	p, sched, _ := newTestProvider(t)
	ctx := context.Background()
	if _, err := p.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: devSpec()}); err != nil {
		t.Fatal(err)
	}
	src := managedpostgres.ImportSource{Host: "ep-quiet-1.us-east-2.aws.neon.tech", Port: 5432, Database: "gregale", User: "gregale_mig_ab",
		Password: "never-printed", SkipExtensions: []string{"neon"}}
	const operationID = "0b0b8c1e-5f0a-4d36-9a7e-1c2d3e4f5a6b"
	got, err := p.Import(ctx, managedpostgres.ImportRequest{ResourceID: testDatabaseID, OperationID: operationID, Source: src})
	if err != nil || got.State != managedpostgres.ImportRunning {
		t.Fatalf("import = %+v, %v", got, err)
	}
	req := sched.imports[0]
	if req.GetTargetDatabase() != "gregale" || req.GetOwner() != schemaOwner || req.GetHost() != src.Host || req.GetPassword() != src.Password || req.GetOperationId() != operationID {
		t.Fatalf("schedd got %v", req)
	}
	if printed := fmt.Sprintf("%v %+v %#v", src, src, src); strings.Contains(printed, "never-printed") {
		t.Fatalf("source printed its password: %s", printed)
	}
	if got, err := p.ImportStatus(ctx, testDatabaseID); err != nil || got.State != managedpostgres.ImportRunning || got.SourceMajor != 16 {
		t.Fatalf("status = %+v, %v", got, err)
	}
	// A failed copy names the missing extensions, never anything else.
	sched.importState, sched.importMissing = "failed", []string{"timescaledb", "host=10.0.0.1"}
	if got, err := p.ImportStatus(ctx, testDatabaseID); err != nil || got.State != managedpostgres.ImportFailed || !slices.Equal(got.MissingExtensions, []string{"timescaledb"}) {
		t.Fatalf("failed status = %+v, %v", got, err)
	}
	// A target too small says how large it must be; nonsense is clamped.
	for reported, want := range map[int64]int64{12 << 30: 12 << 30, -1: 0} {
		sched.importState, sched.importRequired = "failed", reported
		if got, err := p.ImportStatus(ctx, testDatabaseID); err != nil || got.RequiredVolumeBytes != want {
			t.Fatalf("required volume of %d = %+v, %v; want %d", reported, got, err, want)
		}
	}
	sched.importState, sched.importMissing, sched.importRequired = "running", nil, 0
	if _, err := p.Import(ctx, managedpostgres.ImportRequest{ResourceID: testDatabaseID, OperationID: operationID, Source: managedpostgres.ImportSource{Host: "h", Port: 0}}); !errors.Is(err, managedpostgres.ErrInvalid) {
		t.Fatalf("no port = %v, want ErrInvalid", err)
	}
	// An activation's copy names its operation; without one there is no
	// lineage to keep.
	for _, id := range []string{"", "not-a-uuid", strings.ToUpper(operationID)} {
		if _, err := p.Import(ctx, managedpostgres.ImportRequest{ResourceID: testDatabaseID, OperationID: id, Source: src}); !errors.Is(err, managedpostgres.ErrInvalid) {
			t.Fatalf("operation id %q = %v, want ErrInvalid", id, err)
		}
	}
	if _, err := p.ImportStatus(ctx, "2b7d3c5e-8f43-4c7a-9d0e-5a1f2b3c4d5e"); !errors.Is(err, managedpostgres.ErrNotFound) {
		t.Fatalf("unknown database = %v, want ErrNotFound", err)
	}
}

// The health collector observes native databases from schedd's record,
// without waking them.
func TestObserveReadsTheRecordWithoutWaking(t *testing.T) {
	p, sched, _ := newTestProvider(t)
	ctx := context.Background()
	if _, err := p.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: devSpec()}); err != nil {
		t.Fatal(err)
	}
	admin := len(sched.admin)
	obs, err := p.Observe(ctx, testDatabaseID)
	if err != nil || obs.ProviderResourceID != testDatabaseID || obs.Status != managedpostgres.ProviderStatusReady || obs.ComputeState != managedpostgres.ComputeStateSuspended {
		t.Fatalf("observe = %+v, %v; want a ready, suspended database", obs, err)
	}
	if len(sched.admin) != admin {
		t.Fatal("observing ran SQL in the database")
	}
	if _, err := p.Observe(ctx, "2b7d3c5e-8f43-4c7a-9d0e-5a1f2b3c4d5e"); !errors.Is(err, managedpostgres.ErrNotFound) {
		t.Fatalf("unknown database = %v, want ErrNotFound", err)
	}
}

// A creation whose acknowledgement was lost is found again under the id
// its resource id derives, so the service can delete it and collect its
// usage; a restore must match its source.
func TestDiscoverRecoversAnUnacknowledgedCreation(t *testing.T) {
	p, _ := newPITRProvider(t)
	ctx := context.Background()
	spec := devSpec()
	spec.RestoreWindowSeconds = 86400
	if _, err := p.Discover(ctx, managedpostgres.ResourceDiscoveryRequest{ResourceID: testDatabaseID}); !errors.Is(err, managedpostgres.ErrNotFound) {
		t.Fatalf("discover before creation = %v, want ErrNotFound", err)
	}
	if _, err := p.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: spec}); err != nil {
		t.Fatal(err)
	}
	if id, err := p.Discover(ctx, managedpostgres.ResourceDiscoveryRequest{ResourceID: testDatabaseID}); err != nil || id != testDatabaseID {
		t.Fatalf("discover = %q, %v", id, err)
	}
	const target = "1b7d3c5e-8f43-4c7a-9d0e-5a1f2b3c4d5e"
	if _, err := p.Restore(ctx, managedpostgres.RestoreRequest{ResourceID: target, SourceResourceID: testDatabaseID, Spec: spec,
		PointInTime: time.Now().Add(-time.Minute), IdempotencyKey: "restore"}); err != nil {
		t.Fatal(err)
	}
	if id, err := p.Discover(ctx, managedpostgres.ResourceDiscoveryRequest{ResourceID: target, RestoreSourceResourceID: testDatabaseID}); err != nil || id != target {
		t.Fatalf("discover the restore = %q, %v", id, err)
	}
	for name, req := range map[string]managedpostgres.ResourceDiscoveryRequest{
		"restore as a plain database": {ResourceID: target},
		"another source":              {ResourceID: target, RestoreSourceResourceID: "2b7d3c5e-8f43-4c7a-9d0e-5a1f2b3c4d5e"},
		"plain database as a restore": {ResourceID: testDatabaseID, RestoreSourceResourceID: target},
	} {
		if _, err := p.Discover(ctx, req); !errors.Is(err, managedpostgres.ErrConflict) {
			t.Errorf("%s = %v, want ErrConflict", name, err)
		}
	}
	if _, err := p.Discover(ctx, managedpostgres.ResourceDiscoveryRequest{}); !errors.Is(err, managedpostgres.ErrInvalid) {
		t.Fatalf("empty request = %v", err)
	}
	// What the service does with it: delete by the discovered id.
	if res, err := p.Delete(ctx, managedpostgres.DeleteRequest{ResourceID: target, ProviderResourceID: target}); err != nil || !res.Done {
		t.Fatalf("delete = %+v, %v", res, err)
	}
	if _, err := p.Discover(ctx, managedpostgres.ResourceDiscoveryRequest{ResourceID: target, RestoreSourceResourceID: testDatabaseID}); !errors.Is(err, managedpostgres.ErrNotFound) {
		t.Fatalf("discover after delete = %v", err)
	}
}

func TestReplicaOnlyCredentialUsesStandbyEndpoint(t *testing.T) {
	p, scheduler, _ := newTestProvider(t)
	ctx := t.Context()
	spec := devSpec()
	if _, err := p.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: spec}); err != nil {
		t.Fatal(err)
	}
	req := managedpostgres.CredentialRequest{ProviderResourceID: testDatabaseID, IdentityKey: "strict-reader", Access: managedpostgres.CredentialReplicaOnly}
	if _, err := p.IssueCredentials(ctx, req); !errors.Is(err, managedpostgres.ErrUnsupported) {
		t.Fatalf("unreplicated database: %v", err)
	}

	scheduler.vms[testDatabaseID].Replicated = true
	material, err := p.IssueCredentials(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	want := managedpostgres.Endpoint{Role: managedpostgres.EndpointReplicaOnly, Host: testDatabaseID + "-replica-pooler.db.gregale.test", Port: 5432}
	if !strings.HasPrefix(material.Username, "gregale_replica_") || !slices.Equal(material.Endpoints, []managedpostgres.Endpoint{want}) {
		t.Fatal("standby-only credential has the wrong role or endpoint")
	}
	sql := scheduler.admin[len(scheduler.admin)-1]
	if !strings.Contains(sql, "GRANT SELECT ON ALL TABLES") || strings.Contains(sql, "INSERT") {
		t.Fatal("standby-only credential does not receive read-only table privileges")
	}
}
