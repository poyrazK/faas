package managedpg

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/managedpostgres/credentialdelivery"
	"github.com/onebox-faas/faas/pkg/managedpostgres/credentialprobe"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

type BackupVerificationDatabases struct{ *managedpostgres.Service }

func (d BackupVerificationDatabases) CheckBackupVerificationTarget(ctx context.Context, account, target string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	const access = managedpostgres.CredentialReadWrite
	return d.WithMigrationRehearsalCredential(ctx, account, target, access, func(material managedpostgres.CredentialMaterial) error {
		dsn, err := credentialdelivery.ConnectionURL(access, material)
		if err != nil {
			return err
		}
		conn, err := credentialprobe.ConnectCredentialSQL(ctx, dsn)
		if err != nil {
			return err
		}
		defer func() {
			closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			defer cancel()
			_ = conn.Close(closeCtx)
		}()
		var one int
		err = pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT 1").Scan(&one)
		})
		if err == nil {
			if one != 1 {
				return managedpostgres.ErrConflict
			}
			return nil
		}
		switch postgresrehearsal.SQLFailureCode(err) {
		case "rehearsal_unavailable", "statement_timed_out":
			return managedpostgres.ErrUnavailable
		default:
			return err
		}
	})
}
