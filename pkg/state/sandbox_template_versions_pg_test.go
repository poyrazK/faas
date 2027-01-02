package state_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// adr: 20270102090000 §1 — a tag names one of a template's builds and keeps
// its image; a session of a version boots that build with the commands it was
// built with, and keeps the image too after the tag has moved.
func TestSandboxTemplateVersions(t *testing.T) {
	s, pool, ctx := pgStoreAccountCreditsWithPool(t)
	acct, err := s.CreateAccount(ctx, uuid.NewString()+"@template-versions.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	store := agents.New(pool)
	const slug = "sbt-0123456789ab"
	var app string
	if err := pool.QueryRow(ctx, `INSERT INTO apps (account_id, slug, type, ram_mb, max_concurrency, idle_timeout_s, sandbox_template)
		VALUES ($1, $2, 'app', 256, 1, 60, true) RETURNING id::text`, acct.ID, slug).Scan(&app); err != nil {
		t.Fatal(err)
	}
	template, err := store.CreateSandboxTemplate(ctx, acct.ID, "web", app, agents.SandboxTemplateSpec{StartCmd: "serve-1", ReadyTimeoutSec: 30})
	if err != nil {
		t.Fatal(err)
	}
	// build makes a live build, which supersedes the one before it.
	build := func() (id, key string) {
		t.Helper()
		id = uuid.NewString()
		key = storagekey.AppLayer(slug, id)
		if _, err := pool.Exec(ctx, `UPDATE deployments SET status='superseded' WHERE app_id=$1 AND status='live'`, app); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO deployments (id, app_id, kind, status, rootfs_key, image_digest, created_at)
			VALUES ($1, $2, 'image', 'live', $3, 'sha256:x', clock_timestamp())`, id, app, key); err != nil {
			t.Fatal(err)
		}
		return id, key
	}
	first, firstKey := build()
	if err := store.UpdateSandboxTemplateSpec(ctx, acct.ID, "web", agents.SandboxTemplateSpec{ReadyTimeoutSec: 60}); err != nil {
		t.Fatal(err)
	}
	second, secondKey := build()

	// Each build runs the commands saved before it.
	for version, want := range map[string]string{first: "serve-1", second: ""} {
		b, err := store.SandboxTemplateBuild(ctx, acct.ID, "web", version)
		if err != nil || b.ID != version || !b.Available || b.StartCmd != want {
			t.Fatalf("build %s = %+v, %v; want start command %q", version, b, err, want)
		}
	}
	for _, tag := range []string{"v1.0.0", "production"} {
		if err := store.SetSandboxTemplateTag(ctx, acct.ID, "web", tag, first, 2); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetSandboxTemplateTag(ctx, acct.ID, "web", "third", first, 2); !errors.Is(err, agents.ErrTemplateTagLimit) {
		t.Fatalf("a tag over the limit = %v", err)
	}
	// default is not counted, and a tag at the limit still moves.
	for _, tag := range []string{api.SandboxTemplateDefaultTag, "production"} {
		if err := store.SetSandboxTemplateTag(ctx, acct.ID, "web", tag, second, 2); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetSandboxTemplateTag(ctx, acct.ID, "web", "v1.0.0", uuid.NewString(), 2); !errors.Is(err, agents.ErrTemplateVersionNotFound) {
		t.Fatalf("another template's build = %v", err)
	}
	got, err := store.SandboxTemplate(ctx, acct.ID, "web")
	if err != nil || got.Tag("default") != second || got.Tag("production") != second || got.Tag("v1.0.0") != first {
		t.Fatalf("tags = %+v, %v", got.Tags, err)
	}
	if builds, err := store.SandboxTemplateBuilds(ctx, acct.ID, "web", 10); err != nil || len(builds) != 2 || builds[0].ID != second || len(builds[1].Tags) != 1 {
		t.Fatalf("builds = %+v, %v", builds, err)
	}

	// Far more builds than the rollback window: only the tag keeps the first.
	for range 5 {
		build()
	}
	clearOld := func() (kept bool) {
		t.Helper()
		if _, err := s.ClearObsoleteDeployments(ctx, app, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `SELECT deleted_at IS NULL FROM deployments WHERE id=$1`, first).Scan(&kept); err != nil {
			t.Fatal(err)
		}
		return kept
	}
	deletable := func(key string) bool {
		t.Helper()
		_, claimed, err := s.ClaimLayerArtifactDeletion(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		return claimed
	}
	if !clearOld() || deletable(firstKey) {
		t.Fatal("a tagged build was cleared")
	}

	if err := s.ClearDeployment(ctx, first, acct.ID); !errors.Is(err, state.ErrClearTaggedBuild) {
		t.Fatalf("hiding a tagged build = %v", err)
	}

	// A session of the version boots it, without the template's present
	// commands where the build had none.
	plain, err := store.SandboxTemplateBuild(ctx, acct.ID, "web", "production")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateSandboxTemplateSpec(ctx, acct.ID, "web", agents.SandboxTemplateSpec{StartCmd: "serve-now", ReadyTimeoutSec: 60}); err != nil {
		t.Fatal(err)
	}
	sb, err := store.CreateSandbox(ctx, agents.SandboxAdmission{AccountID: acct.ID, Kind: "ephemeral", Preset: "template", RAMMB: 1024, NetworkMode: "none",
		IdleTimeoutSec: 300, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 5, ImageRef: "template:web:production", TemplateID: template,
		TemplatePin: &agents.SandboxTemplatePin{RootfsKey: plain.RootfsKey, Version: true, SandboxTemplateSpec: plain.SandboxTemplateSpec}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"production", "default", "v1.0.0"} {
		if err := store.DeleteSandboxTemplateTag(ctx, acct.ID, "web", tag); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.DeleteSandboxTemplateTag(ctx, acct.ID, "web", "v1.0.0"); !errors.Is(err, agents.ErrTemplateVersionNotFound) {
		t.Fatalf("a second delete = %v", err)
	}
	if clearOld() || deletable(secondKey) {
		t.Fatal("an untagged old build stayed, or a session lost the image it is about to boot")
	}
	claim, found, err := store.ClaimSandbox(ctx, "agentd", "tok", time.Minute, func(string) int { return 5 })
	if err != nil || !found || claim.ID != sb.ID || claim.ImageKey != secondKey || claim.StartCmd != "" || claim.TemplateBuildID != "" {
		t.Fatalf("claim = %+v, %v, %v; want %s without a start command", claim, found, err, secondKey)
	}
	// Nothing keeps the first build now.
	if !deletable(firstKey) {
		t.Fatal("an untagged old build's image cannot be deleted")
	}
	if b, err := store.SandboxTemplateBuild(ctx, acct.ID, "web", first); !errors.Is(err, agents.ErrTemplateVersionNotFound) {
		t.Fatalf("a cleared build = %+v, %v", b, err)
	}
}
