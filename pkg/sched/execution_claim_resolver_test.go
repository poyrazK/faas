package sched

// adr: 171 — claim resolution keeps tenant payload opaque while selecting a
// trusted plan, node, machine shape, and sanitized runtime snapshot.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestExecutionClaimResolverBuildsPayloadFreeRestoreEnvelope(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "claim-resolver@example.com", api.PlanPro)
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	request := api.CreateExecutionRequest{
		Runtime: api.ExecutionRuntimeNode22,
		Source:  "export default async function main(input) { return input }",
		Limits: &api.ExecutionLimitRequest{
			TimeoutMS: 5000, MemoryMB: 128, CPUMillicores: 250, EphemeralDiskMB: 64, MaxOutputBytes: 1024,
		},
	}
	resolved, problem := request.Resolve(account.Plan)
	if problem != nil {
		t.Fatalf("Resolve: %v", problem)
	}
	admitted := time.Now().UTC()
	created, err := store.CreateExecution(ctx, state.CreateExecutionParams{
		AccountID: account.ID, Request: resolved, SourceBytes: len(request.Source), InputBytes: 0,
		AdmittedAt: admitted, DeadlineAt: admitted.Add(5 * time.Second),
		SealedPayload: []byte("caller-source-and-input-must-stay-opaque"), PayloadKID: "execution-kid",
	})
	if err != nil {
		t.Fatalf("CreateExecution: %v", err)
	}
	claim, err := store.ClaimExecution(ctx, "schedd-test", admitted, time.Second)
	if err != nil {
		t.Fatalf("ClaimExecution: %v", err)
	}
	claim.OutboundIntegrationIDs = []string{"11111111-1111-4111-8111-111111111111"}

	artifacts := StaticExecutionRuntimeArtifacts{
		api.ExecutionRuntimeNode22: {
			Architecture:        archAMD64,
			KernelDigest:        strings.Repeat("a", 64),
			GuestExecutorDigest: strings.Repeat("b", 64),
			BaseImageDigest:     strings.Repeat("c", 64),
			KernelKey:           "kernel/1.10.0",
			BaseKey:             "base/runner-node22-amd64.ext4",
			LayerKey:            "execution/node22-amd64.ext4",
			FCVersion:           "1.10.0",
		},
	}
	identity := RuntimeSnapshotIdentity{FCVersion: "1.10.0",
		Runtime:             api.ExecutionRuntimeNode22,
		Architecture:        archAMD64,
		KernelDigest:        strings.Repeat("a", 64),
		GuestExecutorDigest: strings.Repeat("b", 64),
		BaseImageDigest:     strings.Repeat("c", 64),
		MemoryMB:            128,
		EphemeralDiskMB:     64,
		FormatVersion:       CurrentRuntimeSnapshotFormatVersion,
	}
	index := NewMemoryRuntimeSnapshotIndex()
	if err := index.Publish(RuntimeSnapshot{
		Identity: identity, StorageKey: "execution-snapshots/node22-amd64/mem", SnapshotDigest: strings.Repeat("d", 64),
		MemBytes: 128 << 20, VMStateBytes: 4096, Sanitized: true, PayloadFree: true,
		State: RuntimeSnapshotReady, CreatedAt: admitted,
	}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	catalog := NewRuntimeSnapshotCatalog(index, runtimeSnapshotVerifierFunc(func(context.Context, RuntimeSnapshot) error { return nil }))
	resolver := NewExecutionClaimResolver(store, catalog, artifacts, "node-a")
	got, err := resolver.ResolveExecutionClaim(ctx, claim)
	if err != nil {
		t.Fatalf("ResolveExecutionClaim: %v", err)
	}
	if got.ID != created.ID || got.AccountID != account.ID || got.NodeID != "node-a" || got.Plan != api.PlanPro {
		t.Fatalf("identity = %+v", got)
	}
	if got.KernelKey != "kernel/1.10.0" || got.BaseKey != "base/runner-node22-amd64.ext4" || got.LayerKey != "execution/node22-amd64.ext4" {
		t.Fatalf("artifact keys = %+v", got)
	}
	if got.VcpuCount != 1 || got.MemSizeMiB != 128 || got.CPUMillicores != 250 { // a 128 MB execution has its size's one vCPU
		t.Fatalf("machine shape = %+v", got)
	}
	// Amendment 14: off by default, and only a Run below one CPU has a boost.
	if got.StartupCPUBoost {
		t.Fatal("the start-up CPU boost is on without its switch")
	}
	resolver.WithStartupCPUBoost(true)
	for millicores, want := range map[int]bool{250: true, 500: true, api.DefaultAppCPUMillicores: false} {
		sized := claim
		sized.Limits.CPUMillicores = millicores
		if boosted, err := resolver.ResolveExecutionClaim(ctx, sized); err != nil || boosted.StartupCPUBoost != want {
			t.Fatalf("%d millicores: boost %t, %v; want %t", millicores, boosted.StartupCPUBoost, err, want)
		}
	}
	if claim.LeaseToken == nil || got.LeaseToken != *claim.LeaseToken || len(got.OutboundIntegrationIDs) != 1 ||
		got.OutboundIntegrationIDs[0] != "11111111-1111-4111-8111-111111111111" {
		t.Fatalf("outbound metadata = lease %q, integrations %v", got.LeaseToken, got.OutboundIntegrationIDs)
	}
	if !got.Snapshot.Networkless || got.Snapshot.StorageKey != "execution-snapshots/node22-amd64/mem" ||
		got.Snapshot.VMStateStorageKey != "execution-snapshots/node22-amd64/vmstate" || got.Snapshot.FCVersion != "1.10.0" {
		t.Fatalf("snapshot = %+v", got.Snapshot)
	}
	if string(claim.SealedPayload) != "caller-source-and-input-must-stay-opaque" {
		t.Fatal("claim payload was mutated while resolving machine metadata")
	}

	// adr: 20261224160000 — the same shape with an allowlist never takes the
	// networkless template; it cold boots with its names.
	claim.NetworkMode, claim.NetworkAllow = api.ExecutionNetworkAllowlist, []string{"api.example.com"}
	got, err = resolver.ResolveExecutionClaim(ctx, claim)
	if err != nil {
		t.Fatalf("ResolveExecutionClaim(allowlist): %v", err)
	}
	if got.Snapshot != (SnapshotRef{}) || got.NetworkMode != api.ExecutionNetworkAllowlist || len(got.NetworkAllow) != 1 || got.NetworkAllow[0] != "api.example.com" {
		t.Fatalf("allowlist = %+v, names %v, snapshot %+v; want its names and a cold boot", got.NetworkMode, got.NetworkAllow, got.Snapshot)
	}
	// Amendment 1: with a networked template published, only the allowlist
	// Run takes it.
	networked := identity
	networked.FormatVersion = NetworkedRuntimeSnapshotFormatVersion
	if err := index.Publish(RuntimeSnapshot{
		Identity: networked, StorageKey: "execution-snapshots/node22-amd64-net/mem", SnapshotDigest: strings.Repeat("e", 64),
		MemBytes: 128 << 20, VMStateBytes: 4096, Sanitized: true, PayloadFree: true,
		State: RuntimeSnapshotReady, CreatedAt: admitted,
	}); err != nil {
		t.Fatalf("Publish(networked): %v", err)
	}
	got, err = resolver.ResolveExecutionClaim(ctx, claim)
	if err != nil || got.Snapshot.Networkless || got.Snapshot.StorageKey != "execution-snapshots/node22-amd64-net/mem" {
		t.Fatalf("allowlist with a networked template = %+v, %v", got.Snapshot, err)
	}
	plain := claim
	plain.NetworkMode, plain.NetworkAllow = api.ExecutionNetworkNone, nil
	if got, err := resolver.ResolveExecutionClaim(ctx, plain); err != nil || !got.Snapshot.Networkless || got.Snapshot.StorageKey != "execution-snapshots/node22-amd64/mem" {
		t.Fatalf("plain Run beside a networked template = %+v, %v", got.Snapshot, err)
	}
	claim.NetworkMode = api.ExecutionNetworkNone
	if _, err := resolver.ResolveExecutionClaim(ctx, claim); !errors.Is(err, ErrExecutionClaimInvalid) {
		t.Fatalf("names without the mode resolved: %v", err)
	}
}

func TestExecutionClaimResolverMissingSnapshotColdBootsSameIdentity(t *testing.T) {
	ctx := context.Background()
	store, account, executions, _ := newExecutionCoordinatorFixture(t, 1, 5000)
	claim, err := store.ClaimExecution(ctx, "schedd-test", time.Now().UTC(), time.Second)
	if err != nil {
		t.Fatalf("ClaimExecution: %v", err)
	}
	resolver := NewExecutionClaimResolver(store, NewRuntimeSnapshotCatalog(NewMemoryRuntimeSnapshotIndex(), nil), StaticExecutionRuntimeArtifacts{
		api.ExecutionRuntimeNode22: {
			Architecture: archAMD64, KernelDigest: strings.Repeat("a", 64), GuestExecutorDigest: strings.Repeat("b", 64), BaseImageDigest: strings.Repeat("c", 64),
			KernelKey: "kernel/1.10.0", BaseKey: "base/runner-node22-amd64.ext4", LayerKey: "execution/node22-amd64.ext4", FCVersion: "1.10.0",
		},
	}, "node-a")
	got, err := resolver.ResolveExecutionClaim(ctx, claim)
	if err != nil {
		t.Fatalf("ResolveExecutionClaim: %v", err)
	}
	if got.Snapshot != (SnapshotRef{}) {
		t.Fatalf("snapshot = %+v, want cold boot", got.Snapshot)
	}
	if got.ID != executions[0].ID || got.AccountID != account.ID {
		t.Fatalf("identity = %+v", got)
	}
}

func TestExecutionClaimResolverRequiresNodeAndTrustedArtifacts(t *testing.T) {
	store, _, _, _ := newExecutionCoordinatorFixture(t, 1, 5000)
	claim, err := store.ClaimExecution(context.Background(), "schedd-test", time.Now().UTC(), time.Second)
	if err != nil {
		t.Fatalf("ClaimExecution: %v", err)
	}
	if _, err := NewExecutionClaimResolver(store, nil, nil, "node-a").ResolveExecutionClaim(context.Background(), claim); !errors.Is(err, ErrExecutionClaimResolverUnwired) {
		t.Fatalf("missing dependencies error = %v, want ErrExecutionClaimResolverUnwired", err)
	}
	if _, err := NewExecutionClaimResolver(store, nil, StaticExecutionRuntimeArtifacts{}, "").ResolveExecutionClaim(context.Background(), claim); !errors.Is(err, ErrExecutionClaimResolverUnwired) {
		t.Fatalf("missing node error = %v, want ErrExecutionClaimResolverUnwired", err)
	}
}

// Spec §4.7: a suspended account's compute is parked. An execution queued
// before the suspension must fail without booting a VM; past_due accounts
// keep running work because their apps keep serving.
func TestExecutionCoordinatorRefusesSuspendedAccountClaims(t *testing.T) {
	for _, tc := range []struct {
		status      state.AccountStatus
		wantRestore bool
	}{
		{state.AccountPastDue, true},
		{state.AccountSuspended, false},
		{state.AccountDeletedPending, false},
	} {
		t.Run(string(tc.status), func(t *testing.T) {
			ctx := context.Background()
			store, account, executions, _ := newExecutionCoordinatorFixture(t, 1, 5000)
			if err := store.UpdateAccountStatus(ctx, account.ID, tc.status); err != nil {
				t.Fatal(err)
			}
			restored := false
			backend := executionBackendFunc(func(context.Context, ExecutionRestoreRequest) (ExecutionSession, error) {
				restored = true
				return executionSessionFuncs{
					execute: func(context.Context, ExecutionPayload) (ExecutionOutcome, error) {
						return ExecutionOutcome{Status: api.ExecutionStatusSucceeded}, nil
					},
					destroy: func(context.Context) error { return nil },
				}, nil
			})
			resolver := NewExecutionClaimResolver(store, NewRuntimeSnapshotCatalog(NewMemoryRuntimeSnapshotIndex(), nil), StaticExecutionRuntimeArtifacts{
				api.ExecutionRuntimeNode22: {
					Architecture: archAMD64, KernelDigest: strings.Repeat("a", 64), GuestExecutorDigest: strings.Repeat("b", 64), BaseImageDigest: strings.Repeat("c", 64),
					KernelKey: "kernel/1.10.0", BaseKey: "base/runner-node22-amd64.ext4", LayerKey: "execution/node22-amd64.ext4", FCVersion: "1.10.0",
				},
			}, "node-a")
			coordinator := NewExecutionCoordinator(store, backend, executionCoordinatorTestConfig(), nil).WithClaimResolver(resolver)
			if processed, err := coordinator.ProcessNext(ctx); err != nil || !processed {
				t.Fatalf("ProcessNext = %v, %v", processed, err)
			}
			if restored != tc.wantRestore {
				t.Fatalf("restore called = %v, want %v", restored, tc.wantRestore)
			}
			row, err := store.ExecutionByID(ctx, account.ID, executions[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.wantRestore && (row.Status != api.ExecutionStatusFailed || row.FailureCode == nil || *row.FailureCode != accountInactiveFailureCode) {
				t.Fatalf("execution = %s/%v, want failed/%s", row.Status, row.FailureCode, accountInactiveFailureCode)
			}
		})
	}
}
