package managedpostgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ backupCheckStore = (*PostgresStore)(nil)

// CheckRecordedBackup evaluates backup evidence inside the caller's catalog
// transaction. The caller must already have authorized the database.
func CheckRecordedBackup(ctx context.Context, tx sqlc.DBTX, databaseID pgtype.UUID, at time.Time, maxAge time.Duration) (api.ManagedPostgresBackupCheck, error) {
	evidence, err := readRecoveryBackupRecords(ctx, tx, []pgtype.UUID{databaseID})
	if err != nil {
		return api.ManagedPostgresBackupCheck{}, err
	}
	id := databaseID.String()
	return assessBackupCheck(id, evidence[id], at, maxAge), nil
}

func (s *PostgresStore) readBackupCheckEvidence(ctx context.Context, accountID, databaseID string) (recordedRecoveryBackup, error) {
	return retryPostgresRecoverySnapshot(func() (recordedRecoveryBackup, error) {
		var evidence recordedRecoveryBackup
		err := pgx.BeginTxFunc(ctx, s.catalog, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
			db, err := getPostgresCustomerDatabase(ctx, tx, accountID, databaseID)
			if err != nil {
				return err
			}
			switch db.State {
			case StateDeleted:
				return ErrNotFound
			case StateDeleting:
				return ErrNotReady
			}
			records, err := readRecoveryBackupRecords(ctx, tx, []pgtype.UUID{databaseNullableUUID(db.ID)})
			if err != nil {
				return err
			}
			evidence = records[db.ID]
			return nil
		})
		return evidence, err
	})
}
