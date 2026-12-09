package state

import (
	"context"
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// PromotionRepairCheck carries the attributed path and draft authorized by APID.
type PromotionRepairCheck struct {
	SourceHash string
	Repository string
	Path       string
}

type promotionRepairCheckKey struct{}

func ContextWithPromotionRepairCheck(ctx context.Context, check PromotionRepairCheck) context.Context {
	return context.WithValue(ctx, promotionRepairCheckKey{}, check)
}

// Hold the original receipt and draft through commit so re-registration cannot
// replace the approved PR while traffic and its verification job are written.
func enqueuePromotionRepairVerification(ctx context.Context, tx sqlc.DBTX, receipt api.DeploymentPromotionReceipt, target api.ProductionRepairVerificationTarget) error {
	check, ok := ctx.Value(promotionRepairCheckKey{}).(PromotionRepairCheck)
	if !ok || !api.ValidPreviewReviewPath(check.Path) || receipt.AttemptID == target.FromPromotion {
		return ErrReleaseReviewChanged
	}
	var source string
	err := tx.QueryRow(ctx, `
		select attempt_id from deployment_promotion_receipts
		where app_id=$1::uuid and attempt_id=$2 and scope='default' and request_hash=$3
		  and repair_draft->>'pr_number'=$4::integer::text
		  and repair_draft->>'fix_commit'=$5
		  and lower(repair_draft->>'repository')=lower($6)
		for share`, receipt.AppID, target.FromPromotion, check.SourceHash, target.PRNumber, target.FixCommitSHA, check.Repository).Scan(&source)
	if err != nil {
		if errors.Is(mapErr(err), ErrNotFound) {
			return ErrReleaseReviewChanged
		}
		return err
	}
	var exact bool
	err = tx.QueryRow(ctx, `
		select exists (
			select 1 from pr_preview_production_reviews p
			join apps a on a.id=p.app_id and a.account_id=p.account_id and a.org_id is not distinct from p.org_id
			join deployments d on d.id=p.candidate_deployment_id and d.app_id=p.app_id and d.commit_sha=p.merge_commit_sha
			where p.app_id=$1::uuid and p.candidate_deployment_id=$2::uuid
			  and lower(p.repository)=lower($3) and p.pr_number=$4 and p.preview_commit_sha=$5
			  and p.preview_deployment_id=$6::uuid and p.preview_verified_path=$7 and p.preview_verified_at is not null
		)`, receipt.AppID, receipt.DeploymentID, check.Repository, target.PRNumber,
		target.FixCommitSHA, target.PreviewDeploymentID, check.Path).Scan(&exact)
	if err != nil {
		return err
	}
	if !exact {
		return ErrReleaseReviewChanged
	}
	return enqueueProductionRepairCheck(ctx, tx, receipt, target, check.Path)
}
