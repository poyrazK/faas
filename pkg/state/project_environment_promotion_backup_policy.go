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

type promotionBackupPolicySnapshot struct {
	EnvironmentID string `json:"environment_id"`
	Revision      int64  `json:"revision"`
	MaxAgeSeconds int64  `json:"max_age_seconds"`
}

// Hold the environment row through admission or dispatch so policy updates
// cannot race the decision to accept the promotion or start its workloads.
func lockPromotionBackupPolicyDB(ctx context.Context, tx pgx.Tx, promotion ProjectEnvironmentPromotion) (promotionBackupPolicySnapshot, error) {
	var policy promotionBackupPolicySnapshot
	err := tx.QueryRow(ctx, `
		select e.id, e.promotion_backup_policy_revision, e.promotion_backup_max_age_seconds
		  from project_environments e join projects p on p.id=e.project_id
		 where p.account_id=$1 and e.project_id=$2 and e.slug=$3
		 for share of e
	`, promotion.AccountID, promotion.ProjectID, promotion.ToEnvironment).Scan(&policy.EnvironmentID, &policy.Revision, &policy.MaxAgeSeconds)
	if errors.Is(err, pgx.ErrNoRows) {
		return promotionBackupPolicySnapshot{}, nil
	}
	return policy, err
}

func checkPromotionBackupAdmissionDB(ctx context.Context, tx pgx.Tx, policy promotionBackupPolicySnapshot, admission ProjectEnvironmentPromotionBackupAdmission) (*api.ProjectPromotionBackupReceipt, error) {
	if admission.EnvironmentID != "" && (policy.EnvironmentID != admission.EnvironmentID || policy.Revision != admission.PolicyRevision) {
		return nil, ErrProjectEnvironmentBackupPolicyChanged
	}
	if policy.MaxAgeSeconds == 0 {
		return nil, nil
	}
	if admission.Check == nil || admission.EnvironmentID == "" {
		return nil, ErrProjectEnvironmentBackupGateUnavailable
	}
	receipt, err := admission.Check(ctx, tx)
	if err != nil {
		return nil, err
	}
	if receipt == nil || !receipt.Valid() || receipt.EnvironmentID != policy.EnvironmentID ||
		receipt.Policy.Revision != policy.Revision || receipt.Policy.MaxAgeSeconds != policy.MaxAgeSeconds {
		return nil, ErrProjectEnvironmentBackupGateUnavailable
	}
	return receipt, nil
}

func (m *MemStore) promotionBackupPolicyLocked(promotion ProjectEnvironmentPromotion) promotionBackupPolicySnapshot {
	for _, env := range m.projectEnvironments {
		if env.AccountID == promotion.AccountID && env.ProjectID == promotion.ProjectID && env.Slug == promotion.ToEnvironment {
			return promotionBackupPolicySnapshot{env.ID, env.PromotionBackupPolicyRevision, env.PromotionBackupMaxAgeSeconds}
		}
	}
	return promotionBackupPolicySnapshot{}
}

func checkPromotionBackupAdmissionMemory(policy promotionBackupPolicySnapshot, admission ProjectEnvironmentPromotionBackupAdmission) error {
	if admission.EnvironmentID != "" && (policy.EnvironmentID != admission.EnvironmentID || policy.Revision != admission.PolicyRevision) {
		return ErrProjectEnvironmentBackupPolicyChanged
	}
	// The in-memory store has no transactional portable backup catalog.
	if policy.MaxAgeSeconds != 0 {
		return ErrProjectEnvironmentBackupGateUnavailable
	}
	return nil
}

func checkQueuedPromotionBackupPolicy(current promotionBackupPolicySnapshot, approved *promotionBackupPolicySnapshot) error {
	if approved != nil {
		if current != *approved {
			return ErrProjectEnvironmentBackupPolicyChanged
		}
	} else if current.Revision != 0 || current.MaxAgeSeconds != 0 {
		// Older captures omitted disabled policies. A non-default policy
		// without a saved revision requires a new approval.
		return ErrProjectEnvironmentBackupPolicyChanged
	}
	return nil
}

func checkQueuedPromotionBackupPolicyDB(ctx context.Context, tx pgx.Tx, p ProjectEnvironmentPromotion, approved *promotionBackupPolicySnapshot) error {
	current, err := lockPromotionBackupPolicyDB(ctx, tx, p)
	if err != nil {
		return err
	}
	if approved == nil {
		receipt, err := readPromotionBackupReceiptDB(ctx, tx, p.AccountID, p.ProjectID, p.ID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if receipt != nil {
			approved = &promotionBackupPolicySnapshot{receipt.EnvironmentID, receipt.Policy.Revision, receipt.Policy.MaxAgeSeconds}
		}
	}
	return checkQueuedPromotionBackupPolicy(current, approved)
}
