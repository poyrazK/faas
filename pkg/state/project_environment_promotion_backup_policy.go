package state

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var (
	ErrProjectEnvironmentBackupProtection      = errors.New("a promotion backup policy requires a protected environment")
	ErrProjectEnvironmentBackupWarning         = errors.New("the warning window must be shorter than the enabled backup policy maximum age")
	ErrProjectEnvironmentBackupPolicyChanged   = errors.New("promotion backup policy changed")
	ErrProjectEnvironmentBackupGateUnavailable = errors.New("promotion backup evidence is unavailable")
)

type ProjectEnvironmentProtectionUpdate struct {
	Protected               *bool
	BackupMaxAgeSeconds     *int64
	BackupWarnBeforeSeconds *int64
}

func (u ProjectEnvironmentProtectionUpdate) valid() bool {
	return (u.Protected != nil || u.BackupMaxAgeSeconds != nil || u.BackupWarnBeforeSeconds != nil) &&
		(u.BackupMaxAgeSeconds == nil || api.ValidPromotionBackupMaxAgeSeconds(*u.BackupMaxAgeSeconds)) &&
		(u.BackupWarnBeforeSeconds == nil || api.ValidPromotionBackupMaxAgeSeconds(*u.BackupWarnBeforeSeconds))
}

func (u ProjectEnvironmentProtectionUpdate) protectionAllowsPolicy(env ProjectEnvironment) bool {
	if u.Protected != nil {
		env.Protected = *u.Protected
	}
	if u.BackupMaxAgeSeconds != nil {
		env.PromotionBackupMaxAgeSeconds = *u.BackupMaxAgeSeconds
	}
	return env.Protected || env.PromotionBackupMaxAgeSeconds == 0
}

func (u ProjectEnvironmentProtectionUpdate) backupWarningSettings(env ProjectEnvironment) (int64, bool) {
	maxAge, warn := env.PromotionBackupMaxAgeSeconds, env.PromotionBackupWarnBeforeSeconds
	if u.BackupMaxAgeSeconds != nil {
		maxAge = *u.BackupMaxAgeSeconds
		if maxAge == 0 {
			warn = 0
		}
	}
	if u.BackupWarnBeforeSeconds != nil {
		warn = *u.BackupWarnBeforeSeconds
	}
	return warn, warn == 0 || warn < maxAge
}

// ProjectEnvironmentPromotionBackupAdmission carries the reviewed policy and
// lets the API evaluate evidence in the admission transaction's snapshot.
type ProjectEnvironmentPromotionBackupAdmission struct {
	EnvironmentID  string
	PolicyRevision int64
	Check          func(context.Context, sqlc.DBTX) (*api.ProjectPromotionBackupReceipt, error)
}

type promotionBackupAdmissionContextKey struct{}

func WithProjectEnvironmentPromotionBackupAdmission(ctx context.Context, admission ProjectEnvironmentPromotionBackupAdmission) context.Context {
	return context.WithValue(ctx, promotionBackupAdmissionContextKey{}, admission)
}

func promotionBackupAdmission(ctx context.Context) ProjectEnvironmentPromotionBackupAdmission {
	admission, _ := ctx.Value(promotionBackupAdmissionContextKey{}).(ProjectEnvironmentPromotionBackupAdmission)
	return admission
}

// Lock the registered target for the rest of admission. A policy update
// races either before this snapshot or after the admitted promotion.
func checkPromotionBackupAdmissionDB(ctx context.Context, tx pgx.Tx, promotion ProjectEnvironmentPromotion, admission ProjectEnvironmentPromotionBackupAdmission) (*api.ProjectPromotionBackupReceipt, error) {
	var id string
	var revision, maxAge int64
	err := tx.QueryRow(ctx, `
		select e.id, e.promotion_backup_policy_revision, e.promotion_backup_max_age_seconds
		  from project_environments e join projects p on p.id=e.project_id
		 where p.account_id=$1 and e.project_id=$2 and e.slug=$3
		 for share of e
	`, promotion.AccountID, promotion.ProjectID, promotion.ToEnvironment).Scan(&id, &revision, &maxAge)
	if errors.Is(err, pgx.ErrNoRows) {
		if admission.EnvironmentID != "" {
			return nil, ErrProjectEnvironmentBackupPolicyChanged
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if admission.EnvironmentID != "" && (id != admission.EnvironmentID || revision != admission.PolicyRevision) {
		return nil, ErrProjectEnvironmentBackupPolicyChanged
	}
	if maxAge == 0 {
		return nil, nil
	}
	if admission.Check == nil || admission.EnvironmentID == "" {
		return nil, ErrProjectEnvironmentBackupGateUnavailable
	}
	receipt, err := admission.Check(ctx, tx)
	if err != nil {
		return nil, err
	}
	if receipt == nil || !receipt.Valid() || receipt.EnvironmentID != id ||
		receipt.Policy.Revision != revision || receipt.Policy.MaxAgeSeconds != maxAge {
		return nil, ErrProjectEnvironmentBackupGateUnavailable
	}
	return receipt, nil
}

func (m *MemStore) checkPromotionBackupAdmissionLocked(ctx context.Context, promotion ProjectEnvironmentPromotion) error {
	admission := promotionBackupAdmission(ctx)
	for _, env := range m.projectEnvironments {
		if env.ProjectID != promotion.ProjectID || env.Slug != promotion.ToEnvironment {
			continue
		}
		if admission.EnvironmentID != "" && (env.ID != admission.EnvironmentID || env.PromotionBackupPolicyRevision != admission.PolicyRevision) {
			return ErrProjectEnvironmentBackupPolicyChanged
		}
		// The in-memory store has no transactional portable backup catalog.
		if env.PromotionBackupMaxAgeSeconds != 0 {
			return ErrProjectEnvironmentBackupGateUnavailable
		}
		return nil
	}
	if admission.EnvironmentID != "" {
		return ErrProjectEnvironmentBackupPolicyChanged
	}
	return nil
}
