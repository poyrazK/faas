package managedpostgres

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

var _ backupCheckStore = (*PostgresStore)(nil)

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
