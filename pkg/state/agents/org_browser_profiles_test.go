// adr: 20261203195815 §1–2, §4 — an organization's browser profile is
// created explicitly within the organization's profiles; sessions of two
// members name it, never create it, and share one writer; a session holding
// it reads the organization as the owner whose plan bounds its saves;
// a saved one leaves storage metering working; deleting the organization
// asks for its profiles to be swept; and a session's own action cap stops the HTTP API at it and carries to its
// forks.
package agents_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func orgProfileSession(t *testing.T, s *agents.Store, accountID, name, mode string) (agents.Sandbox, error) {
	t.Helper()
	return s.CreateSandbox(context.Background(), sandboxAdmission(agents.SandboxAdmission{AccountID: accountID, Browser: true,
		BrowserProfile: &agents.BrowserProfileClaim{OwnerID: testOrg, Name: name, Mode: mode, Max: 2}}))
}

func TestOrgBrowserProfiles(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	if _, err := orgProfileSession(t, s, account, "crm", agents.BrowserProfileReadWrite); !errors.Is(err, agents.ErrBrowserProfileNotFound) {
		t.Fatalf("a session naming a missing org profile = %v", err)
	}
	if _, err := s.CreateBrowserProfile(ctx, testOrg, "crm", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateBrowserProfile(ctx, testOrg, "crm", 5); !errors.Is(err, agents.ErrBrowserProfileExists) {
		t.Fatalf("a taken name = %v", err)
	}
	var limit *agents.LimitError
	if _, err := s.CreateBrowserProfile(ctx, testOrg, "erp", 1); !errors.As(err, &limit) || limit.Max != 1 {
		t.Fatalf("past the organization's profiles = %v", err)
	}
	writer, err := orgProfileSession(t, s, account, "crm", agents.BrowserProfileReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	var inUse *agents.BrowserProfileInUseError
	if _, err := orgProfileSession(t, s, other, "crm", agents.BrowserProfileReadWrite); !errors.As(err, &inUse) || inUse.SessionID != writer.ID {
		t.Fatalf("another member's second writer = %v", err)
	}
	reader, err := orgProfileSession(t, s, other, "crm", agents.BrowserProfileReadOnly)
	if err != nil {
		t.Fatalf("another member's reader: %v", err)
	}
	got, err := s.SessionBrowserProfile(ctx, writer.ID)
	if err != nil || got.OwnerID != testOrg || got.OwnerPlan != "scale" {
		t.Fatalf("writer's profile owner %+v, %v", got, err)
	}
	// The organization's profile is not the member's own.
	if mine, err := s.BrowserProfiles(ctx, account, 10); err != nil || len(mine) != 0 {
		t.Fatalf("the member's own profiles %+v, %v", mine, err)
	}
	if org, err := s.BrowserProfiles(ctx, testOrg, 10); err != nil || len(org) != 1 || org[0].InUseBy != writer.ID {
		t.Fatalf("the organization's profiles %+v, %v", org, err)
	}
	// A save reserves against the organization.
	save, err := s.ReserveBrowserProfileSave(ctx, agents.BrowserProfileSaveReservation{SaveID: "5a5a5a5a-0000-4000-8000-000000000001",
		AccountID: got.OwnerID, ProfileID: got.ProfileID, SandboxID: writer.ID, MaxBytes: 1 << 20, QuotaBytes: 1 << 30})
	if err != nil || save.StorageKey != agents.BrowserProfileSaveKey(testOrg, got.ProfileID, save.ID) {
		t.Fatalf("save %+v, %v", save, err)
	}
	if err := s.DeleteBrowserProfile(ctx, testOrg, "crm"); !errors.As(err, &inUse) {
		t.Fatalf("delete while held = %v", err)
	}
	// A saved organization profile does not stop the hourly storage
	// metering, which keys accounts.
	if _, err := pool.Exec(ctx, "UPDATE sandbox_browser_profiles SET storage_key=$2, bytes=1024, generation=1, sealed_key='\\x01', sha256=repeat('a', 64) WHERE id=$1", got.ProfileID,
		save.StorageKey); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordSandboxStorageHour(ctx, time.Now(), nil); err != nil {
		t.Fatalf("storage metering with a saved organization profile: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='closed', closed_at=now() WHERE id IN ($1, $2)`, writer.ID, reader.ID); err != nil {
		t.Fatal(err)
	}
	// Deleting the organization asks for its profiles to be swept.
	if _, err := pool.Exec(ctx, `DELETE FROM orgs WHERE id=$1`, testOrg); err != nil {
		t.Fatal(err)
	}
	var deleting bool
	if err := pool.QueryRow(ctx, `SELECT delete_requested_at IS NOT NULL FROM sandbox_browser_profiles WHERE account_id=$1`, testOrg).
		Scan(&deleting); err != nil || !deleting {
		t.Fatalf("after the organization was deleted: deleting %v, %v", deleting, err)
	}
}

func TestSessionActionCap(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	sb, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Browser: true, MaxActions: 2}))
	if err != nil {
		t.Fatal(err)
	}
	for i, key := range []string{"k1", "k2", "k3"} {
		_, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "snapshot", agents.SandboxActionArgs{}, key, 500)
		if want := i < 2; want != (err == nil) {
			t.Fatalf("action %d under a cap of 2 = %v", i+1, err)
		}
		if i == 2 && !errors.Is(err, agents.ErrSandboxActionsFull) {
			t.Fatalf("the third action = %v, want ErrSandboxActionsFull", err)
		}
	}
	// A fork keeps its source's cap.
	if _, err := pool.Exec(ctx, "UPDATE sandbox_sessions SET state='ready' WHERE id=$1", sb.ID); err != nil {
		t.Fatal(err)
	}
	forks, err := s.ForkSandbox(ctx, agents.SandboxForkAdmission{AccountID: account, SourceID: sb.ID, Count: 1, Kind: sb.Kind,
		ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100, PersistentMax: 10})
	if err != nil {
		t.Fatal(err)
	}
	var forkCap *int32
	if err := pool.QueryRow(ctx, "SELECT max_actions FROM sandbox_sessions WHERE id=$1", forks[0].ID).Scan(&forkCap); err != nil {
		t.Fatal(err)
	}
	if forkCap == nil || *forkCap != 2 {
		t.Fatalf("fork max_actions = %v, want its source's 2", forkCap)
	}
	// The plan's cap still holds when it is the lower.
	sb, err = s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Browser: true, MaxActions: 50}))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "snapshot", agents.SandboxActionArgs{}, "a", 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "snapshot", agents.SandboxActionArgs{}, "b", 1); !errors.Is(err, agents.ErrSandboxActionsFull) {
		t.Fatalf("past the plan's cap = %v", err)
	}
}
