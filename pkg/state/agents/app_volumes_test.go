// adr: 20261228093500 §2 — a volume version stays while a deployment that may
// still boot reads it: one not over, or one of its app's newest superseded
// ones in its scope. A volume such an app reads is not deleted.
package agents_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// readDeployment adds a deployment of app that ended age minutes ago and reads
// version of volume.
func readDeployment(t *testing.T, pool *pgxpool.Pool, app, status, scope, volume, version string, age int) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(context.Background(), `WITH d AS (INSERT INTO deployments (app_id, status, scope, created_at)
		VALUES ($1, $2, $3, now()-make_interval(mins => $4)) RETURNING id)
		INSERT INTO deployment_volume_attachments (deployment_id, volume_id, account_id, version_id, mount_path, position)
		SELECT id, $5, $6, $7, '/data', 0 FROM d RETURNING deployment_id::text`,
		app, status, scope, age, volume, account, version).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestDeploymentsKeepTheVolumeVersionsTheyRead(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	app := uuid.NewString()
	exec(`INSERT INTO apps (id, account_id, slug) VALUES ($1, $2, 'classify')`, app, account)
	vol, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "models", SizeGB: 4, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	version := func() string {
		id := uuid.NewString()
		exec(`INSERT INTO sandbox_named_volume_versions (id, volume_id, account_id, node_id, reason, state, stored_at, created_at)
			VALUES ($1, $2, $3, 'node-a', 'end', 'stored', now(), now()-interval '3 days')`, id, vol.ID, account)
		return id
	}
	superseded := func() map[string]bool {
		t.Helper()
		refs, err := s.SupersededSandboxNamedVolumeVersions(ctx, 24, 100)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, r := range refs {
			out[r.VersionID] = true
		}
		return out
	}

	live, failed, preview := version(), version(), version()
	readDeployment(t, pool, app, "live", "default", vol.ID, live, 1)
	readDeployment(t, pool, app, "failed", "default", vol.ID, failed, 1)
	// A preview's deployments do not use up production's rollbacks.
	readDeployment(t, pool, app, "superseded", "preview", vol.ID, preview, 5000)
	old := make([]string, api.AppVolumeRollbackDeploymentsKept+1)
	for i := range old {
		old[i] = version()
		readDeployment(t, pool, app, "superseded", "default", vol.ID, old[i], 10+i)
	}
	newest := version()
	exec(`UPDATE sandbox_named_volumes SET latest_version_id=$2 WHERE id=$1`, vol.ID, newest)

	got := superseded()
	for i, id := range old {
		if want := i == api.AppVolumeRollbackDeploymentsKept; got[id] != want {
			t.Errorf("superseded deployment %d back: version dropped = %v, want %v", i+1, got[id], want)
		}
	}
	if got[newest] || got[live] || got[preview] || !got[failed] {
		t.Errorf("dropped: newest %v, live %v, preview %v, failed %v", got[newest], got[live], got[preview], got[failed])
	}
	// The mark checks again after its lock.
	if marked, err := s.MarkSandboxNamedVolumeVersionDeleted(ctx, live); err != nil || marked {
		t.Fatalf("marked a live deployment's version = %v, %v", marked, err)
	}
	if marked, err := s.MarkSandboxNamedVolumeVersionDeleted(ctx, failed); err != nil || !marked {
		t.Fatalf("mark an unread version = %v, %v", marked, err)
	}

	var inUse *agents.NamedVolumeInUseError
	if _, err := s.DeleteSandboxNamedVolume(ctx, account, "models"); !errors.As(err, &inUse) || inUse.Apps != 1 {
		t.Fatalf("delete a volume an app reads = %v", err)
	}
	// A deleted app keeps both while it can be restored.
	exec(`UPDATE apps SET deleted_at=now(), delete_grace_until=now()+interval '1 day' WHERE id=$1`, app)
	if got := superseded(); got[live] || got[old[0]] {
		t.Fatalf("a restorable app lost versions: %v", got)
	}
	if marked, err := s.MarkSandboxNamedVolumeVersionDeleted(ctx, live); err != nil || marked {
		t.Fatalf("marked a restorable app's version = %v, %v", marked, err)
	}
	if _, err := s.DeleteSandboxNamedVolume(ctx, account, "models"); !errors.As(err, &inUse) || inUse.Apps != 1 {
		t.Fatalf("delete a volume a restorable app reads = %v", err)
	}
	exec(`UPDATE apps SET delete_grace_until=now()-interval '1 second' WHERE id=$1`, app)
	if got := superseded(); !got[live] || !got[old[0]] {
		t.Fatalf("a deleted app keeps versions: %v", got)
	}
	exec(`UPDATE apps SET deleted_at=NULL, delete_grace_until=NULL WHERE id=$1`, app)
	exec(`DELETE FROM deployments; DELETE FROM deployment_volume_attachments`)
	exec(`INSERT INTO app_volume_attachments (app_id, volume_id, account_id, mount_path, position) VALUES ($1, $2, $3, '/data', 0)`, app, vol.ID, account)
	if _, err := s.DeleteSandboxNamedVolume(ctx, account, "models"); !errors.As(err, &inUse) || inUse.Apps != 1 {
		t.Fatalf("delete a volume an app attaches = %v", err)
	}
	exec(`DELETE FROM app_volume_attachments`)
	if _, err := s.DeleteSandboxNamedVolume(ctx, account, "models"); err != nil {
		t.Fatal(err)
	}
}

// adr: 20261228093500 §2 — Postgres fixes a deployment's versions as it is
// created and refuses one it cannot; a superseded deployment serves again only
// with the versions it had.
func TestDeploymentsGetTheirAppsVolumes(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	app := uuid.NewString()
	exec(`INSERT INTO apps (id, account_id, slug) VALUES ($1, $2, 'classify')`, app, account)
	volume := func(name string) agents.SandboxNamedVolume {
		t.Helper()
		v, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: name, SizeGB: 4, Max: 5})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	version := func(vol string) string {
		id := uuid.NewString()
		exec(`INSERT INTO sandbox_named_volume_versions (id, volume_id, account_id, node_id, reason, state, stored_at, created_at)
			VALUES ($1, $2, $3, 'node-a', 'end', 'stored', now(), now()-interval '3 days')`, id, vol, account)
		exec(`UPDATE sandbox_named_volumes SET latest_version_id=$2 WHERE id=$1`, vol, id)
		return id
	}
	deploy := func() (string, error) {
		var id string
		err := pool.QueryRow(ctx, `INSERT INTO deployments (app_id, status, scope) VALUES ($1, 'live', 'default') RETURNING id::text`, app).Scan(&id)
		return id, err
	}
	constraint := func(err error) string {
		var pg *pgconn.PgError
		if errors.As(err, &pg) {
			return pg.ConstraintName + " " + pg.Detail
		}
		return ""
	}
	set := func(teammate bool, vols ...agents.SandboxVolumeAttach) error {
		return s.SetAppVolumes(ctx, agents.AppVolumesSet{AccountID: account, AppID: app, Teammate: teammate, Volumes: vols})
	}
	models, words := volume("models"), volume("words")
	readsModels := agents.SandboxVolumeAttach{Volume: "models", MountPath: "/models"}
	readsWords := agents.SandboxVolumeAttach{Volume: words.ID, MountPath: "/words"}

	// What a set refuses.
	if err := set(true, readsModels); !errors.Is(err, agents.ErrAppVolumeNotShared) {
		t.Fatalf("a teammate adds a volume = %v", err)
	}
	if err := set(false, readsModels, agents.SandboxVolumeAttach{Volume: models.ID, MountPath: "/again"}); !errors.Is(err, agents.ErrNamedVolumeTwice) {
		t.Fatalf("one volume twice = %v", err)
	}
	if err := set(false, agents.SandboxVolumeAttach{Volume: "models", MountPath: "/m", Version: uuid.NewString()}); !errors.Is(err, agents.ErrNamedVolumeVersionNotFound) {
		t.Fatalf("an unknown version = %v", err)
	}
	if err := s.SetAppVolumes(ctx, agents.AppVolumesSet{AccountID: uuid.NewString(), AppID: app}); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account's app = %v", err)
	}

	// Nothing was stored in either volume yet.
	if err := set(false, readsModels, readsWords); err != nil {
		t.Fatal(err)
	}
	if _, err := deploy(); constraint(err) != "deployment_volume_version_missing models" {
		t.Fatalf("deploy without a version = %v", err)
	}

	m1, w1 := version(models.ID), version(words.ID)
	first, err := deploy()
	if err != nil {
		t.Fatal(err)
	}
	m2 := version(models.ID)
	second, err := deploy()
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string][]agents.DeploymentVolume{
		first:  {{VolumeID: models.ID, VersionID: m1, MountPath: "/models"}, {VolumeID: words.ID, VersionID: w1, MountPath: "/words"}},
		second: {{VolumeID: models.ID, VersionID: m2, MountPath: "/models"}, {VolumeID: words.ID, VersionID: w1, MountPath: "/words"}},
	} {
		if got, err := s.DeploymentVolumes(ctx, id); err != nil || !slices.Equal(got, want) {
			t.Errorf("deployment reads %+v (%v), want %+v", got, err, want)
		}
	}

	// A teammate may keep and pin what the app has. A pinned version stays.
	if err := set(true, agents.SandboxVolumeAttach{Volume: "models", MountPath: "/models", Version: m1}); err != nil {
		t.Fatal(err)
	}
	exec(`DELETE FROM deployments WHERE id=$1`, first)
	if marked, err := s.MarkSandboxNamedVolumeVersionDeleted(ctx, m1); err != nil || marked {
		t.Fatalf("dropped the version an app pins = %v, %v", marked, err)
	}
	third, err := deploy()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.DeploymentVolumes(ctx, third); err != nil || len(got) != 1 || got[0].VersionID != m1 {
		t.Fatalf("a pinned deployment reads %+v, %v", got, err)
	}
	if got, err := s.AppVolumes(ctx, app); err != nil || len(got) != 1 || got[0].VersionID != m1 || got[0].LatestVersionID != m2 || got[0].Name != "models" {
		t.Fatalf("app volumes = %+v, %v", got, err)
	}

	// Rolling back needs every version the target read.
	exec(`UPDATE deployments SET status='superseded' WHERE id=$1`, second)
	exec(`UPDATE deployments SET status='live' WHERE id=$1`, second)
	exec(`UPDATE deployments SET status='superseded' WHERE id=$1`, second)
	exec(`UPDATE sandbox_named_volume_versions SET state='deleted', deleted_at=now() WHERE id=$1`, m2)
	if _, err := pool.Exec(ctx, `UPDATE deployments SET status='live' WHERE id=$1`, second); constraint(err) != "deployment_volume_version_gone models" {
		t.Fatalf("roll back to a deployment whose version is gone = %v", err)
	}
	exec(`UPDATE deployments SET status='failed' WHERE id=$1`, second)
}
