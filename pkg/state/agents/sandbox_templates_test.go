// adr: 20261027090013 step 10 part three — a template is unique per account,
// its commands change in place, and it reports its newest build and the
// newest finished one, which is what sessions boot.
package agents_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

func TestSandboxTemplates(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	var app string
	if err := pool.QueryRow(ctx, `INSERT INTO apps (account_id, slug, sandbox_template) VALUES ($1, 'sbt-0123456789ab', true) RETURNING id::text`,
		account).Scan(&app); err != nil {
		t.Fatal(err)
	}
	spec := agents.SandboxTemplateSpec{StartCmd: "serve", ReadyCmd: "probe", ReadyTimeoutSec: 30}
	if _, err := s.CreateSandboxTemplate(ctx, account, "tools", app, spec); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSandboxTemplate(ctx, account, "tools", app, spec); !errors.Is(err, agents.ErrTemplateExists) {
		t.Fatalf("a second create = %v", err)
	}
	got, err := s.SandboxTemplate(ctx, account, "tools")
	if err != nil || got.AppSlug != "sbt-0123456789ab" || got.SandboxTemplateSpec != spec || got.Ready() || got.BuildID != "" {
		t.Fatalf("template = %+v, %v", got, err)
	}
	if _, err := s.SandboxTemplate(ctx, other, "tools"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account read it: %v", err)
	}

	deploy := func(status, key string, at time.Time) string {
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO deployments (app_id, status, rootfs_key, created_at, error) VALUES ($1, $2, $3, $4, nullif($5, ''))
			RETURNING id::text`, app, status, key, at, map[bool]string{true: "build failed"}[status == "failed"]).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	now := time.Now()
	live := deploy("live", "apps/sbt-0123456789ab/a.ext4", now.Add(-time.Hour))
	failed := deploy("failed", "", now)
	got, _ = s.SandboxTemplate(ctx, account, "tools")
	if !got.Ready() || got.LiveDeploymentID != live || got.LiveRootfsKey != "apps/sbt-0123456789ab/a.ext4" ||
		got.BuildID != failed || got.BuildStatus != "failed" || got.BuildError != "build failed" {
		t.Fatalf("built template = %+v", got)
	}

	spec.StartCmd = ""
	if err := s.UpdateSandboxTemplateSpec(ctx, account, "tools", spec); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateSandboxTemplateSpec(ctx, account, "nope", spec); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("update of a missing template = %v", err)
	}
	if list, err := s.SandboxTemplates(ctx, account); err != nil || len(list) != 1 || list[0].StartCmd != "" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if appID, err := s.DeleteSandboxTemplate(ctx, account, "tools"); err != nil || appID != app {
		t.Fatalf("delete = %q, %v", appID, err)
	}
	if _, err := s.DeleteSandboxTemplate(ctx, account, "tools"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("a second delete = %v", err)
	}
}

// A session from a template boots the template's newest finished build, and
// fails as image_unavailable when the template is deleted before it starts.
func TestSandboxFromATemplate(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	template := func(name, slug string, keys ...string) string {
		t.Helper()
		var app string
		if err := pool.QueryRow(ctx, `INSERT INTO apps (account_id, slug) VALUES ($1, $2) RETURNING id::text`, account, slug).Scan(&app); err != nil {
			t.Fatal(err)
		}
		for i, key := range keys {
			if _, err := pool.Exec(ctx, `INSERT INTO deployments (app_id, status, rootfs_key, created_at) VALUES ($1, 'live', $2, $3)`,
				app, key, time.Now().Add(time.Duration(i-len(keys))*time.Minute)); err != nil {
				t.Fatal(err)
			}
		}
		id, err := s.CreateSandboxTemplate(ctx, account, name, app, agents.SandboxTemplateSpec{StartCmd: "serve", ReadyCmd: "probe", ReadyTimeoutSec: 60})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	tools := template("tools", "sbt-0123456789ab", "apps/sbt-0123456789ab/old.ext4", "apps/sbt-0123456789ab/new.ext4")
	gone := template("gone", "sbt-ba9876543210", "apps/sbt-ba9876543210/a.ext4")
	sb := admitSandbox(t, s, agents.SandboxAdmission{Preset: "template", ImageRef: "template:tools", TemplateID: tools})
	doomed := admitSandbox(t, s, agents.SandboxAdmission{Preset: "template", ImageRef: "template:gone", TemplateID: gone})
	if _, err := s.DeleteSandboxTemplate(ctx, account, "gone"); err != nil {
		t.Fatal(err)
	}
	if _, failed, _, err := s.ExpireSandboxLeases(ctx); err != nil || failed != 1 {
		t.Fatalf("expire = %d failed, %v", failed, err)
	}
	got, _ := s.Sandbox(ctx, account, doomed.ID)
	if got.State != agents.SandboxFailed || got.OutcomeCode != "image_unavailable" || got.OutcomeMessage != "the template gone was deleted before the session started" {
		t.Fatalf("session of a deleted template = %+v", got)
	}
	if got, _ := s.Sandbox(ctx, account, sb.ID); got.State != agents.SandboxQueued || got.ImageRef != "template:tools" {
		t.Fatalf("template session = %+v", got)
	}
	claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5))
	if err != nil || !found || claim.ID != sb.ID || claim.ImageKey != "apps/sbt-0123456789ab/new.ext4" || claim.ImageMissing ||
		claim.StartCmd != "serve" || claim.ReadyCmd != "probe" || claim.ReadyTimeout != time.Minute {
		t.Fatalf("claim = %+v, %v, %v", claim, found, err)
	}
}

func TestSandboxCLIUsesPinnedTemplateRevision(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := t.Context()
	setSandboxCLIAppGrants(t, pool, true)
	var templateAppID string
	if err := pool.QueryRow(ctx, `INSERT INTO apps (account_id, slug) VALUES ($1, 'sbt-0123456789ab') RETURNING id::text`, account).Scan(&templateAppID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO apps (account_id, slug) VALUES ($1, 'mine')`, account); err != nil {
		t.Fatal(err)
	}
	const approvedRoot = "apps/sbt-0123456789ab/approved.ext4"
	if _, err := pool.Exec(ctx, `INSERT INTO deployments (app_id, status, rootfs_key) VALUES ($1, 'live', $2)`, templateAppID, approvedRoot); err != nil {
		t.Fatal(err)
	}
	templateID, err := s.CreateSandboxTemplate(ctx, account, "tools", templateAppID,
		agents.SandboxTemplateSpec{StartCmd: "original-start", ReadyTimeoutSec: 10})
	if err != nil {
		t.Fatal(err)
	}
	revision, err := s.SandboxTemplate(ctx, account, "tools")
	if err != nil {
		t.Fatal(err)
	}
	sb := admitSandbox(t, s, agents.SandboxAdmission{
		CLIApp: "mine", Preset: "template", ImageRef: "template:tools", TemplateID: templateID,
		Kind: agents.SandboxPersistent, PersistentMax: 2,
		TemplatePin: &agents.SandboxTemplatePin{RootfsKey: revision.LiveRootfsKey, SandboxTemplateSpec: revision.SandboxTemplateSpec},
	})
	if err := s.UpdateSandboxTemplateSpec(ctx, account, "tools", agents.SandboxTemplateSpec{StartCmd: "later-start", ReadyCmd: "later-ready", ReadyTimeoutSec: 30}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO deployments (app_id, status, rootfs_key, created_at)
		VALUES ($1, 'live', 'apps/sbt-0123456789ab/later.ext4', now()+interval '1 minute')`, templateAppID); err != nil {
		t.Fatal(err)
	}
	claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5))
	if err != nil || !found || claim.ID != sb.ID || claim.ImageKey != approvedRoot || claim.ImageMissing ||
		claim.StartCmd != "original-start" || claim.ReadyCmd != "" || claim.ReadyTimeout != 10*time.Second {
		t.Fatalf("pinned claim = %+v, %v, %v", claim, found, err)
	}

	if _, err := s.DeleteSandboxTemplate(ctx, account, "tools"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='paused', paused_at=now(), resume_requested_at=now(),
		lease_owner=NULL, lease_token=NULL, lease_expires_at=NULL WHERE id=$1`, sb.ID); err != nil {
		t.Fatal(err)
	}
	claim, found, err = s.ClaimSandbox(ctx, "agentd", "resume", ttl, maxLive(5))
	if err != nil || !found || !claim.Resuming || claim.Resume != nil || claim.ImageKey != approvedRoot ||
		claim.ImageMissing || claim.StartCmd != "original-start" || claim.ReadyTimeout != 10*time.Second {
		t.Fatalf("cold resume after template deletion = %+v, %v, %v", claim, found, err)
	}
}

func TestSandboxCLIUsesPinnedRegistryImage(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := t.Context()
	setSandboxCLIAppGrants(t, pool, true)
	if _, err := pool.Exec(ctx, `INSERT INTO apps (account_id, slug) VALUES ($1, 'mine')`, account); err != nil {
		t.Fatal(err)
	}
	const ref = "docker.io/library/alpine:3"
	var jobID string
	if err := pool.QueryRow(ctx, `INSERT INTO jobs (account_id, image_ref) VALUES ($1, $2) RETURNING id::text`, account, ref).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	admission := sandboxAdmission(agents.SandboxAdmission{CLIApp: "mine", ImageRef: ref, ImageJobID: jobID})
	if _, err := s.CreateSandbox(ctx, admission); !errors.Is(err, agents.ErrSandboxBootImageUnavailable) {
		t.Fatalf("unmaterialized registry image = %v", err)
	}
	approved := storagekey.JobLayerAttempt(jobID, uuid.NewString())
	if _, err := pool.Exec(ctx, `UPDATE jobs SET image_materialization_status='ready', image_storage_key=$2 WHERE id=$1`, jobID, approved); err != nil {
		t.Fatal(err)
	}
	sb := admitSandbox(t, s, admission)
	newer := storagekey.JobLayerAttempt(jobID, uuid.NewString())
	if _, err := pool.Exec(ctx, `UPDATE jobs SET image_storage_key=$2 WHERE id=$1`, jobID, newer); err != nil {
		t.Fatal(err)
	}
	claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5))
	if err != nil || !found || claim.ID != sb.ID || claim.ImageMissing || claim.ImageKey != approved {
		t.Fatalf("pinned registry claim = %+v, %v, %v", claim, found, err)
	}
}
