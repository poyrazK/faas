package state

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ProjectEnvironmentPromotionBackupReceiptReader interface {
	ProjectEnvironmentPromotionBackupReceipt(ctx context.Context, accountID, projectID, promotionID string) (*api.ProjectPromotionBackupReceipt, error)
}

func insertProjectEnvironmentPromotionBackupReceipt(ctx context.Context, db sqlc.DBTX, promotionID string, receipt *api.ProjectPromotionBackupReceipt) error {
	raw, err := json.Marshal(receipt)
	if err != nil {
		return fmt.Errorf("encode promotion backup receipt: %w", err)
	}
	_, err = db.Exec(ctx, `
		insert into project_environment_promotion_backup_receipts (promotion_id, receipt)
		values ($1, $2::jsonb)
	`, promotionID, raw)
	return mapErr(err)
}

func (s *PgStore) ProjectEnvironmentPromotionBackupReceipt(ctx context.Context, accountID, projectID, promotionID string) (*api.ProjectPromotionBackupReceipt, error) {
	return readPromotionBackupReceiptDB(ctx, s.pool, accountID, projectID, promotionID)
}

func readPromotionBackupReceiptDB(ctx context.Context, db sqlc.DBTX, accountID, projectID, promotionID string) (*api.ProjectPromotionBackupReceipt, error) {
	var raw []byte
	err := db.QueryRow(ctx, `
		select r.receipt from project_environment_promotion_backup_receipts r
		join project_environment_promotions p on p.id=r.promotion_id
		where p.account_id=$1 and p.project_id=$2 and p.id=$3
	`, accountID, projectID, promotionID).Scan(&raw)
	if err != nil {
		return nil, mapErr(err)
	}
	var receipt api.ProjectPromotionBackupReceipt
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return nil, fmt.Errorf("decode promotion backup receipt: %w", err)
	}
	if !receipt.Valid() {
		return nil, ErrProjectEnvironmentBackupGateUnavailable
	}
	return &receipt, nil
}
