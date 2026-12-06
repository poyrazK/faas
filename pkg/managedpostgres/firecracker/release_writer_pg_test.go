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
	next.IdentityKey = releaseWriterIdentityPrefix + uuid.NewString()
	rival := next
	rival.IdentityKey = releaseWriterIdentityPrefix + uuid.NewString()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = super.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		_, _ = super.Exec(ctx, "GRANT CONNECT ON DATABASE postgres, template1 TO PUBLIC")
		for _, req := range []managedpostgres.CredentialRequest{old, next, rival} {
			_, _ = super.Exec(ctx, "DROP ROLE IF EXISTS "+credentialRoleName(id, req.IdentityKey, req.Access))
		}
		_ = super.Close(ctx)
	})
	if _, err := p.RetireReleaseWriter(ctx, next); !errors.Is(err, managedpostgres.ErrConflict) {
		t.Fatalf("missing role must not be accepted as retired: %v", err)
	}
	if _, err := p.IssueCredentials(ctx, next); !errors.Is(err, managedpostgres.ErrInvalid) {
		t.Fatalf("ordinary issuance must reject a reserved writer: %v", err)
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
	if _, err := p.AdmitReleaseWriter(ctx, old, next); !errors.Is(err, managedpostgres.ErrConflict) {
		t.Fatalf("a live source must prevent admission: %v", err)
	}
	if err := p.CheckReleaseWriter(ctx, old); err != nil {
		t.Fatalf("eligible live writer should pass retirement dry run: %v", err)
	}
	if peer, err := as(oldMaterial); err != nil {
		t.Fatalf("dry run changed old writer login: %v", err)
	} else {
		_ = peer.Close(context.WithoutCancel(ctx))
	}
	role := "gregale_test_member_" + uuid.NewString()[:8]
	if _, err := admin.Exec(ctx, "CREATE ROLE "+role+"; GRANT "+role+" TO "+oldMaterial.Username); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = super.Exec(context.Background(), "DROP ROLE IF EXISTS "+role) })
	if err := p.CheckReleaseWriter(ctx, old); !errors.Is(err, managedpostgres.ErrConflict) {
		t.Fatalf("role membership must fail before traffic preparation: %v", err)
	}
	if _, err := admin.Exec(ctx, "REVOKE "+role+" FROM "+oldMaterial.Username); err != nil {
		t.Fatal(err)
	}
	if _, err := held.Exec(ctx, "INSERT INTO writer_test VALUES ('old-before')"); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "GRANT CONNECT ON DATABASE "+name+" TO PUBLIC"); err != nil {
		t.Fatal(err)
	}
	if err := p.CheckReleaseWriter(ctx, old); !errors.Is(err, managedpostgres.ErrConflict) {
		t.Fatalf("effective public connect must fail preflight: %v", err)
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
	seal, err := retireReleaseWriterSQL(name, oldMaterial.Username, credentialScope(id, name))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.admin(ctx, id, seal); err != nil {
		t.Fatal(err)
	}
	if _, err := held.Exec(ctx, "SELECT 1"); err != nil {
		t.Fatalf("positive control: old backend must still be open after the login seal: %v", err)
	}
	if _, err := held.Exec(ctx, "INSERT INTO writer_test VALUES ('late-auth')"); err == nil {
		t.Fatal("an existing backend retained app storage privileges after the seal")
	}
	if _, err := p.AdmitReleaseWriter(ctx, old, next); !errors.Is(err, managedpostgres.ErrConflict) {
		t.Fatalf("sealing login is not proof that the old session drained: %v", err)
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
	if _, err := p.AdmitReleaseWriter(ctx, old, next); !errors.Is(err, managedpostgres.ErrConflict) {
		t.Fatalf("outstanding prepared work must prevent admission: %v", err)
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
	type result struct {
		req managedpostgres.CredentialRequest
		m   managedpostgres.CredentialMaterial
		err error
	}
	results := make(chan result, 2)
	for _, req := range []managedpostgres.CredentialRequest{next, rival} {
		go func() {
			m, err := p.AdmitReleaseWriter(ctx, old, req)
			results <- result{req, m, err}
		}()
	}
	winner, loser := <-results, <-results
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || !errors.Is(loser.err, managedpostgres.ErrConflict) {
		t.Fatalf("exactly one candidate must win: winner error %v, loser error %v", winner.err, loser.err)
	}
	if _, err := p.RetireReleaseWriter(ctx, old); err != nil {
		t.Fatalf("retiring again must preserve the successor claim: %v", err)
	}
	if _, err := p.AdmitReleaseWriter(ctx, old, loser.req); !errors.Is(err, managedpostgres.ErrConflict) {
		t.Fatalf("a repeat retirement must not admit a second successor: %v", err)
	}
	m, err := p.AdmitReleaseWriter(ctx, old, winner.req)
	if err != nil || m.Username != winner.m.Username {
		t.Fatalf("lost reply recovery must return the exact admitted successor: %v", err)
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
	if _, err := p.RetireReleaseWriter(ctx, winner.req); err != nil {
		t.Fatal(err)
	}
	if _, err := p.AdmitReleaseWriter(ctx, old, winner.req); !errors.Is(err, managedpostgres.ErrConflict) {
		t.Fatalf("an old request must not reopen a subsequently retired successor: %v", err)
	}
}
