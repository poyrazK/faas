package apidserver

import (
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// Attach the advisory after the preview creates the promotion token.
// Approval, execution and retry paths use the promotion plan without this read.
func (s *server) attachPromotionPostgresRecovery(r *http.Request, acct state.Account, plan *projectEnvironmentPromotionPlan, backupMaxAge time.Duration) {
	if !s.canReadPromotionPostgres(r) ||
		s.managedPostgres == nil || s.managedPostgresBindings == nil ||
		s.capGate != nil && !s.capGate.Enabled("postgres-restore", flagSubject(r, acct)) {
		return
	}
	ctx := r.Context()
	grant, _ := projectaccess.From(ctx)
	ctx, err := postgresaccess.PersonalContext(ctx, s.store, acct.ID)
	if err != nil || managedpostgres.Organization(ctx) == "" {
		return
	}
	backupMaxAge = promotionBackupPreviewAge(plan, backupMaxAge)
	if backupMaxAge > 0 && !s.nativePostgresOperationsEnabled(flagSubject(r, actorAccount(r, acct))) {
		backupMaxAge = 0
	}
	plan.Preview.PostgresRecovery = promotion.ReadPostgresRecovery(ctx, promotion.PostgresRecoveryTarget{
		AccountID: acct.ID, OrganizationID: managedpostgres.Organization(ctx), OrganizationSlug: grant.Org.Slug,
		Environment: plan.Preview.ToEnvironment, Apps: plan.Apps, ReleaseGraphMode: plan.ReleaseGraphMode, BackupMaxAge: backupMaxAge,
	}, s.store, s.managedPostgresBindings, s.managedPostgres)
}

func (s *server) canReadPromotionPostgres(r *http.Request) bool {
	p, ok := principalFrom(r)
	if !ok || !principalHasScope(p, api.ScopesManagedPostgresReadSurface) {
		return false
	}
	ctx := r.Context()
	_, shared := projectaccess.From(ctx)
	return !shared || authz.AuthorizeOrgAction(ctx, authz.OrgActionReadPostgres, nil) == nil
}
