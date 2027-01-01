package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
)

// Organization paths disambiguate the same project slug in different companies.
// The existing handlers retain their scope, verification and replay middleware.
func (s *server) registerOrganizationProjectRoutes(mux *http.ServeMux) {
	// The organization's own GitHub installations (ADR-20261110200000).
	mux.HandleFunc("GET /v1/orgs/{organization}/github/installations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listOrgGitHubInstallations))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listOrgProjects))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProject))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProjectEnvironments))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectEnvironment))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/releases", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectEnvironmentReleases))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/release-sets", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProjectReleaseSets))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/release-sets/active", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getActiveProjectReleaseSet))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/release-sets/{release}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectReleaseSet))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/release-sets/activations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProjectReleaseActivations))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/release-sets/activations/{activation}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectReleaseActivationDiff))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/state", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.getProjectEnvironmentState))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/diff", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.diffProjectEnvironment))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/config", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectEnvironmentConfig))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/config/diff", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.diffProjectEnvironmentConfig))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/config/versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProjectEnvironmentConfigVersions))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotion-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.previewProjectEnvironmentPromotion))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/backup-refreshes/plan", s.authLimitedOrgProjectPreview(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireScope(api.ScopeAdmin, api.ScopeStorageWrite, api.ScopeStorageManage)(s.planProjectEnvironmentBackupBatch))))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/backup-refreshes/{batch_id}", s.authLimitedOrgProjectPreview(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireScope(api.ScopeAdmin, api.ScopeStorageWrite, api.ScopeStorageManage)(s.getProjectEnvironmentBackupBatch))))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/backup-refreshes/{batch_id}", s.authLimitedOrgProjectPreview(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireScope(api.ScopeAdmin, api.ScopeStorageWrite, api.ScopeStorageManage)(s.requireVerifiedEmail(s.advanceProjectEnvironmentBackupBatch)))))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/postgres-query-capture", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.postgresPromotionCapturePolicy)))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/postgres-query-capture/preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.previewPostgresPromotionQueryAlert)))))
	mux.HandleFunc("PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/postgres-query-capture", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.postgresPromotionCapturePolicy))))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/backup-check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.getProjectEnvironmentBackupCheck))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/backup-schedule-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.previewProjectEnvironmentBackupSchedule))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/backup-schedule-impact", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.previewProjectBackupScheduleImpact))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/backup-schedule-recommendations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.recommendProjectBackupSchedule))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/{slug}/backup-schedule-changes/plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireScope(api.ScopeAdmin, api.ScopeStorageWrite, api.ScopeStorageManage)(s.planProjectBackupScheduleChange))))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/{slug}/backup-schedule-changes/{plan_id}/apply", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireScope(api.ScopeAdmin, api.ScopeStorageWrite, api.ScopeStorageManage)(s.requireVerifiedEmail(s.applyProjectBackupScheduleChange)))))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/backup-schedule-changes/{plan_id}/first-run", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.getProjectBackupScheduleFirstRun))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/backup-schedule-changes/{plan_id}/recovery-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.previewProjectBackupScheduleRecovery))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/backup-schedule-changes/{plan_id}/recovery-status", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.getProjectBackupScheduleRecoveryStatus))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/{slug}/backup-schedule-changes/{plan_id}/recovery/{operation_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.startProjectBackupScheduleRecovery))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/backup-schedule-changes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.listProjectBackupScheduleHistory))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/backup-schedule-issues", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.listProjectBackupScheduleIssues))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/environments/backup-alerts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.listProjectEnvironmentBackupAlerts))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/environments/backup-coverage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.listProjectEnvironmentBackupCoverage))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/approvals/{approval}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectEnvironmentApprovalStatus))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/rollback-attempts/{attempt_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getEnvironmentRollbackReceipt))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotion-attempts/{attempt_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getEnvironmentPromotionReceipt))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/postgres-timeline", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getPostgresPromotionTimeline)))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/postgres-verification", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getPostgresPromotionVerification)))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectEnvironmentPromotionStatus))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProjectEnvironmentPromotions))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/delete-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.previewDeleteProject))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/{slug}/environments", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.createProjectEnvironment))))))
	mux.HandleFunc("PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/config", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.updateProjectEnvironmentConfig)))))
	mux.HandleFunc("PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/workloads/{workload}/routes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.updateProjectEnvironmentRoutes)))))
	mux.HandleFunc("DELETE /v1/orgs/{organization}/projects/{slug}/exclusions/{slug2}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteDeploymentScopeExclusion))))
	// Deploys go through projectApplySubmission like POST /v1/projects, so a
	// deployment-attempt header is tracked for company projects too.
	mux.HandleFunc("POST /v1/orgs/{organization}/projects", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.projectApplySubmission)))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/create", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.createProject))))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/scan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.scanProject))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/_image-uploads", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.handleStartProjectImageUpload)))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/_image-uploads", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.handleGetUpload))))
	mux.HandleFunc("PATCH /v1/orgs/{organization}/projects/_image-uploads", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.handleAppendUpload))))
	mux.HandleFunc("DELETE /v1/orgs/{organization}/projects/_image-uploads", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.handleCancelUpload))))
	// Reviewed-plan, safe-release and connected-repository forms of the
	// company scan and deploy (ADR-20261113090000). A company project's
	// repository resolves through its organization's own GitHub installation.
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/scan/source-ref", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.scanProjectSourceRef))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/safe-deploy", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.safeProjectApplySubmission)))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/apply-plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.applyCachedProjectPlan))))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/qualifications", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentQualifySurface...)(s.idempotent(s.createProjectEnvironmentQualification)))))
	// Changes held in a protected environment (ADR-20261205155648).
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/changes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.listEnvironmentChanges))))
	mux.HandleFunc("GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/changes/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.getEnvironmentChange))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/changes/{id}/approve", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.approveEnvironmentChange))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/changes/{id}/reject", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.rejectEnvironmentChange))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/release-sets", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.publishProjectReleaseSet))))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promote", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.promoteProjectEnvironment))))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/rollback", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.rollbackProjectEnvironmentPromotion)))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/resume", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.resumeProjectEnvironmentPromotion)))))
	// A company promotion that can be started and rolled back can also be
	// stopped or recovered, have its migration recovered, and be previewed with
	// release secrets; these mirror the legacy routes' wrappers.
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/recover-migration", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.recoverProjectPromotionMigration)))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/{action}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.controlProjectPromotion)))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotion-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.previewProjectEnvironmentPromotionSecrets))))
	mux.HandleFunc("PATCH /v1/orgs/{organization}/projects/{slug}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateProject))))
	mux.HandleFunc("PATCH /v1/orgs/{organization}/projects/{slug}/environments/{environment}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateProjectEnvironment))))
	mux.HandleFunc("PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/workloads/{workload}/policies", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.updateProjectEnvironmentPolicies)))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/approvals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.approveProjectEnvironment)))))
	mux.HandleFunc("DELETE /v1/orgs/{organization}/projects/{slug}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteProject))))
	mux.HandleFunc("DELETE /v1/orgs/{organization}/projects/{slug}/environments/{environment}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.deleteProjectEnvironment)))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/{slug}/scan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.scanProject))))
	mux.HandleFunc("POST /v1/orgs/{organization}/projects/{slug}/deploy", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.projectApplySubmission)))))
}
