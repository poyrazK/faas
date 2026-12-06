//go:build !no_pg

package firecracker

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

func TestReleaseWriterRetirementOnPostgres(t *testing.T) {
	dsn := os.Getenv("FAAS_DBVM_SQL_DSN")
	if dsn == "" {
		t.Skip("FAAS_DBVM_SQL_DSN (disposable PostgreSQL superuser DSN) not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	base, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	name := "gregale_w" + uuid.NewString()[:8]
	cfg, err := ParseConfig(managedpostgres.BackendConfig{Region: "eu-central", Settings: map[string]string{settingHostSuffix: "db.test", settingDatabase: name}})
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
	super, err := pgx.ConnectConfig(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	id := provisionTestDatabase(t, p)
	old := managedpostgres.CredentialRequest{ProviderResourceID: id, BindingID: uuid.NewString(), IdentityKey: "release-a", Access: managedpostgres.CredentialReadWrite}
	next := old
	next.IdentityKey = "release-b"
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = super.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		_, _ = super.Exec(ctx, "GRANT CONNECT ON DATABASE postgres, template1 TO PUBLIC")
		for _, req := range []managedpostgres.CredentialRequest{old, next} {
			_, _ = super.Exec(ctx, "DROP ROLE IF EXISTS "+credentialRoleName(id, req.IdentityKey, req.Access))
		}
		_ = super.Close(ctx)
	})
	if _, err := p.RetireReleaseWriter(ctx, next); !errors.Is(err, managedpostgres.ErrConflict) {
		t.Fatalf("missing role must not be accepted as retired: %v", err)
	}
	oldMaterial, err := p.IssueCredentials(ctx, old)
	if err != nil {
		t.Fatal(err)
	}
	as := func(m managedpostgres.CredentialMaterial) (*pgx.Conn, error) {
		c := base.Copy()
		c.Database, c.User, c.Password = name, m.Username, m.Password
		return pgx.ConnectConfig(ctx, c)
	}
	adminCfg := base.Copy()
	adminCfg.Database = name
	admin, err := pgx.ConnectConfig(ctx, adminCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.WithoutCancel(ctx))
	if _, err := admin.Exec(ctx, "CREATE TABLE writer_test (marker text PRIMARY KEY); GRANT INSERT ON writer_test TO "+oldMaterial.Username); err != nil {
		t.Fatal(err)
	}
	held, err := as(oldMaterial)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close(context.WithoutCancel(ctx))
	if _, err := held.Exec(ctx, "INSERT INTO writer_test VALUES ('old-before')"); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "GRANT CONNECT ON DATABASE "+name+" TO PUBLIC"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.RetireReleaseWriter(ctx, old); !errors.Is(err, managedpostgres.ErrConflict) {
		t.Fatalf("a remaining public connect grant must fail closed: %v", err)
	}
	if _, err := admin.Exec(ctx, "REVOKE CONNECT ON DATABASE "+name+" FROM PUBLIC"); err != nil {
		t.Fatal(err)
	}
	if _, err := held.Exec(ctx, "BEGIN; INSERT INTO writer_test VALUES ('prepared'); PREPARE TRANSACTION 'pre_"+name+"'"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, err := pgx.ConnectConfig(context.Background(), adminCfg)
		if err == nil {
			defer c.Close(context.Background())
			_, _ = c.Exec(context.Background(), "ROLLBACK PREPARED 'pre_"+name+"'")
		}
	})
	obs, err := p.RetireReleaseWriter(ctx, old)
	if err != nil || obs.PreparedTransactions == 0 {
		t.Fatalf("retirement must report the prepared transaction: %+v, %v", obs, err)
	}
	if _, err := admin.Exec(ctx, "ROLLBACK PREPARED 'pre_"+name+"'"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		obs, err := p.RetireReleaseWriter(ctx, old)
		if err != nil || obs != (managedpostgres.SessionObservation{}) {
			t.Fatalf("retirement: %+v, %v", obs, err)
		}
	}
	if _, err := held.Exec(ctx, "INSERT INTO writer_test VALUES ('old-after')"); err == nil {
		t.Fatal("old session still writes")
	}
	if _, err := p.IssueCredentials(ctx, old); !errors.Is(err, managedpostgres.ErrConflict) {
		t.Fatalf("delayed credential issuance reactivated retired writer: %v", err)
	}
	if c, err := as(oldMaterial); err == nil {
		_ = c.Close(ctx)
		t.Fatal("retired credentials still connect")
	}
	m, err := p.IssueCredentials(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	c, err := as(m)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(context.WithoutCancel(ctx))
	if _, err := c.Exec(ctx, "INSERT INTO writer_test VALUES ('new-after')"); err != nil {
		t.Fatal(err)
	}
	var entries int
	if err := admin.QueryRow(ctx, "SELECT count(*) FROM writer_test WHERE marker IN ('old-before','new-after')").Scan(&entries); err != nil || entries != 2 {
		t.Fatalf("committed evidence: %d, %v", entries, err)
	}
}
