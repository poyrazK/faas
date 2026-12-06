//go:build !no_pg

package firecracker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/managedpostgres/releasewriter"
)

// Acceptance runtime for the controller contract: real Postgres catalog,
// serving CAS, separate application sessions and an HTTP release route.
// It is not a qualification of the production apid, gatewayd or schedd.
type writerTestRuntime struct {
	catalog   *pgxpool.Pool
	config    *pgx.ConnConfig
	target    *pgx.Conn
	loseReply bool
}

func (r *writerTestRuntime) Fence(ctx context.Context, i releasewriter.Intent) (string, error) {
	var token string
	err := r.catalog.QueryRow(ctx, "UPDATE serving_release SET fence=$3 WHERE app=$1 AND serving=$2 AND (fence='' OR fence=$3) RETURNING fence",
		i.App, i.SourceDeployment, i.ID).Scan(&token)
	return token, err
}
func (r *writerTestRuntime) ValidateFence(ctx context.Context, i releasewriter.Intent, receipt string) error {
	var allowed bool
	err := r.catalog.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM serving_release WHERE app=$1 AND ((serving=$2 AND fence=$4) OR (serving=$3 AND promotion=$4)))",
		i.App, i.SourceDeployment, i.TargetDeployment, receipt).Scan(&allowed)
	if err == nil && !allowed {
		return releasewriter.ErrConflict
	}
	return err
}
func (r *writerTestRuntime) Deliver(ctx context.Context, i releasewriter.Intent, receipt string, m managedpostgres.CredentialMaterial) (string, error) {
	if err := r.ValidateFence(ctx, i, receipt); err != nil {
		return "", err
	}
	if r.target == nil {
		cfg := r.config.Copy()
		cfg.Database, cfg.User, cfg.Password = m.Database, m.Username, m.Password
		conn, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			return "", err
		}
		r.target = conn
	}
	return i.TargetDeployment, nil
}
func (r *writerTestRuntime) Publish(ctx context.Context, i releasewriter.Intent, fence, delivery string) (string, error) {
	if fence != i.ID || delivery != i.TargetDeployment || r.target == nil {
		return "", releasewriter.ErrConflict
	}
	var token string
	err := r.catalog.QueryRow(ctx, "UPDATE serving_release SET serving=$3,fence='',promotion=$4 WHERE app=$1 AND ((serving=$2 AND fence=$4) OR (serving=$3 AND promotion=$4)) RETURNING promotion",
		i.App, i.SourceDeployment, i.TargetDeployment, i.ID).Scan(&token)
	if err == nil && r.loseReply {
		r.loseReply = false
		return "", context.DeadlineExceeded
	}
	return token, err
}

func TestReleaseWriterControlFlowWithIndependentPostgresSessions(t *testing.T) {
	dsn := os.Getenv("FAAS_DBVM_SQL_DSN")
	if dsn == "" {
		t.Skip("FAAS_DBVM_SQL_DSN must be a disposable PostgreSQL instance")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	base, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgx.ConnectConfig(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.WithoutCancel(ctx))
	suffix := uuid.NewString()[:8]
	dbName, catalogName := "gregale_flow"+suffix, "gregale_catalog"+suffix
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+catalogName); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = admin.Exec(context.WithoutCancel(ctx), "DROP DATABASE "+catalogName+" WITH (FORCE)") }()
	catalogCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	catalogCfg.ConnConfig.Database = catalogName
	catalog, err := pgxpool.NewWithConfig(ctx, catalogCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer catalog.Close()
	if _, err := catalog.Exec(ctx, releasewriter.Schema+"CREATE TABLE serving_release (app text PRIMARY KEY, serving text NOT NULL, fence text NOT NULL DEFAULT '', promotion text NOT NULL DEFAULT '');"); err != nil {
		t.Fatal(err)
	}
	cfg, err := ParseConfig(managedpostgres.BackendConfig{Region: "eu-central", Settings: map[string]string{settingHostSuffix: "db.test", settingDatabase: dbName}})
	if err != nil {
		t.Fatal(err)
	}
	cfg.CredentialKey = testCredentialKey
	sched, verifiers := newFakeScheduler(), newFakeVerifiers()
	sched.adminRun = psqlAdmin(t, dsn)
	p, err := New(cfg, sched, verifiers)
	if err != nil {
		t.Fatal(err)
	}
	resource := provisionTestDatabase(t, p)
	i := releasewriter.Intent{ID: uuid.NewString(), Account: uuid.NewString(), App: uuid.NewString(), Scope: "default",
		Database: uuid.NewString(), Binding: uuid.NewString(), Backend: "firecracker", Fingerprint: "fixture", ProviderResource: resource,
		BackendGeneration: 1, BindingGeneration: 1, SourceDeployment: uuid.NewString(), TargetDeployment: uuid.NewString(), SourceIdentity: "original-runtime"}
	i.TargetIdentity = "release-writer/" + i.TargetDeployment
	defer func() {
		_, _ = admin.Exec(context.WithoutCancel(ctx), "DROP DATABASE "+dbName+" WITH (FORCE)")
		for _, id := range []string{i.SourceIdentity, i.TargetIdentity} {
			_, _ = admin.Exec(context.WithoutCancel(ctx), "DROP ROLE IF EXISTS "+credentialRoleName(resource, id, managedpostgres.CredentialReadWrite))
		}
		_, _ = admin.Exec(context.WithoutCancel(ctx), "GRANT CONNECT ON DATABASE postgres, template1 TO PUBLIC")
	}()
	dbAdminCfg := base.Copy()
	dbAdminCfg.Database = dbName
	dbAdmin, err := pgx.ConnectConfig(ctx, dbAdminCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer dbAdmin.Close(context.WithoutCancel(ctx))
	if _, err := dbAdmin.Exec(ctx, "CREATE TABLE events(marker text PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	old, err := p.IssueCredentials(ctx, managedpostgres.CredentialRequest{ProviderResourceID: resource, BindingID: i.Binding, IdentityKey: i.SourceIdentity, Access: managedpostgres.CredentialReadWrite})
	if err != nil {
		t.Fatal(err)
	}
	workerCfg := base.Copy()
	workerCfg.Database, workerCfg.User, workerCfg.Password = old.Database, old.Username, old.Password
	oldWorker, err := pgx.ConnectConfig(ctx, workerCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer oldWorker.Close(context.WithoutCancel(ctx))
	if _, err := catalog.Exec(ctx, "INSERT INTO serving_release(app,serving) VALUES($1,$2)", i.App, i.SourceDeployment); err != nil {
		t.Fatal(err)
	}
	rt := &writerTestRuntime{catalog: catalog, config: base, loseReply: true}
	defer func() {
		if rt.target != nil {
			_ = rt.target.Close(context.WithoutCancel(ctx))
		}
	}()
	journal := releasewriter.PostgresJournal{DB: catalog}
	newController := func() *releasewriter.Controller {
		return &releasewriter.Controller{Journal: journal, Runtime: rt, Writer: p}
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var serving, fence string
		if err := catalog.QueryRow(req.Context(), "SELECT serving,fence FROM serving_release WHERE app=$1", i.App).Scan(&serving, &fence); err != nil || fence != "" {
			http.Error(w, "fenced", http.StatusServiceUnavailable)
			return
		}
		writer := oldWorker
		if serving == i.TargetDeployment {
			writer = rt.target
		}
		if writer == nil {
			http.Error(w, "missing writer", http.StatusServiceUnavailable)
			return
		}
		if _, err := writer.Exec(req.Context(), "INSERT INTO events VALUES($1)", req.URL.Path); err != nil {
			http.Error(w, "write refused", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprint(w, serving)
	})
	checkHTTP := func(path string, expected int, deployment string) {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, nil)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != expected || (deployment != "" && res.Body.String() != deployment) {
			t.Fatalf("%s: got %d %q, want %d %q", path, res.Code, res.Body.String(), expected, deployment)
		}
	}
	checkHTTP("/old", http.StatusCreated, i.SourceDeployment)
	if _, err := newController().Begin(ctx, i); err != nil {
		t.Fatal(err)
	}
	rival := i
	rival.ID = uuid.NewString()
	if _, err := newController().Begin(ctx, rival); !errors.Is(err, releasewriter.ErrConflict) {
		t.Fatalf("overlapping intent must fail: %v", err)
	}
	step := func(want releasewriter.Phase) {
		t.Helper()
		r, err := newController().Step(ctx, i.ID)
		if err != nil || r.Phase != want {
			t.Fatalf("phase = %s, %v; want %s", r.Phase, err, want)
		}
	}
	step(releasewriter.Fenced)
	checkHTTP("/early", http.StatusServiceUnavailable, "")
	if _, err := oldWorker.Exec(ctx, "INSERT INTO events VALUES ('independent-before-retirement')"); err != nil {
		t.Fatalf("positive control: old worker lost SQL too early: %v", err)
	}
	step(releasewriter.Retired)
	if _, err := oldWorker.Exec(ctx, "INSERT INTO events VALUES ('old-after-retirement')"); err == nil {
		t.Fatal("old connection still writes")
	}
	if conn, err := pgx.ConnectConfig(ctx, workerCfg); err == nil {
		_ = conn.Close(ctx)
		t.Fatal("old worker still reconnects")
	}
	step(releasewriter.Delivered)
	checkHTTP("/still-fenced", http.StatusServiceUnavailable, "")
	if _, err := newController().Step(ctx, i.ID); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected lost publication reply: %v", err)
	}
	if r, err := journal.Read(ctx, i.ID); err != nil || r.Phase != releasewriter.Delivered {
		t.Fatalf("lost reply must leave exact continuation: %s, %v", r.Phase, err)
	}
	step(releasewriter.Published)
	step(releasewriter.Published)
	checkHTTP("/new", http.StatusCreated, i.TargetDeployment)
	var count int
	if err := dbAdmin.QueryRow(ctx, "SELECT count(*) FROM events").Scan(&count); err != nil || count != 3 {
		t.Fatalf("commits=%d: %v", count, err)
	}
}
