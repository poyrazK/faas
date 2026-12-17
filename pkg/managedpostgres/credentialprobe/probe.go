// Package credentialprobe verifies delivered SQL credentials without control-plane dependencies.
package credentialprobe

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/managedpostgres/credentialprobe/sqlc"
	"github.com/onebox-faas/faas/pkg/managedpostgres/pgerrors"
)

// Access identifies the intended SQL privileges of the delivered credential.
type Access string

const (
	ReadWrite   Access = "read_write"
	ReadOnly    Access = "read_only"
	ReplicaOnly Access = "replica_only"
	Migration   Access = "migration"
)

// ConnectCredentialSQL opens a private TLS connection without inheriting host
// PGOPTIONS or accepting additional URI parameters. Callers must close it and
// keep both the connection string and driver errors out of reports and logs.
func ConnectCredentialSQL(ctx context.Context, dsn string) (*pgx.Conn, error) {
	config, err := CredentialSQLConfig(dsn)
	if err != nil {
		return nil, pgerrors.ErrInvalid
	}
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && (pgErr.Code == pgerrcode.InvalidPassword || pgErr.Code == pgerrcode.InvalidAuthorizationSpecification) {
			return nil, pgerrors.ErrAuthenticationFailed
		}
		return nil, pgerrors.ErrUnavailable
	}
	return conn, nil
}

// VerifyCredentialSQL authenticates without writing customer data. ACL evidence
// cannot establish data correctness or connectivity from an application VM.
func VerifyCredentialSQL(ctx context.Context, dsn string, access Access, major int) error {
	config, err := CredentialSQLConfig(dsn)
	if err != nil || !probeable(access, major) {
		return pgerrors.ErrInvalid
	}
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return pgerrors.ErrUnavailable
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = conn.Close(cleanup)
	}()
	return VerifyCredentialConn(ctx, conn, access, major)
}

// VerifyCredentialConn runs VerifyCredentialSQL's checks on a connection that
// is already open as the credential's login, to the credential's database, and
// not inside a transaction. It rolls back the read-only transaction it opens,
// so it writes nothing. A refusal wraps
// pgerrors.ErrConflict with the name of the check that failed; refusals never
// carry the login, the database or a driver error.
func VerifyCredentialConn(ctx context.Context, conn *pgx.Conn, access Access, major int) error {
	if !probeable(access, major) {
		return pgerrors.ErrInvalid
	}
	replicaOnly := access == ReplicaOnly
	if replicaOnly {
		access = ReadOnly
	}
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return pgerrors.ErrUnavailable
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = tx.Rollback(cleanup)
	}()
	if replicaOnly {
		var inRecovery bool
		if err := tx.QueryRow(ctx, "SELECT pg_catalog.pg_is_in_recovery()").Scan(&inRecovery); err != nil {
			return pgerrors.ErrUnavailable
		}
		if !inRecovery {
			return refused("primary, not a replica")
		}
	}
	row, err := sqlc.New().ProbeManagedPostgresCredential(ctx, tx, string(access))
	if err != nil {
		return pgerrors.ErrUnavailable
	}
	config := conn.Config()
	switch {
	case row.Login != config.User || row.DatabaseName != config.Database:
		return refused("login or database identity")
	case int(row.VersionNum)/10000 != major:
		return refused("server major version")
	case !row.ReadOnly:
		return refused("read-only transaction")
	case !row.RowSecurity:
		return refused("row security")
	case !row.SchemaUsage:
		return refused("schema public usage")
	case !row.DataAccess.Valid || !row.DataAccess.Bool:
		return refused("table and sequence privileges")
	case !row.UnsafeRole.Valid || row.UnsafeRole.Bool:
		return refused("role attributes")
	case !row.ElevatedRuntime.Valid || row.ElevatedRuntime.Bool:
		return refused("database privileges or role memberships")
	case access == Migration && !row.SchemaCreate:
		return refused("schema public create")
	case access != Migration && row.EffectiveUser != row.Login:
		return refused("effective role")
	case access != Migration && row.SchemaCreate:
		return refused("schema public create")
	}
	return nil
}

func probeable(access Access, major int) bool {
	return major >= 1 && (access == ReadWrite || access == ReadOnly || access == ReplicaOnly || access == Migration)
}

// refused names the failed check. Check names are fixed text, safe to log.
func refused(check string) error {
	return fmt.Errorf("%w: credential failed the %s check", pgerrors.ErrConflict, check)
}

// CredentialSQLConfig returns a TLS-only driver configuration suitable for
// private connections or application pools. It excludes host PGOPTIONS and
// unsafe URI parameters. Callers must not log the configuration or its DSN.
func CredentialSQLConfig(dsn string) (*pgx.ConnConfig, error) {
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.User == nil || u.User.Username() == "" || u.Hostname() == "" || u.Fragment != "" || !strings.HasPrefix(u.Path, "/") || len(u.Path) < 2 {
		return nil, pgerrors.ErrInvalid
	}
	if password, ok := u.User.Password(); !ok || password == "" {
		return nil, pgerrors.ErrInvalid
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(query) != 1 || len(query["sslmode"]) != 1 {
		return nil, pgerrors.ErrInvalid
	}
	switch query.Get("sslmode") {
	case "require", "verify-ca", "verify-full":
	default:
		return nil, pgerrors.ErrInvalid
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil || config.TLSConfig == nil || strings.ContainsAny(config.Host, "/\\\x00") {
		return nil, pgerrors.ErrInvalid
	}
	config.TLSConfig.MinVersion = tls.VersionTLS12
	for _, fallback := range config.Fallbacks {
		if fallback.TLSConfig == nil {
			return nil, pgerrors.ErrInvalid
		}
		fallback.TLSConfig.MinVersion = tls.VersionTLS12
	}
	config.RuntimeParams = map[string]string{"client_encoding": "UTF8", "standard_conforming_strings": "on"} // Exclude host PGOPTIONS.
	config.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	return config, nil
}
