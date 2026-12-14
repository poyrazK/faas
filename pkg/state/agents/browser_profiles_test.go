// adr: 20261128180713 §2 — a session's browser profile is created on first
// use within the plan's profiles; at most one live session holds it
// read_write while any number read it; a save reserves within the quota
// workspaces share and becomes the current generation, keeping the one it
// replaced as an old save to sweep; a held profile is never deleted.
package agents_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func profileSession(t *testing.T, s *agents.Store, name, mode string) (agents.Sandbox, error) {
	t.Helper()
	return s.CreateSandbox(context.Background(), sandboxAdmission(agents.SandboxAdmission{Browser: true,
		BrowserProfile: &agents.BrowserProfileClaim{Name: name, Mode: mode, Max: 2}}))
}

func TestBrowserProfileHolders(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	writer, err := profileSession(t, s, "shop", agents.BrowserProfileReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	var inUse *agents.BrowserProfileInUseError
	if _, err := profileSession(t, s, "shop", agents.BrowserProfileReadWrite); !errors.As(err, &inUse) || inUse.SessionID != writer.ID {
		t.Fatalf("a second writer = %v", err)
	}
	reader, err := profileSession(t, s, "shop", agents.BrowserProfileReadOnly)
	if err != nil {
		t.Fatalf("a reader beside the writer: %v", err)
	}
	if got, err := s.SessionBrowserProfile(ctx, reader.ID); err != nil || got.Mode != agents.BrowserProfileReadOnly || got.StorageKey != "" {
		t.Fatalf("reader's profile %+v, %v", got, err)
	}
	if _, err := profileSession(t, s, "bank", agents.BrowserProfileReadOnly); err != nil {
		t.Fatal(err)
	}
	var limit *agents.LimitError
	if _, err := profileSession(t, s, "third", agents.BrowserProfileReadOnly); !errors.As(err, &limit) || limit.Limit != "SandboxBrowserProfilesMax" {
		t.Fatalf("past the plan's profiles = %v", err)
	}
	list, err := s.BrowserProfiles(ctx, account, 10)
	if err != nil || len(list) != 2 || list[1].Name != "shop" || list[1].InUseBy != writer.ID {
		t.Fatalf("profiles %+v, %v", list, err)
	}
	if err := s.DeleteBrowserProfile(ctx, account, "shop"); !errors.As(err, &inUse) {
		t.Fatalf("delete while held = %v", err)
	}
	// Once the writer ends, another session may write it.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='closed', closed_at=now() WHERE id=$1`, writer.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := profileSession(t, s, "shop", agents.BrowserProfileReadWrite); err != nil {
		t.Fatalf("a writer after the first ended: %v", err)
	}
	if err := s.DeleteBrowserProfile(ctx, account, "nope"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("delete unknown = %v", err)
	}
}

// TestDesktopProfileKinds: desktop profiles (ADR-20261124075005 amendment
// 10) are rows of their own kind, counted, listed and deleted apart from
// browser profiles, with names both kinds share.
func TestDesktopProfileKinds(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	desktop := func(name string) (agents.Sandbox, error) {
		return s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{DesktopResolution: "1024x768",
			BrowserProfile: &agents.BrowserProfileClaim{Name: name, Mode: agents.BrowserProfileReadWrite, Kind: agents.ProfileKindDesktop, Max: 1}}))
	}
	if _, err := profileSession(t, s, "shop", agents.BrowserProfileReadOnly); err != nil {
		t.Fatal(err)
	}
	sb, err := desktop("work")
	if err != nil {
		t.Fatalf("a desktop profile beside a browser one, each within its own count: %v", err)
	}
	if got, err := s.SessionBrowserProfile(ctx, sb.ID); err != nil || got.Kind != agents.ProfileKindDesktop {
		t.Fatalf("desktop session's profile %+v, %v", got, err)
	}
	var kind *agents.ProfileKindError
	var pe *agents.ProfileError
	if _, err := desktop("shop"); !errors.As(err, &kind) || kind.Kind != agents.ProfileKindBrowser || !errors.As(err, &pe) ||
		pe.Kind != agents.ProfileKindDesktop {
		t.Fatalf("a desktop session naming a browser profile = %v", err)
	}
	if _, err := profileSession(t, s, "work", agents.BrowserProfileReadOnly); !errors.As(err, &kind) || kind.Kind != agents.ProfileKindDesktop {
		t.Fatalf("a browser session naming a desktop profile = %v", err)
	}
	var limit *agents.LimitError
	if _, err := desktop("home"); !errors.As(err, &limit) || limit.Limit != "SandboxDesktopProfilesMax" {
		t.Fatalf("past the plan's desktop profiles = %v", err)
	}
	if list, err := s.Profiles(ctx, account, agents.ProfileKindDesktop, 10); err != nil || len(list) != 1 || list[0].Name != "work" ||
		list[0].InUseBy != sb.ID {
		t.Fatalf("desktop profiles %+v, %v", list, err)
	}
	if list, err := s.BrowserProfiles(ctx, account, 10); err != nil || len(list) != 1 || list[0].Name != "shop" {
		t.Fatalf("browser profiles %+v, %v", list, err)
	}
	if err := s.DeleteProfile(ctx, account, agents.ProfileKindDesktop, "shop"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("a desktop delete of a browser profile = %v", err)
	}
	var inUse *agents.BrowserProfileInUseError
	if err := s.DeleteProfile(ctx, account, agents.ProfileKindDesktop, "work"); !errors.As(err, &inUse) || !errors.As(err, &pe) ||
		pe.Kind != agents.ProfileKindDesktop {
		t.Fatalf("delete a held desktop profile = %v", err)
	}
}

func TestBrowserProfileSaves(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	sb, err := profileSession(t, s, "shop", agents.BrowserProfileReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	prof, err := s.SessionBrowserProfile(ctx, sb.ID)
	if err != nil {
		t.Fatal(err)
	}
	save := func(max, quota int64) (agents.BrowserProfileSave, error) {
		return s.ReserveBrowserProfileSave(ctx, agents.BrowserProfileSaveReservation{SaveID: uuid.NewString(), AccountID: account,
			ProfileID: prof.ProfileID, SandboxID: sb.ID, MaxBytes: max, QuotaBytes: quota})
	}
	// Workspaces and profiles share the quota.
	if _, err := reserve(t, s, sb.ID, 300, 1000, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	first, err := save(600, 1000)
	if err != nil || first.ReservedBytes != 600 || first.StorageKey != agents.BrowserProfileSaveKey(account, prof.ProfileID, first.ID) {
		t.Fatalf("first save %+v, %v", first, err)
	}
	if second, err := save(600, 1000); err != nil || second.ReservedBytes != 100 {
		t.Fatalf("second save %+v, %v", second, err)
	}
	var limit *agents.LimitError
	if _, err := save(600, 1000); !errors.As(err, &limit) || limit.Limit != "SandboxSnapshotBytesPerAccount" {
		t.Fatalf("over quota = %v", err)
	}
	if err := s.CompleteBrowserProfileSave(ctx, first.ID, sb.ID, 601, digest, []byte("sealed")); !errors.Is(err, agents.ErrBrowserProfileSaveGone) {
		t.Fatalf("over its reservation = %v", err)
	}
	if err := s.CompleteBrowserProfileSave(ctx, first.ID, sb.ID, 50, digest, []byte("sealed-1")); err != nil {
		t.Fatal(err)
	}
	got, err := s.SessionBrowserProfile(ctx, sb.ID)
	if err != nil || got.Generation != 1 || got.StorageKey != first.StorageKey || string(got.SealedKey) != "sealed-1" || got.Bytes != 50 {
		t.Fatalf("after the first save %+v, %v", got, err)
	}
	if err := s.CompleteBrowserProfileSave(ctx, first.ID, sb.ID, 50, digest, []byte("sealed-1")); !errors.Is(err, agents.ErrBrowserProfileSaveGone) {
		t.Fatalf("a save completed twice = %v", err)
	}
	// A second generation keeps the first as an old save for the sweep.
	third, err := save(600, 10_000)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteBrowserProfileSave(ctx, third.ID, sb.ID, 70, digest, []byte("sealed-2")); err != nil {
		t.Fatal(err)
	}
	// A session that started on the first may still be reading it.
	if due, err := s.SweepableBrowserProfileSaves(ctx, time.Hour, 10); err != nil || len(due) != 0 {
		t.Fatalf("a just-replaced generation is sweepable: %+v, %v", due, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_browser_profile_saves SET created_at=now()-interval '2 hours' WHERE state='old'`); err != nil {
		t.Fatal(err)
	}
	due, err := s.SweepableBrowserProfileSaves(ctx, time.Hour, 10)
	if err != nil || len(due) != 1 || due[0].StorageKey != first.StorageKey {
		t.Fatalf("sweepable saves %+v, %v", due, err)
	}
	if err := s.DropBrowserProfileSave(ctx, due[0].ID); err != nil {
		t.Fatal(err)
	}
	// A held profile is not swept even when asked; once free it is.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_browser_profiles SET delete_requested_at=now()`); err != nil {
		t.Fatal(err)
	}
	if swept, err := s.SweepableBrowserProfiles(ctx, 10); err != nil || len(swept) != 0 {
		t.Fatalf("a held profile is sweepable: %+v, %v", swept, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='closed', closed_at=now() WHERE id=$1`, sb.ID); err != nil {
		t.Fatal(err)
	}
	swept, err := s.SweepableBrowserProfiles(ctx, 10)
	if err != nil || len(swept) != 1 || swept[0].StorageKey != third.StorageKey {
		t.Fatalf("sweepable profiles %+v, %v", swept, err)
	}
	if err := s.DeleteSweptBrowserProfile(ctx, swept[0].ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.BrowserProfiles(ctx, account, 10); len(list) != 0 {
		t.Fatalf("profiles after the sweep %+v", list)
	}
}

func TestIdleBrowserProfilesAreMarked(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	sb, err := profileSession(t, s, "old", agents.BrowserProfileReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_browser_profiles SET last_used_at=now()-interval '100 days'`); err != nil {
		t.Fatal(err)
	}
	if n, err := s.MarkIdleBrowserProfiles(ctx, [4]int{1, 30, 90, 90}); err != nil || n != 0 {
		t.Fatalf("a held idle profile was marked: %d, %v", n, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='closed', closed_at=now() WHERE id=$1`, sb.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := s.MarkIdleBrowserProfiles(ctx, [4]int{1, 30, 90, 90}); err != nil || n != 1 {
		t.Fatalf("idle profiles marked %d, %v", n, err)
	}
}

// adr: 20261128180713 §2 — the hourly storage meter records an account's
// saved profile bytes, even with no paused session.
func TestStorageMeterCountsSavedProfiles(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb, err := profileSession(t, s, "shop", agents.BrowserProfileReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	prof, err := s.SessionBrowserProfile(ctx, sb.ID)
	if err != nil {
		t.Fatal(err)
	}
	save, err := s.ReserveBrowserProfileSave(ctx, agents.BrowserProfileSaveReservation{SaveID: uuid.NewString(), AccountID: account,
		ProfileID: prof.ProfileID, SandboxID: sb.ID, MaxBytes: 1 << 20, QuotaBytes: 1 << 30})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteBrowserProfileSave(ctx, save.ID, sb.ID, 4096, digest, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	if n, err := s.RecordSandboxStorageHour(ctx, time.Now(), nil); err != nil || n != 1 {
		t.Fatalf("recorded %d accounts, %v", n, err)
	}
	hours, err := s.SandboxStorageHours(ctx, account, time.Now().Add(-2*time.Hour), time.Now().Add(time.Hour))
	if err != nil || len(hours) != 1 || hours[0].BrowserProfileBytes != 4096 || hours[0].PausedSessions != 0 {
		t.Fatalf("hours %+v, %v", hours, err)
	}
}

func TestDesktopProfileRestoreInheritsAppRead(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO apps (account_id, slug) VALUES ($1, 'mine')`, account); err != nil {
		t.Fatal(err)
	}
	setSandboxCLIAppGrants(t, pool, true)
	claim := agents.BrowserProfileClaim{Name: "desktop", Mode: agents.BrowserProfileReadWrite, Kind: agents.ProfileKindDesktop, Max: 1}
	admission := sandboxAdmission(agents.SandboxAdmission{Preset: "desktop", DesktopResolution: "1024x768", BrowserProfile: &claim})
	linked := admission
	linked.CLIApp, linked.AppReadAllowed = "mine", true
	writer := admitSandbox(t, s, linked)
	claim.Mode = agents.BrowserProfileReadOnly
	reader := admitSandbox(t, s, admission)
	profile, err := s.SessionBrowserProfile(ctx, writer.ID)
	if err != nil {
		t.Fatal(err)
	}
	save, err := s.ReserveBrowserProfileSave(ctx, agents.BrowserProfileSaveReservation{SaveID: uuid.NewString(), AccountID: account,
		ProfileID: profile.ProfileID, SandboxID: writer.ID, MaxBytes: 100, QuotaBytes: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteBrowserProfileSave(ctx, save.ID, writer.ID, 50, digest, []byte("sealed")); err != nil {
		t.Fatal(err)
	}

	if got, err := s.SessionBrowserProfile(ctx, reader.ID); err != nil || !got.RestoreDenied || got.StorageKey != "" || len(got.SealedKey) != 0 {
		t.Fatalf("already admitted session must be denied the protected generation: %+v, %v", got, err)
	}
	if _, err := s.CreateSandbox(ctx, admission); !errors.Is(err, agents.ErrSandboxAppReadRequired) {
		t.Fatalf("restore without app read = %v", err)
	}
	admission.AppReadAllowed = true
	restored := admitSandbox(t, s, admission)
	if !restored.RequiresAppRead {
		t.Fatal("restored session did not inherit protection")
	}
	if got, err := s.SessionBrowserProfile(ctx, restored.ID); err != nil || got.RestoreDenied || got.StorageKey != save.StorageKey {
		t.Fatalf("authorized restore = %+v, %v", got, err)
	}
}
