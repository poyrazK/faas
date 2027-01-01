package apidsource

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func stageMigrations(t *testing.T, files map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source.tar.gz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	w := tar.NewWriter(gz)
	for name, body := range files {
		if err := w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(w.Close(), gz.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	return path
}

// adr: 20261227090000
func TestEnqueueChecksMigrations(t *testing.T) {
	ctx, store := context.Background(), state.NewMemStore()
	app := mustSeedApp(t, store)
	source := map[string]string{"migrations/1.sql": "CREATE TABLE users (email text);"}
	deploy := func(change func(*EnqueueParams)) (state.MigrationCheckRecord, error) {
		t.Helper()
		path := stageMigrations(t, source)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		p := EnqueueParams{AppID: app.ID, Kind: state.DeploymentKindTarball, SourcePath: path, SourceBytes: info.Size(),
			LogSpool: t.TempDir(), Log: quietLogger(), ReleaseCommand: []string{"migrate"}}
		if change != nil {
			change(&p)
		}
		res, err := Enqueue(ctx, store, &recordingNotifier{}, p)
		if err != nil {
			return state.MigrationCheckRecord{}, err
		}
		if err := store.MarkDeploymentLive(ctx, res.DeploymentID); err != nil {
			t.Fatal(err)
		}
		return store.DeploymentMigrationCheck(ctx, res.DeploymentID)
	}
	want := func(name string, got state.MigrationCheckRecord, err error, status string, risks int) {
		t.Helper()
		if err != nil || got.Status != status || len(got.Risks) != risks {
			t.Fatalf("%s = %+v, %v; want %s with %d risks", name, got, err, status, risks)
		}
	}
	policy := func(value string) {
		t.Helper()
		manifest := app.Manifest
		manifest.MigrationCheck = value
		if _, err := store.UpdateApp(ctx, app.ID, state.UpdateAppParams{Manifest: &manifest}); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := deploy(func(p *EnqueueParams) { p.ReleaseCommand = nil }); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("without a release command: %v; want no check", err)
	}
	got, err := deploy(nil)
	want("after an unchecked release", got, err, api.MigrationCheckNoBaseline, 0)
	got, err = deploy(nil)
	want("nothing new", got, err, api.MigrationCheckClear, 0)
	source["migrations/2.sql"] = "ALTER TABLE users DROP COLUMN email;"
	got, err = deploy(nil)
	want("a warning", got, err, api.MigrationCheckRisky, 1)
	if got.BaselineDeploymentID == "" || got.Migrations != 2 || got.Policy != api.MigrationCheckPolicyWarn {
		t.Fatalf("record = %+v", got)
	}
	retried, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindTarball, Scope: "other", SourcePath: stageMigrations(t, source)})
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(retried.SourcePath)
	if err != nil {
		t.Fatal(err)
	}
	saved := got
	saved.DeploymentID = retried.ID
	if err := errors.Join(store.SaveDeploymentMigrationCheck(ctx, saved), store.FailSourceDeployment(ctx, retried.ID, "boom")); err != nil {
		t.Fatal(err)
	}
	res, err := Enqueue(ctx, store, &recordingNotifier{}, EnqueueParams{RetryOf: retried.ID, RetryFrom: state.StageSecurityScan, SourceBuildID: "previous-build", AppID: app.ID,
		Kind: retried.Kind, Scope: "other", SourcePath: retried.SourcePath, SourceBytes: info.Size(), LogSpool: t.TempDir(), Log: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	got, err = store.DeploymentMigrationCheck(ctx, res.DeploymentID)
	want("a retry keeps its original's check", got, err, api.MigrationCheckRisky, 1)
	got, err = deploy(nil)
	want("the serving release has it", got, err, api.MigrationCheckClear, 0)

	policy(api.MigrationCheckPolicyBlock)
	source["migrations/3.sql"] = "DROP TABLE users;"
	before, _ := store.ListDeploymentsForApp(ctx, app.ID, 0, 0)
	var problem *api.Problem
	if _, err := deploy(nil); !errors.As(err, &problem) || problem.Code != api.CodeMigrationRisks || problem.Status != 422 {
		t.Fatalf("blocked = %v", err)
	}
	if after, _ := store.ListDeploymentsForApp(ctx, app.ID, 0, 0); len(after) != len(before) {
		t.Fatal("a refused deploy left a deployment")
	}
	got, err = deploy(func(p *EnqueueParams) { p.AcceptMigrationRisks = true })
	want("accepted", got, err, api.MigrationCheckRisky, 1)
	source["migrations/4.sql"] = "-- gregale:allow-risk\nDROP TABLE people;"
	source["migrations/5.sql"] = "ALTER TABLE `x` ENGINE=InnoDB;"
	got, err = deploy(nil)
	want("allowed in the file, and another database's SQL", got, err, api.MigrationCheckClear, 0)
	if len(got.Unread) != 1 {
		t.Fatalf("unread = %q", got.Unread)
	}
	got, err = deploy(func(p *EnqueueParams) {
		p.SourcePath = filepath.Join(t.TempDir(), "broken")
		if err := os.WriteFile(p.SourcePath, []byte("not an archive"), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	want("an unreadable source deploys", got, err, api.MigrationCheckUnavailable, 0)
}
