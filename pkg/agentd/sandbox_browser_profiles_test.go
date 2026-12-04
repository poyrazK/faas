// adr: 20261128180713 §2 — a browser session holding a profile names it
// to vmmd at start; agentd reserves a read_write session's save within the
// quota and the plan's profile size, makes the written save the profile's
// current generation with its sealed key, refuses a read_only session's
// save, and sweeps the generation a save replaced.
package agentd_test

import (
	"context"
	"testing"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/crashcrypt"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// profileSave plays two profile saves that succeed.
func (f *fakeSandboxSchedd) profileSave(stream scheddpb.Schedd_RunSandboxServer) error {
	for _, id := range []string{"p1", "p2"} {
		if err := stream.Send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_PersistRequested{
			PersistRequested: &scheddpb.SandboxRunPersistRequested{RequestId: id, Kind: "browser_profile"}}}); err != nil {
			return err
		}
		frame, err := stream.Recv()
		if err != nil {
			return err
		}
		answer := persistAnswer{grant: frame.GetPersistGrant()}
		if g := answer.grant; g != nil && len(g.GetRefusal()) == 0 {
			if err := stream.Send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_PersistDone{PersistDone: &scheddpb.SandboxRunPersistDone{
				RequestId: g.GetRequestId(), SnapshotId: g.GetSnapshotId(), Bytes: 256, Sha256: sha, SealedKey: []byte("sealed-" + id)}}}); err != nil {
				return err
			}
			if frame, err = stream.Recv(); err != nil {
				return err
			}
			answer.recorded = frame.GetPersistRecorded()
		}
		f.mu.Lock()
		f.persists = append(f.persists, answer)
		f.mu.Unlock()
	}
	return nil
}

func queueProfileSandbox(t *testing.T, s *agentstore.Store, mode string) string {
	t.Helper()
	sb, err := s.CreateSandbox(context.Background(), agentstore.SandboxAdmission{AccountID: account, Kind: "ephemeral", Preset: "codex",
		RAMMB: 1024, NetworkMode: "web", IdleTimeoutSec: 600, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100, Browser: true,
		BrowserProfile: &agentstore.BrowserProfileClaim{Name: "shop", Mode: mode, Max: 5}})
	if err != nil {
		t.Fatal(err)
	}
	return sb.ID
}

func TestBrowserProfileSavesAreRecorded(t *testing.T) {
	pool, store := openStore(t)
	id := queueProfileSandbox(t, store, agentstore.BrowserProfileReadWrite)
	fake := &fakeSandboxSchedd{scripts: map[string]string{id: "profile-save"}}
	artifacts := &memStore{blob: map[string][]byte{}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: artifacts})
	done := holdSandbox(t, sbx)
	waitFor(t, "two profile saves", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return len(fake.persists) == 2
	})
	fake.mu.Lock()
	start := fake.starts[0]
	first, second := fake.persists[0], fake.persists[1]
	fake.mu.Unlock()
	// A load is bounded by the largest plan's profile size (a downgrade
	// never makes a saved profile unloadable).
	scale := api.PlanScale.PlanIndex()
	if p := start.GetBrowserProfile(); p == nil || p.GetMode() != agentstore.BrowserProfileReadWrite || p.GetStorageKey() != "" ||
		p.GetMaxBytes() != int64(api.SandboxBrowserProfileMaxMB[scale])<<20 {
		t.Fatalf("start's profile %v; want a read_write profile never saved", p)
	}
	prof, err := store.SessionBrowserProfile(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []persistAnswer{first, second} {
		if g := a.grant; len(g.GetRefusal()) > 0 || g.GetStorageKey() != agentstore.BrowserProfileSaveKey(account, prof.ProfileID, g.GetSnapshotId()) ||
			!a.recorded.GetRecorded() {
			t.Fatalf("save %v %v", a.grant, a.recorded)
		}
	}
	if prof.Generation != 2 || prof.StorageKey != second.grant.GetStorageKey() || string(prof.SealedKey) != "sealed-p2" || prof.Bytes != 256 {
		t.Fatalf("profile after two saves %+v", prof)
	}
	// The first generation is swept with its sealed archive, once a
	// session that started on it can no longer be reading it.
	artifacts.blob[first.grant.GetStorageKey()+crashcrypt.Suffix] = []byte("old")
	if err := sbx.SweepOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := artifacts.blob[first.grant.GetStorageKey()+crashcrypt.Suffix]; !ok {
		t.Fatal("a just-replaced generation's archive was swept")
	}
	if _, err := pool.Exec(context.Background(),
		`UPDATE sandbox_browser_profile_saves SET created_at=now()-interval '2 hours' WHERE state='old'`); err != nil {
		t.Fatal(err)
	}
	if err := sbx.SweepOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := artifacts.blob[first.grant.GetStorageKey()+crashcrypt.Suffix]; ok {
		t.Fatal("the replaced generation's archive was not swept")
	}
	if _, err := store.CloseSandbox(context.Background(), account, id); err != nil {
		t.Fatal(err)
	}
	<-done
}

func TestReadOnlyProfileSaveIsRefused(t *testing.T) {
	_, store := openStore(t)
	id := queueProfileSandbox(t, store, agentstore.BrowserProfileReadOnly)
	fake := &fakeSandboxSchedd{scripts: map[string]string{id: "profile-save"}}
	done := holdSandbox(t, newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: &memStore{blob: map[string][]byte{}}}))
	waitFor(t, "two refusals", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return len(fake.persists) == 2
	})
	fake.mu.Lock()
	refused := fake.persists[0]
	fake.mu.Unlock()
	if len(refused.grant.GetRefusal()) == 0 {
		t.Fatalf("a read_only session's save was granted: %v", refused.grant)
	}
	if _, err := store.CloseSandbox(context.Background(), account, id); err != nil {
		t.Fatal(err)
	}
	<-done
}

// agentdTestOrg is an organization's resource namespace on the Scale plan.
const agentdTestOrg = "99999999-9999-9999-9999-999999999999"

// adr: 20261203195815 §1 — a session holding an organization's profile
// saves it against the organization: under its namespace's key and within
// its plan.
func TestOrgBrowserProfileSavesAgainstTheOrganization(t *testing.T) {
	_, store := openStore(t)
	if _, err := store.CreateBrowserProfile(context.Background(), agentdTestOrg, "crm", 5); err != nil {
		t.Fatal(err)
	}
	sb, err := store.CreateSandbox(context.Background(), agentstore.SandboxAdmission{AccountID: account, Kind: "ephemeral", Preset: "codex",
		RAMMB: 1024, NetworkMode: "web", IdleTimeoutSec: 600, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100, Browser: true,
		BrowserProfile: &agentstore.BrowserProfileClaim{OwnerID: agentdTestOrg, Name: "crm", Mode: agentstore.BrowserProfileReadWrite}})
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeSandboxSchedd{scripts: map[string]string{sb.ID: "profile-save"}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: &memStore{blob: map[string][]byte{}}})
	done := holdSandbox(t, sbx)
	waitFor(t, "two profile saves", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return len(fake.persists) == 2
	})
	prof, err := store.SessionBrowserProfile(context.Background(), sb.ID)
	if err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	grant := fake.persists[0].grant
	start := fake.starts[0]
	fake.mu.Unlock()
	// vmmd checks a saved archive against the owner agentd names.
	if p := start.GetBrowserProfile(); p == nil || p.GetOwnerId() != agentdTestOrg {
		t.Fatalf("start's profile %v; want the organization as its owner", p)
	}
	scale := api.PlanScale.PlanIndex()
	if len(grant.GetRefusal()) > 0 || grant.GetStorageKey() != agentstore.BrowserProfileSaveKey(agentdTestOrg, prof.ProfileID, grant.GetSnapshotId()) ||
		grant.GetMaxBytes() != int64(api.SandboxBrowserProfileMaxMB[scale])<<20 {
		t.Fatalf("an organization profile's save grant %v", grant)
	}
	if _, err := store.CloseSandbox(context.Background(), account, sb.ID); err != nil {
		t.Fatal(err)
	}
	<-done
}
