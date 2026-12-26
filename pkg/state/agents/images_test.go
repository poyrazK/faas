package agents_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

var imageDigest = strings.Repeat("a", 64)

// imageApp inserts the platform-managed app that builds an image.
func imageApp(t *testing.T, pool *pgxpool.Pool, slug string) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(context.Background(), `INSERT INTO apps (account_id, slug, sandbox_template) VALUES ($1,$2,true) RETURNING id::text`,
		account, slug).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func imageBuild(t *testing.T, pool *pgxpool.Pool, app, status, rootfs string) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(context.Background(), `INSERT INTO deployments (app_id, status, rootfs_key, error) VALUES ($1,$2,$3,'exit 1') RETURNING id::text`,
		app, status, rootfs).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func exec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// buildAgent releases an agent that runs on the image of imageDigest and
// returns its deployment.
func buildAgent(t *testing.T, pool *pgxpool.Pool, s *agents.Store, status, rollout string, traffic int) string {
	t.Helper()
	agent := declared("Draft")
	agent[0].Spec.Harness = agents.Harness{Image: "build:sha256:" + imageDigest, Run: []string{"node", "agent.mjs"}}
	pins, err := s.ResolveDeployment(context.Background(), agents.DeployTarget{AccountID: account, AppID: shopApp, Scope: "default"}, agent, 10)
	if err != nil {
		t.Fatal(err)
	}
	if pins["triage"] != 1 {
		t.Fatalf("pins %v", pins)
	}
	return deployment(t, pool, `{"triage":1}`, status, rollout, traffic)
}

// adr: 20261223120000 §6 — an image is as far as the newest build of its app,
// and gone once its files are.
func TestImageStates(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	dep := buildAgent(t, pool, s, "imaging", "pending", 0)
	check := func(step string, want agents.ImageState, waits bool) {
		t.Helper()
		image, err := s.Image(ctx, account, imageDigest)
		if err != nil || image.State != want {
			t.Fatalf("%s: image %+v, %v; want %s", step, image, err, want)
		}
		images, err := s.DeploymentImages(ctx, dep)
		if err != nil || len(images) != 1 || images[0].Agent != "triage" || images[0].State != want {
			t.Fatalf("%s: deployment images %+v, %v", step, images, err)
		}
		var waiting bool
		if err := pool.QueryRow(ctx, `SELECT deployment_waits_for_agents($1)`, dep).Scan(&waiting); err != nil || waiting != waits {
			t.Fatalf("%s: waits %v, %v; want %v", step, waiting, err, waits)
		}
	}
	check("never built", agents.ImageMissing, false)

	app := imageApp(t, pool, "sbt-a")
	if added, err := s.AddImage(ctx, account, imageDigest, app); err != nil || !added {
		t.Fatalf("add %v, %v", added, err)
	}
	if added, err := s.AddImage(ctx, account, imageDigest, imageApp(t, pool, "sbt-b")); err != nil || added {
		t.Fatalf("a second app was recorded: %v, %v", added, err)
	}
	check("no build", agents.ImageMissing, false)

	build := imageBuild(t, pool, app, "building", "")
	if err := s.SetImageBuild(ctx, account, imageDigest, build); err != nil {
		t.Fatal(err)
	}
	check("building", agents.ImageBuilding, true)
	exec(t, pool, `UPDATE deployments SET status='failed' WHERE id=$1`, build)
	check("failed", agents.ImageFailed, false)
	if image, _ := s.Image(ctx, account, imageDigest); image.Error != "exit 1" || image.AppID != app {
		t.Fatalf("image %+v", image)
	}
	exec(t, pool, `UPDATE deployments SET status='live', rootfs_key='apps/sbt-a/x.ext4' WHERE id=$1`, build)
	check("ready", agents.ImageReady, false)
	exec(t, pool, `INSERT INTO layer_artifact_retention (storage_key, state) VALUES ('apps/sbt-a/x.ext4','deleting')`)
	check("files removed", agents.ImageMissing, false)

	if err := s.SetImageBuild(ctx, account, strings.Repeat("b", 64), build); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("a build of an unknown image: %v", err)
	}
}

// A run boots the image its version names, and gets no key once it is gone.
func TestClaimCarriesTheImage(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	dep := buildAgent(t, pool, s, "live", "released", 100)
	app := imageApp(t, pool, "sbt-a")
	if _, err := s.AddImage(ctx, account, imageDigest, app); err != nil {
		t.Fatal(err)
	}
	build := imageBuild(t, pool, app, "live", "apps/sbt-a/x.ext4")
	if err := s.SetImageBuild(ctx, account, imageDigest, build); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"apps/sbt-a/x.ext4", ""} {
		if i == 1 {
			exec(t, pool, `UPDATE deployments SET deleted_at=now() WHERE id=$1`, build)
		}
		admitVersion(t, s, dep)
		claim, found, err := s.ClaimRun(ctx, "agentd", "tok-"+string(rune('a'+i)), time.Minute, maxLive(5))
		if err != nil || !found || claim.ImageKey != want {
			t.Fatalf("claim %d: key %q, found %v, %v; want %q", i, claim.ImageKey, found, err, want)
		}
	}
}

// The sweep keeps an image while a run, a serving or coming release, or a
// release that can be rolled back to needs it.
func TestSweepImages(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	dep := buildAgent(t, pool, s, "live", "released", 100)
	app := imageApp(t, pool, "sbt-a")
	if _, err := s.AddImage(ctx, account, imageDigest, app); err != nil {
		t.Fatal(err)
	}
	var removed []string
	var fail error
	sweep := func(cutoff time.Time) int {
		t.Helper()
		n, err := s.SweepImages(ctx, cutoff, 5, func(_ context.Context, accountID, appID string) error {
			if accountID != account {
				t.Errorf("account %q", accountID)
			}
			if fail == nil {
				removed = append(removed, appID)
			}
			return fail
		})
		if !errors.Is(err, fail) {
			t.Fatal(err)
		}
		return n
	}
	later := time.Now().Add(time.Hour)
	if n := sweep(later); n != 0 {
		t.Fatal("removed the image of a live release")
	}
	setDeployment(t, pool, dep, "superseded", "released", 0)
	if n := sweep(later); n != 0 {
		t.Fatal("removed the image of a release that can be rolled back to")
	}
	for range 3 {
		deployment(t, pool, `{}`, "superseded", "released", 0)
	}
	runID := admit(t, s, agents.Admission{DeploymentID: dep}).ID
	if n := sweep(later); n != 0 {
		t.Fatal("removed the image of a queued run")
	}
	exec(t, pool, `DELETE FROM agent_runs WHERE id=$1`, runID)
	if n := sweep(time.Now().Add(-time.Hour)); n != 0 {
		t.Fatal("removed an image that was used after the cutoff")
	}
	fail = errors.New("boom")
	if n := sweep(later); n != 0 {
		t.Fatal("counted a failed removal")
	}
	fail = nil
	if n := sweep(later); n != 1 || len(removed) != 1 || removed[0] != app {
		t.Fatalf("removed %d, %v", n, removed)
	}
	if image, err := s.Image(ctx, account, imageDigest); err != nil || image.AppID != "" {
		t.Fatalf("image %+v, %v", image, err)
	}
}

// The image of the version that takes the runs is kept: the next rollout
// starts from it, however many releases without agent changes came between.
func TestSweepImagesKeepsTheRunningVersion(t *testing.T) {
	pool, s := deployFixture(t)
	dep := buildAgent(t, pool, s, "live", "released", 100)
	if _, err := s.AddImage(context.Background(), account, imageDigest, imageApp(t, pool, "sbt-a")); err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `DELETE FROM agent_runs WHERE id=$1`, admit(t, s, agents.Admission{}).ID)
	setDeployment(t, pool, dep, "superseded", "released", 0)
	resolve(t, s, shopApp, "two")
	var last string
	for range 4 {
		if last != "" {
			setDeployment(t, pool, last, "superseded", "complete", 0)
		}
		last = deployment(t, pool, `{"triage":2}`, "live", "complete", 100)
	}
	sweep := func() int {
		t.Helper()
		n, err := s.SweepImages(context.Background(), time.Now().Add(time.Hour), 5, func(context.Context, string, string) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := sweep(); n != 0 {
		t.Fatal("removed the image a rollout would start from")
	}
	exec(t, pool, `DELETE FROM agent_runs WHERE id=$1`, admit(t, s, agents.Admission{}).ID)
	if n := sweep(); n != 1 {
		t.Fatalf("removed %d images once version 2 takes the runs", n)
	}
}
