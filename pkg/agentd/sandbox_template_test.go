// adr: 20261129160000 — saved templates: apid saves a running ephemeral
// session as a template; agentd asks vmmd for a capture that requires an
// empty session environment, records it on the template, which is ready
// once the shared store holds it. Sessions from the template restore that
// capture as forks do, the capture outlives its source and is metered as
// storage, and goes once the template is deleted. A refusal for set env, or
// a node that did not check it, fails the save.
package agentd_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func saveTemplate(t *testing.T, s *agentstore.Store, sessionID, name string) agentstore.SandboxTemplate {
	t.Helper()
	tpl, err := s.SaveSandboxTemplate(context.Background(), agentstore.SandboxTemplateSave{AccountID: account, SessionID: sessionID,
		Name: name, Max: 3})
	if err != nil {
		t.Fatal(err)
	}
	if tpl.Saved == nil || tpl.Saved.State != agentstore.SandboxTemplateSaving || tpl.Saved.SourceID != sessionID || tpl.AppID != "" ||
		tpl.Saved.RAMMB != 1024 || tpl.Saved.Preset != "codex" || tpl.Saved.NetworkMode != "registries" {
		t.Fatalf("saved template %+v %+v", tpl, tpl.Saved)
	}
	return tpl
}

func savedTemplate(t *testing.T, s *agentstore.Store, name string) *agentstore.SavedSandboxTemplate {
	t.Helper()
	tpl, err := s.SandboxTemplate(context.Background(), account, name)
	if err != nil {
		t.Fatal(err)
	}
	return tpl.Saved
}

func captureState(t *testing.T, pool *pgxpool.Pool, id string) string {
	t.Helper()
	var st string
	err := pool.QueryRow(context.Background(), `SELECT state FROM sandbox_session_captures WHERE id=$1`, id).Scan(&st)
	if err != nil {
		return "gone"
	}
	return st
}

func TestSandboxSavedTemplate(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	src := queueSandbox(t, store, 600)
	fake := &fakeSandboxSchedd{scripts: map[string]string{}}
	blobs := &memStore{blob: map[string][]byte{}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: blobs})
	srcDone := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, src).State == agentstore.SandboxReady })

	tpl := saveTemplate(t, store, src, "warm")
	if _, err := store.SaveSandboxTemplate(ctx, agentstore.SandboxTemplateSave{AccountID: account, SessionID: src, Name: "warm", Max: 3}); !errors.Is(err, agentstore.ErrTemplateExists) {
		t.Fatalf("a second save under the name: %v", err)
	}
	// A session from a template still saving is refused.
	if _, err := store.CreateSandbox(ctx, fromTemplate(tpl.ID)); !errors.Is(err, agentstore.ErrTemplateNotReady) {
		t.Fatalf("a session from a saving template: %v", err)
	}
	waitFor(t, "the template capture", func() bool { return savedTemplate(t, store, "warm").CaptureID != "" })
	fake.mu.Lock()
	captureID := fake.forks[0]
	fake.mu.Unlock()
	if s := savedTemplate(t, store, "warm"); s.CaptureID != captureID || s.State != agentstore.SandboxTemplateSaving || s.CaptureBytes != 2<<30+40_000 {
		t.Fatalf("captured template %+v", s)
	}
	mem := "snap/sandbox-session-" + account + "/captures/" + captureID + "/v2/mem"
	snap := state.Snapshot{StorageKey: mem}
	for _, key := range []string{mem, state.SnapshotVMStateKey(snap), state.SnapshotDriveKey(snap)} {
		blobs.blob[key] = []byte("x")
	}
	// The replica that recorded the capture watches its upload.
	waitFor(t, "the template ready", func() bool { return savedTemplate(t, store, "warm").State == agentstore.SandboxTemplateReady })

	// The source ends; its template capture stays.
	if _, err := store.CloseSandbox(ctx, account, src); err != nil {
		t.Fatal(err)
	}
	<-srcDone
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if st := captureState(t, pool, captureID); st != "live" {
		t.Fatalf("the template capture is %s after its source ended", st)
	}
	var captureBytes int64
	if err := pool.QueryRow(ctx, `SELECT capture_bytes FROM sandbox_storage_hours WHERE account_id=$1`, account).Scan(&captureBytes); err != nil || captureBytes != 2<<30+40_000 {
		t.Fatalf("metered capture bytes %d: %v", captureBytes, err)
	}

	// A session from the template restores its capture as a fork does.
	sb, err := store.CreateSandbox(ctx, fromTemplate(tpl.ID))
	if err != nil {
		t.Fatal(err)
	}
	done := holdSandbox(t, sbx)
	waitFor(t, "the session from the template ready", func() bool { return sandboxState(t, store, sb.ID).State == agentstore.SandboxReady })
	start := lastStart(t, fake, sb.ID)
	if r := start.GetResume(); r == nil || !r.GetFork() || r.GetStorageKey() != mem || r.GetForkedFrom() != src || start.GetPersistent() {
		t.Fatalf("session from the template: start = %v", start)
	}
	if got := sandboxState(t, store, sb.ID); got.ForkedFrom != "" {
		t.Fatalf("a session from a template is not a fork: forked_from %q", got.ForkedFrom)
	}
	if _, err := store.CloseSandbox(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	<-done
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if st := captureState(t, pool, captureID); st != "live" {
		t.Fatalf("the template capture is %s after a session from it ended", st)
	}

	// Deleting the template lets the sweep take its capture.
	if appID, err := store.DeleteSandboxTemplate(ctx, account, "warm"); err != nil || appID != "" {
		t.Fatalf("delete saved template: %q %v", appID, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_session_captures SET created_at=now()-interval '2 minutes' WHERE id=$1`, captureID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := sbx.SweepOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := blobs.blob[mem]; ok {
		t.Fatal("the deleted template's capture was kept")
	}
}

func TestSandboxSavedTemplateRefusals(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	fake := &fakeSandboxSchedd{scripts: map[string]string{}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: &memStore{blob: map[string][]byte{}}})

	// Only a running ephemeral session saves.
	queued := queueSandbox(t, store, 600)
	if _, err := store.SaveSandboxTemplate(ctx, agentstore.SandboxTemplateSave{AccountID: account, SessionID: queued, Name: "early", Max: 3}); !errors.Is(err, agentstore.ErrSandboxNotSavable) {
		t.Fatalf("a save of a queued session: %v", err)
	}
	fake.mu.Lock()
	fake.scripts[queued] = "env-set"
	fake.mu.Unlock()
	done := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, queued).State == agentstore.SandboxReady })

	// A session with env set is refused for good.
	saveTemplate(t, store, queued, "envy")
	waitFor(t, "the save failed", func() bool { return savedTemplate(t, store, "envy").State == agentstore.SandboxTemplateFailed })
	if s := savedTemplate(t, store, "envy"); s.OutcomeCode != "session_env_set" || s.OutcomeMessage == "" {
		t.Fatalf("refused save %+v", s)
	}
	// The cap counts failed saves until they are deleted.
	saveTemplate(t, store, queued, "two")
	if _, err := store.SaveSandboxTemplate(ctx, agentstore.SandboxTemplateSave{AccountID: account, SessionID: queued, Name: "three", Max: 2}); err == nil {
		t.Fatal("a save over SandboxSavedTemplatesMax was admitted")
	} else if limit := (*agentstore.LimitError)(nil); !errors.As(err, &limit) || limit.Limit != "SandboxSavedTemplatesMax" {
		t.Fatalf("a save over the cap: %v", err)
	}
	if _, err := store.CloseSandbox(ctx, account, queued); err != nil {
		t.Fatal(err)
	}
	<-done
	// A save never captured whose source ended fails.
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if s := savedTemplate(t, store, "two"); s.State != agentstore.SandboxTemplateFailed || s.OutcomeCode != "source_ended" {
		t.Fatalf("orphaned save %+v", s)
	}

	// A node that did not check the env cannot serve a template.
	old := queueSandbox(t, store, 600)
	fake.mu.Lock()
	fake.scripts[old] = "old-vmmd"
	fake.mu.Unlock()
	done = holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, old).State == agentstore.SandboxReady })
	if _, err := store.DeleteSandboxTemplate(ctx, account, "envy"); err != nil {
		t.Fatal(err)
	}
	saveTemplate(t, store, old, "stale")
	waitFor(t, "the save failed", func() bool { return savedTemplate(t, store, "stale").State == agentstore.SandboxTemplateFailed })
	if s := savedTemplate(t, store, "stale"); s.OutcomeCode != "unsupported_node" || s.CaptureID != "" {
		t.Fatalf("save on an old node %+v", s)
	}
	if _, err := store.CloseSandbox(ctx, account, old); err != nil {
		t.Fatal(err)
	}
	<-done
}

// fromTemplate admits a session from a saved template, with its shape.
func fromTemplate(id string) agentstore.SandboxAdmission {
	return agentstore.SandboxAdmission{AccountID: account, Kind: "ephemeral", Preset: "codex", RAMMB: 1024, NetworkMode: "registries",
		IdleTimeoutSec: 600, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100, SavedTemplateID: id}
}
