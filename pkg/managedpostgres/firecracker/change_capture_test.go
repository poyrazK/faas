// adr: 1027, 20261112140000
package firecracker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	commitwork "github.com/onebox-faas/faas/pkg/commit"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

const testCaptureRole = commitwork.ChangesRelayRolePrefix + "0123456789abcdef0123456789abcdef"

func TestCaptureTablesMatchCommit(t *testing.T) {
	if !slices.Equal(captureTables, commitwork.CaptureTables) {
		t.Fatalf("captureTables %v != commit.CaptureTables %v", captureTables, commitwork.CaptureTables)
	}
}

func TestCaptureLoginBatchesRefuseOtherRoles(t *testing.T) {
	const verifier = "SCRAM-SHA-256$4096:c2FsdHNhbHRzYWx0c2FsdA==$c3RvcmVk:c2VydmVy"
	for _, role := range []string{"", "postgres", schemaOwner, "gregale_changes_", testCaptureRole + "0", testCaptureRole + "; DROP ROLE x", strings.ToUpper(testCaptureRole)} {
		if _, err := captureLoginSQL("app", role, verifier); err == nil {
			t.Errorf("captureLoginSQL accepted role %q", role)
		}
		if _, err := dropCaptureLoginSQL("app", role); err == nil {
			t.Errorf("dropCaptureLoginSQL accepted role %q", role)
		}
	}
	if _, err := captureLoginSQL("app", testCaptureRole, "plain'password"); err == nil {
		t.Error("captureLoginSQL accepted something other than a verifier")
	}
}

// Every login that is granted all of public gives the change outbox back in
// the same batch; the others are never granted it.
func TestCredentialBatchesTakeBackTheChangeOutbox(t *testing.T) {
	const verifier = "SCRAM-SHA-256$4096:c2FsdHNhbHRzYWx0c2FsdA==$c3RvcmVk:c2VydmVy"
	for _, access := range []managedpostgres.CredentialAccess{managedpostgres.CredentialReadOnly, managedpostgres.CredentialReadWrite,
		managedpostgres.CredentialReplicaOnly, managedpostgres.CredentialSession, managedpostgres.CredentialDataAPI, managedpostgres.CredentialMigration} {
		batch, err := credentialSQL("app", credentialRoleName(testDatabaseID, "k", access), credentialScope(testDatabaseID, "app"), access, verifier)
		if err != nil {
			t.Fatalf("%s: %v", access, err)
		}
		if granted, revoked := strings.Contains(batch, "ALL TABLES IN SCHEMA public"), strings.Contains(batch, "gregale_outbox"); granted != revoked {
			t.Errorf("%s: granted public tables %v, outbox revoked %v", access, granted, revoked)
		}
	}
}

func TestChangeCaptureLoginIsPublishedAndRemoved(t *testing.T) {
	p, sched, verifiers := newTestProvider(t)
	ctx := context.Background()
	if _, err := p.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: devSpec()}); err != nil {
		t.Fatal(err)
	}
	logins := captureLogins{provider: p, databaseID: testDatabaseID}
	if err := logins.SetCaptureLogin(ctx, testCaptureRole, "relay-password-relay-password-relay"); err != nil {
		t.Fatal(err)
	}
	if _, ok := verifiers.byID[testDatabaseID][testCaptureRole]; !ok {
		t.Fatal("the proxy never learned the relay's login")
	}
	if batch := sched.admin[len(sched.admin)-1]; strings.Contains(batch, "relay-password") {
		t.Fatal("the relay's password reached the database in plain text")
	}
	if err := logins.DropCaptureLogin(ctx, testCaptureRole); err != nil {
		t.Fatal(err)
	}
	if _, ok := verifiers.byID[testDatabaseID][testCaptureRole]; ok {
		t.Fatal("the proxy still accepts the dropped login")
	}
	// Data pipelines need logical replication, so native must not offer the
	// capability they look for.
	if _, ok := any(p).(managedpostgres.PipelineSQLProvider); ok {
		t.Fatal("native offers PipelineSQLProvider, which admits data pipelines")
	}
}

func TestChangeCaptureSessionLoginIsRevokedAfterAFailedConnect(t *testing.T) {
	p, sched, verifiers := newTestProvider(t)
	ctx := context.Background()
	if _, err := p.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: devSpec()}); err != nil {
		t.Fatal(err)
	}
	observed, err := p.Inspect(ctx, testDatabaseID)
	if err != nil {
		t.Fatal(err)
	}
	var logins []string
	p.WithConnector(func(_ context.Context, m managedpostgres.CredentialMaterial) (*pgx.Conn, error) {
		logins = append(logins, m.Username)
		return nil, errors.New("secret connection string")
	})
	d := managedpostgres.Database{ProviderResourceID: testDatabaseID, DataResourceID: observed.DataResourceID}
	run := func(managedpostgres.CaptureSession) error { t.Fatal("ran without a session"); return nil }
	if err := p.WithChangeCapture(ctx, d, run); !errors.Is(err, managedpostgres.ErrUnavailable) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("error = %v", err)
	}
	if n := len(verifiers.byID[testDatabaseID]); n != 0 {
		t.Fatalf("%d logins left after the session", n)
	}
	if last := sched.admin[len(sched.admin)-1]; !strings.Contains(last, "DROP ROLE "+logins[0]+";") {
		t.Fatalf("the session's role stays behind; last batch %q", last)
	}
	// Two sessions on one database never share a login, whose end would take
	// the other's connection with it.
	if err := p.WithChangeCapture(ctx, d, run); !errors.Is(err, managedpostgres.ErrUnavailable) || len(logins) != 2 || logins[0] == logins[1] {
		t.Fatalf("second session = %v, logins %v", err, logins)
	}
	d.DataResourceID = "replaced"
	if err := p.WithChangeCapture(ctx, d, run); !errors.Is(err, managedpostgres.ErrConflict) {
		t.Fatalf("session on replaced data = %v, want ErrConflict", err)
	}
}

type captureAcceptor struct{ events []commitwork.Event }

func (a *captureAcceptor) Accept(_ context.Context, event commitwork.Event) (commitwork.Receipt, error) {
	a.events = append(a.events, event)
	return commitwork.Receipt{ID: uuid.NewString(), InvocationID: uuid.NewString()}, nil
}

// exerciseChangeCapture runs the managed lifecycle on a ready database: the
// install, a redeploy, app writes, the relay's delivery, and the removal.
func exerciseChangeCapture(ctx context.Context, t *testing.T, p *Provider, id string, connect Connector) {
	t.Helper()
	p.WithConnector(connect)
	observed, err := p.Inspect(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	d := managedpostgres.Database{ProviderResourceID: id, DataResourceID: observed.DataResourceID}
	login := func(key string, access managedpostgres.CredentialAccess) *pgx.Conn {
		t.Helper()
		m, err := p.IssueCredentials(ctx, managedpostgres.CredentialRequest{ProviderResourceID: id, IdentityKey: key, Access: access})
		if err != nil {
			t.Fatalf("issue %s: %v", access, err)
		}
		conn, err := connect(ctx, m)
		if err != nil {
			t.Fatalf("connect %s: %v", access, err)
		}
		t.Cleanup(func() { _ = conn.Close(context.WithoutCancel(ctx)) })
		return conn
	}
	exec := func(conn *pgx.Conn, sql string) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	denied := func(conn *pgx.Conn, sql string) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql); pgState(err) != "42501" {
			t.Errorf("%s = %v, want 42501", sql, err)
		}
	}
	early := login("capture-early", managedpostgres.CredentialReadWrite)
	migration := login("capture-mig", managedpostgres.CredentialMigration)
	exec(migration, `CREATE TABLE public.orders (id int PRIMARY KEY, status text NOT NULL, card text)`)

	source := uuid.NewString()
	role, err := commitwork.ChangesRelayRole(source)
	if err != nil {
		t.Fatal(err)
	}
	password, err := commitwork.NewRelayPassword()
	if err != nil {
		t.Fatal(err)
	}
	// The relay reaches the same endpoint as any other login.
	relayLogin, err := p.IssueCredentials(ctx, managedpostgres.CredentialRequest{ProviderResourceID: id, IdentityKey: "capture-early", Access: managedpostgres.CredentialReadWrite})
	if err != nil {
		t.Fatal(err)
	}
	relayLogin.Username, relayLogin.Password = role, password
	inTx := func(newLogin bool, run func(pgx.Tx, string) error) error {
		return p.WithChangeCapture(ctx, d, func(s managedpostgres.CaptureSession) error {
			if newLogin {
				if err := s.Logins.SetCaptureLogin(ctx, role, password); err != nil {
					return err
				}
			}
			tx, err := s.Conn.Begin(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if err := run(tx, s.SchemaOwner); err != nil {
				return err
			}
			return tx.Commit(ctx)
		})
	}
	install := func(tx pgx.Tx, owner string) error {
		_, err := commitwork.InstallChanges(ctx, tx, commitwork.ChangesInstall{SourceID: source, PreserveRelayPassword: true, SchemaOwner: owner,
			Feeds: []commitwork.ChangeFeed{{Name: "orders", Table: "orders", Columns: []string{"id", "status"}}}})
		return err
	}
	for _, step := range []struct {
		name  string
		login bool
	}{{"install", true}, {"redeploy", false}, {"new password", true}} {
		if err := inTx(step.login, install); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
	}

	// Another app's session on the same database starts and ends inside this
	// one, which must keep its connection.
	sessionLogins := func() (n int) {
		t.Helper()
		if err := migration.QueryRow(ctx, `SELECT count(*) FROM pg_roles WHERE rolname LIKE 'gregale\_mig\_%'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := sessionLogins()
	if err := inTx(false, func(tx pgx.Tx, _ string) error {
		if err := inTx(false, func(pgx.Tx, string) error { return nil }); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "SELECT 1")
		return err
	}); err != nil {
		t.Fatalf("a second capture session ended the first: %v", err)
	}
	if after := sessionLogins(); after != before {
		t.Fatalf("capture sessions left %d logins", after-before)
	}

	late, reader := login("capture-late", managedpostgres.CredentialReadWrite), login("capture-ro", managedpostgres.CredentialReadOnly)
	exec(early, `INSERT INTO public.orders VALUES (1, 'new', '4242')`)
	exec(late, `UPDATE public.orders SET status = 'paid' WHERE id = 1`)
	exec(late, `UPDATE public.orders SET card = '0000' WHERE id = 1`)
	for _, conn := range []*pgx.Conn{early, late, reader} {
		denied(conn, `SELECT * FROM public.gregale_outbox`)
		denied(conn, `INSERT INTO public.gregale_outbox(event_id,event_type,payload) VALUES (gen_random_uuid(),'database.orders.insert','{}')`)
		denied(conn, `DELETE FROM public.gregale_changes_heads`)
	}

	relayConn, err := connect(ctx, relayLogin)
	if err != nil {
		t.Fatalf("relay login: %v", err)
	}
	poolConfig, err := pgxpool.ParseConfig("")
	if err != nil {
		t.Fatal(err)
	}
	poolConfig.ConnConfig = relayConn.Config()
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	denied(relayConn, `SELECT * FROM public.orders`)
	denied(relayConn, `CREATE TABLE public.evil (id int)`)
	if err := commitwork.QualifySchemaVersion(ctx, pool, 1); err != nil {
		t.Fatalf("qualify schema: %v", err)
	}
	if err := commitwork.QualifySource(ctx, pool, source); err != nil {
		t.Fatalf("qualify source: %v", err)
	}
	acceptor := &captureAcceptor{}
	relay := commitwork.Relay{ContractVersion: 1, SourceID: source, Pool: pool, Acceptor: acceptor}
	if n, err := relay.Tick(ctx); err != nil || n != 2 || len(acceptor.events) != 2 {
		t.Fatalf("relay tick: accepted=%d err=%v events=%d, want 2", n, err, len(acceptor.events))
	}
	if first, second := acceptor.events[0], acceptor.events[1]; first.Type != "database.orders.insert" || second.Type != "database.orders.update" ||
		strings.Contains(string(first.Data)+string(second.Data), "4242") {
		t.Fatalf("events = %+v", acceptor.events)
	}
	if n, err := relay.Tick(ctx); err != nil || n != 0 {
		t.Fatalf("second tick redelivered %d, %v", n, err)
	}

	for range 2 { // removal repeats safely
		if err := inTx(false, func(tx pgx.Tx, owner string) error {
			_, err := commitwork.RemoveChangesKeepingLogin(ctx, tx, source, owner)
			return err
		}); err != nil {
			t.Fatalf("remove: %v", err)
		}
		if err := (captureLogins{provider: p, databaseID: id}).DropCaptureLogin(ctx, role); err != nil {
			t.Fatalf("drop login: %v", err)
		}
	}
	if _, err := relayConn.Exec(ctx, "SELECT 1"); err == nil {
		t.Error("the relay's session survived its login")
	}
	if conn, err := connect(ctx, relayLogin); err == nil {
		_ = conn.Close(ctx)
		t.Error("the dropped relay login still connects")
	}
	var left bool
	if err := migration.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, role).Scan(&left); err != nil || left {
		t.Errorf("relay role left after removal: %v, %v", left, err)
	}
	exec(late, `UPDATE public.orders SET status = 'shipped' WHERE id = 1`)
	var waiting int
	if err := migration.QueryRow(ctx, `SELECT count(*) FROM public.gregale_outbox WHERE accepted_at IS NULL`).Scan(&waiting); err != nil || waiting != 0 {
		t.Errorf("%d changes captured after removal, %v", waiting, err)
	}
}

func TestChangeCaptureOnPostgres(t *testing.T) {
	dsn := os.Getenv("FAAS_DBVM_SQL_DSN")
	if dsn == "" {
		t.Skip("FAAS_DBVM_SQL_DSN (a disposable PostgreSQL superuser DSN) not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	base, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	dbName := "gregale_t" + hex.EncodeToString(suffix)
	cfg, err := ParseConfig(managedpostgres.BackendConfig{Region: "eu-central", Settings: map[string]string{settingHostSuffix: "db.test", settingDatabase: dbName}})
	if err != nil {
		t.Fatal(err)
	}
	cfg.CredentialKey = testCredentialKey
	sched := newFakeScheduler()
	sched.adminRun = psqlAdmin(t, dsn)
	p, err := New(cfg, sched, newFakeVerifiers())
	if err != nil {
		t.Fatal(err)
	}
	super, err := pgx.ConnectConfig(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = super.Exec(ctx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
		_, _ = super.Exec(ctx, "GRANT CONNECT ON DATABASE postgres, template1 TO PUBLIC")
		_ = super.Close(ctx)
	})
	id := uuid.NewString()
	if _, err := p.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: id, Spec: devSpec()}); err != nil {
		t.Fatal(err)
	}
	exerciseChangeCapture(ctx, t, p, id, func(ctx context.Context, m managedpostgres.CredentialMaterial) (*pgx.Conn, error) {
		c := base.Copy()
		c.User, c.Password, c.Database, c.TLSConfig, c.Fallbacks = m.Username, m.Password, dbName, nil, nil
		return pgx.ConnectConfig(ctx, c)
	})
}
