package apidserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresexport"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func environmentBackupBatchAuthority(r *http.Request) postgresexport.BackupBatchAuthority {
	_, key, _, _ := authmw.PrincipalFrom(r)
	if key != nil {
		return postgresexport.BackupBatchAuthority{KeyID: key.ID}
	}
	if session, ok := authmw.SessionFromContext(r); ok {
		expiry := authmw.SessionExpiry(r.Context())
		if expiry.After(time.Now()) {
			return postgresexport.BackupBatchAuthority{SessionID: session.ID, ExpiresAt: expiry}
		}
	}
	return postgresexport.BackupBatchAuthority{}
}

func (s *server) runEnvironmentBackupBatches(ctx context.Context, log *slog.Logger) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		for range 8 {
			claimed, err := s.processEnvironmentBackupBatch(ctx)
			if err != nil && ctx.Err() == nil {
				log.Warn("process PostgreSQL backup refresh batch", "err", err)
			}
			if !claimed || err != nil {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) processEnvironmentBackupBatch(ctx context.Context) (bool, error) {
	// The entire turn fits inside the database's claim even if revalidation
	// stalls. After a crash, the next worker can pick up the same receipt.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	claim, found, err := s.postgresBackupSchedules.ClaimBackupBatch(ctx)
	if err != nil || !found {
		return false, err
	}
	batch, scopeDigest, err := s.postgresBackupSchedules.GetBackupBatch(ctx, claim.Scope)
	if errors.Is(err, managedpostgres.ErrNotFound) {
		return true, nil
	}
	if err != nil || batch.Done() {
		return true, err
	}
	if slices.ContainsFunc(batch.Items, func(item api.ProjectEnvironmentBackupBatchItem) bool {
		return item.Refresh != nil && item.Refresh.State == "failed"
	}) {
		return true, s.postgresBackupSchedules.FinishBackupBatch(ctx, claim.Scope, "child_refresh_failed")
	}
	pending := slices.ContainsFunc(batch.Items, func(item api.ProjectEnvironmentBackupBatchItem) bool {
		return item.Refresh == nil && item.SatisfiedByVerificationID == ""
	})
	if !pending && batch.State != "running" {
		return true, s.postgresBackupSchedules.FinishBackupBatch(ctx, claim.Scope, "")
	}
	if batch.State == "running" {
		return true, s.postgresBackupSchedules.RescheduleBackupBatch(ctx, claim, 0, "")
	}
	if expired, err := s.postgresBackupSchedules.ExpireBackupBatchAdmission(ctx, claim); err != nil || expired {
		return true, err
	}

	code, started, retry := s.advanceClaimedEnvironmentBackupBatch(ctx, claim, batch, scopeDigest)
	switch {
	case started:
		return true, s.postgresBackupSchedules.RescheduleBackupBatch(ctx, claim, 0, "")
	case retry:
		return true, s.postgresBackupSchedules.RescheduleBackupBatch(ctx, claim, 15*time.Second, code)
	default:
		return true, s.postgresBackupSchedules.FinishBackupBatch(ctx, claim.Scope, code)
	}
}

func (s *server) advanceClaimedEnvironmentBackupBatch(ctx context.Context, claim postgresexport.BackupBatchClaim, batch api.ProjectEnvironmentBackupBatch, scopeDigest string) (string, bool, bool) {
	actor, key, err := s.backupBatchPrincipal(ctx, claim)
	if errors.Is(err, state.ErrNotFound) || errors.Is(err, state.ErrOrgAccessRevoked) {
		return "authorization_changed", false, false
	}
	if err != nil {
		return "authorization_unavailable", false, true
	}
	org, err := s.store.OrgByID(ctx, claim.Scope.OrgID)
	if errors.Is(err, state.ErrNotFound) || err == nil && org.Status != state.OrgStatusActive && org.Status != state.OrgStatusPastDue {
		return "authorization_changed", false, false
	}
	if err != nil {
		return "authorization_unavailable", false, true
	}
	prefix := "/v1/projects"
	pattern := "POST /v1/projects/{slug}/environments/{environment}/backup-refreshes/{batch_id}"
	if !org.Personal {
		prefix = "/v1/orgs/" + org.Slug + "/projects"
		pattern = "POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/backup-refreshes/{batch_id}"
	}
	ctx = authmw.WithPrincipal(ctx, actor, key, nil)
	r := (&http.Request{
		Method: http.MethodPost, Pattern: pattern, Header: make(http.Header),
		URL: &url.URL{Path: prefix + "/" + batch.Plan.ProjectSlug + "/environments/" + batch.Plan.Environment + "/backup-refreshes/" + claim.Scope.ID},
	}).WithContext(ctx)
	r.SetPathValue("slug", batch.Plan.ProjectSlug)
	r.SetPathValue("environment", batch.Plan.Environment)
	r.SetPathValue("batch_id", claim.Scope.ID)
	if !org.Personal {
		r.SetPathValue("organization", org.Slug)
	}
	if !s.capabilityAllowedFor(r, actor) {
		return "authorization_changed", false, false
	}

	// The background turn reconstructs a principal from live records and
	// runs the project and bucket authorization used by a customer request.
	// It never retains a bearer token or browser cookie.
	response := &backupBatchAuthorizationResponse{headers: make(http.Header)}
	var code string
	var started bool
	advance := func(w http.ResponseWriter, r *http.Request, owner state.Account) {
		target, ok := s.backupBatchTarget(w, r, owner)
		if !ok {
			return
		}
		if target.scope != claim.Scope || target.project.ID != batch.Plan.ProjectID {
			code = "destination_scope_changed"
			return
		}
		code, started, _ = s.advanceEnvironmentBackupBatch(w, r, owner, target, batch, scopeDigest)
	}
	check := s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresManageSurface...)(
		s.requireScope(api.ScopeAdmin, api.ScopeStorageWrite, api.ScopeStorageManage)(advance)))
	projectaccess.Wrap(s.store, loadOrgAuditFrom(s.audit), authmw.AccountHandler(check))(response, r, actor)

	switch {
	case response.status == http.StatusForbidden || response.status == http.StatusUnauthorized || response.status == http.StatusPaymentRequired:
		return "authorization_changed", false, false
	case response.status == http.StatusNotFound || response.status == http.StatusBadRequest || response.status == http.StatusConflict:
		return "destination_configuration_changed", false, false
	case response.status >= 400:
		return "destination_check_unavailable", false, true
	case code == "export_capacity_in_use" || code == "schedule_busy":
		return code, false, true
	default:
		return code, started, false
	}
}

func (s *server) backupBatchPrincipal(ctx context.Context, claim postgresexport.BackupBatchClaim) (state.Account, *state.APIKey, error) {
	actor, err := s.store.AccountByID(ctx, claim.Scope.OwnerID)
	if err != nil {
		return state.Account{}, nil, err
	}
	if !actor.Active() || !actor.EmailVerified() {
		return state.Account{}, nil, state.ErrOrgAccessRevoked
	}
	if claim.Authority.SessionID != "" {
		now := time.Now()
		if !claim.Authority.ExpiresAt.After(now) {
			return state.Account{}, nil, state.ErrOrgAccessRevoked
		}
		session, err := s.store.GetSession(ctx, claim.Authority.SessionID)
		if err != nil {
			return state.Account{}, nil, err
		}
		if session.AccountID != actor.ID || session.RevokedAt != nil || authmw.SessionIdle(session, now) {
			return state.Account{}, nil, state.ErrOrgAccessRevoked
		}
		return actor, nil, nil
	}
	key, err := s.store.GetAPIKey(ctx, actor.ID, claim.Authority.KeyID)
	if err != nil {
		return state.Account{}, nil, err
	}
	usableStatus := key.Status == string(state.APIKeyStatusActive) || key.Status == string(state.APIKeyStatusGrace)
	if !usableStatus || key.RevokedAt != nil ||
		key.ExpiresAt != nil && !key.ExpiresAt.After(time.Now()) ||
		key.OrgID != "" && key.OrgID != claim.Scope.OrgID {
		return state.Account{}, nil, state.ErrOrgAccessRevoked
	}
	if authmw.ProjectLimitable(key) {
		limiter, ok := s.store.(authmw.KeyProjectLimiter)
		if !ok {
			return state.Account{}, nil, errors.New("PostgreSQL backup batch project limit store unavailable")
		}
		key.ProjectIDs, key.ProjectLimited, err = limiter.APIKeyProjectLimit(ctx, key.ID)
		if err != nil {
			return state.Account{}, nil, err
		}
		if key.ProjectLimited && !slices.Contains(key.ProjectIDs, claim.Plan.ProjectID) {
			return state.Account{}, nil, state.ErrOrgAccessRevoked
		}
	}
	key.Hash = nil
	return actor, &key, nil
}

type backupBatchAuthorizationResponse struct {
	headers http.Header
	status  int
}

func (r *backupBatchAuthorizationResponse) Header() http.Header            { return r.headers }
func (r *backupBatchAuthorizationResponse) Write(body []byte) (int, error) { return len(body), nil }
func (r *backupBatchAuthorizationResponse) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}
