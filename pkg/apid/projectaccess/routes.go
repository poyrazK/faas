package projectaccess

import (
	"strings"

	"github.com/onebox-faas/faas/pkg/authz"
)

// Routes are individually reviewed. A route left out of this table is refused
// to every member of a company project, owners included.
var routeActions = map[string]authz.OrgAction{
	"GET /v1/projects/{slug}/environments/{environment}/release-sets/activations":                              authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/release-sets/activations/{activation}":                 authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/rollback-attempts/{attempt_id}": authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/promotion-attempts/{attempt_id}":                       authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/workloads/{workload}/queue-bindings":                   authz.OrgActionReadQueues,
	"PUT /v1/projects/{slug}/environments/{environment}/workloads/{workload}/queue-bindings":                   authz.OrgActionConfigureQueues,
	"GET /v1/projects":                                                          authz.OrgActionReadProject,
	"GET /v1/projects/{slug}":                                                   authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/rollbacks":                                         authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/rollbacks/preview":                                 authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/rollbacks/targets":                                 authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/rollbacks/targets/{deploy}/protection":            authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/rollbacks":                                        authz.OrgActionDeployProject,
	"GET /v1/projects/{slug}/rollbacks/{operation}":                             authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/rollbacks/{operation}/resume":                     authz.OrgActionDeployProject,
	"GET /v1/projects/{slug}/rollbacks/{operation}/resume/preview":              authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/rollbacks/{operation}/pause":                      authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/rollbacks/{operation}/undo":                       authz.OrgActionDeployProject,
	"GET /v1/projects/{slug}/rollbacks/{operation}/undo/preview":                authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments":                                      authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}":                        authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/releases":               authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/release-sets":           authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/release-sets/active":    authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/release-sets/{release}": authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/state":                  authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/diff":                   authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/config":                 authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/config/diff":            authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/config/versions":        authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/secrets":                authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/promotion-preview":      authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/approvals/{approval}":   authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/promotions/{promotion}": authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/promotions":             authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/delete-preview":                                    authz.OrgActionReadProject,
	// ADR-20261219113705: moving an app into the project changes its membership.
	"POST /v1/projects/{slug}/apps":                                                                   authz.OrgActionConfigureProject,
	"POST /v1/projects/{slug}/environments":                                                           authz.OrgActionConfigureProject,
	"PUT /v1/projects/{slug}/environments/{environment}/config":                                       authz.OrgActionConfigureProject,
	"PUT /v1/projects/{slug}/environments/{environment}/workloads/{workload}/routes":                  authz.OrgActionConfigureProject,
	"DELETE /v1/projects/{slug}/exclusions/{slug2}":                                                   authz.OrgActionConfigureProject,
	"GET /v1/projects/environments/backup-alerts":                                                     authz.OrgActionReadProject,
	"GET /v1/projects/environments/backup-coverage":                                                   authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/backup-refreshes/plan":                        authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/backup-refreshes/{batch_id}":                  authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/backup-refreshes/{batch_id}":                 authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/backup-check":                                 authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/postgres-query-capture":                       authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/postgres-query-capture/preview":               authz.OrgActionReadProject,
	"PUT /v1/projects/{slug}/environments/{environment}/postgres-query-capture":                       authz.OrgActionManagePostgres,
	"GET /v1/projects/{slug}/environments/{environment}/backup-schedule-preview":                      authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/backup-schedule-impact":                                                  authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/backup-schedule-recommendations":                                         authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/backup-schedule-changes/plan":                                           authz.OrgActionManagePostgres,
	"POST /v1/projects/{slug}/backup-schedule-changes/{plan_id}/apply":                                authz.OrgActionManagePostgres,
	"GET /v1/projects/{slug}/backup-schedule-changes/{plan_id}/first-run":                             authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/backup-schedule-changes/{plan_id}/recovery-preview":                      authz.OrgActionManagePostgres,
	"GET /v1/projects/{slug}/backup-schedule-changes/{plan_id}/recovery-status":                       authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/backup-schedule-changes/{plan_id}/recovery/{operation_id}":              authz.OrgActionManagePostgres,
	"GET /v1/projects/{slug}/backup-schedule-changes":                                                 authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/backup-schedule-issues":                                                  authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/postgres-timeline":     authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/postgres-verification": authz.OrgActionReadProject,
	// ADR-1139: shared credentials need the secrets action, not configure.
	"PUT /v1/projects/{slug}/environments/{environment}/secrets/{key}":             authz.OrgActionManageProjectSecrets,
	"POST /v1/projects/{slug}/environments/{environment}/secrets/{key}/rotate":     authz.OrgActionManageProjectSecrets,
	"DELETE /v1/projects/{slug}/environments/{environment}/secrets/{key}":          authz.OrgActionManageProjectSecrets,
	"DELETE /v1/projects/{slug}/environments/{environment}/secrets/{key}/versions": authz.OrgActionManageProjectSecrets,
	// Project registry credentials unlock image pulls: listing shows only
	// hosts and usernames; setting or removing one is a secrets change.
	"GET /v1/projects/{slug}/registry-credentials":    authz.OrgActionReadProject,
	"PUT /v1/projects/{slug}/registry-credentials":    authz.OrgActionManageProjectSecrets,
	"DELETE /v1/projects/{slug}/registry-credentials": authz.OrgActionManageProjectSecrets,
	"POST /v1/projects":                               authz.OrgActionDeployProject,
	"POST /v1/projects/scan":                          authz.OrgActionDeployProject,
	// An empty project; a first deploy creates the same row (ADR-20261231200000).
	"POST /v1/projects/create": authz.OrgActionDeployProject,
	// Compose local images staged for a project apply (ADR-20261130140000).
	"POST /v1/projects/_image-uploads":   authz.OrgActionDeployProject,
	"GET /v1/projects/_image-uploads":    authz.OrgActionDeployProject,
	"PATCH /v1/projects/_image-uploads":  authz.OrgActionDeployProject,
	"DELETE /v1/projects/_image-uploads": authz.OrgActionDeployProject,
	// Reviewed-plan, safe-release and connected-repository company deploys
	// (ADR-20261113090000).
	"POST /v1/projects/scan/source-ref":                                  authz.OrgActionDeployProject,
	"POST /v1/projects/safe-deploy":                                      authz.OrgActionDeployProject,
	"POST /v1/projects/apply-plan":                                       authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/qualifications": authz.OrgActionDeployProject,
	// Held changes (ADR-20261205155648): members read them; owners and
	// admins decide them.
	"GET /v1/projects/{slug}/environments/{environment}/changes":                          authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/changes/{id}":                     authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/changes/{id}/approve":            authz.OrgActionApproveProjectEnvironment,
	"POST /v1/projects/{slug}/environments/{environment}/changes/{id}/reject":             authz.OrgActionApproveProjectEnvironment,
	"POST /v1/projects/{slug}/environments/{environment}/release-sets":                    authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/promote":                         authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/rollback": authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/resume":   authz.OrgActionDeployProject,
	// A member who may start and roll back a promotion may also stop or
	// recover it (abort/recover), recover its migration, and preview one that
	// carries release secrets (the handler still requires secrets:write).
	// They use the same resource-owner account as promote and rollback.
	"POST /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/{action}":          authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/recover-migration": authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/promotion-preview":                        authz.OrgActionDeployProject,
	"PATCH /v1/projects/{slug}":                                                        authz.OrgActionManageProjectSecurity,
	"PATCH /v1/projects/{slug}/environments/{environment}":                             authz.OrgActionManageProjectSecurity,
	"PUT /v1/projects/{slug}/environments/{environment}/workloads/{workload}/policies": authz.OrgActionManageProjectSecurity,
	"POST /v1/projects/{slug}/environments/{environment}/approvals":                    authz.OrgActionApproveProjectEnvironment,
	// Reviewed in bug hunt 37: flags, release-set activation, staging and
	// verification, and release secrets are neither GitOps, data services,
	// full clones nor browser approvals, and were refused to every member.
	"GET /v1/projects/{slug}/environments/{environment}/flags":                        authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/flags/lifecycle":              authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/flags/versions":               authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/flags/{key}/outcomes":         authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/flags/{key}/requests":         authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/flags/{key}/inspect":         authz.OrgActionReadProject,
	"PUT /v1/projects/{slug}/environments/{environment}/flags":                        authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/flags/rollback":              authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/automation/resume":           authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/flags/{key}/rollout/promote": authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/flags/{key}/kill":            authz.OrgActionDeployProject,
	// Flag change notifications name only the channels to alert: reading
	// them follows the flag reads, choosing them deploys like a flag write.
	"GET /v1/projects/{slug}/environments/{environment}/flags/notifications": authz.OrgActionReadProject,
	"PUT /v1/projects/{slug}/environments/{environment}/flags/notifications": authz.OrgActionDeployProject,
	// Flag experiments (ADR-20261115163113) follow the flag split.
	"GET /v1/projects/{slug}/environments/{environment}/experiments":               authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/experiments/{key}":         authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/experiments/{key}/results": authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/experiments":              authz.OrgActionDeployProject,
	"DELETE /v1/projects/{slug}/environments/{environment}/experiments/{key}":      authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/experiments/{key}/start":  authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/experiments/{key}/stop":   authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/experiments/{key}/ship":   authz.OrgActionDeployProject,
	// Layers and holdouts use the same project actions as experiments.
	"GET /v1/projects/{slug}/environments/{environment}/experiment-layers":          authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/experiment-layers":         authz.OrgActionDeployProject,
	"DELETE /v1/projects/{slug}/environments/{environment}/experiment-layers/{key}": authz.OrgActionDeployProject,
	"GET /v1/projects/{slug}/environments/{environment}/experiment-holdout":         authz.OrgActionReadProject,
	"PUT /v1/projects/{slug}/environments/{environment}/experiment-holdout":         authz.OrgActionDeployProject,
	"GET /v1/projects/{slug}/environments/{environment}/experiment-holdout/report":  authz.OrgActionReadProject,
	// Product analytics reads (ADR-20261117084505) follow the flag reads;
	// funnel and retention take their query as a POST body. Cohorts
	// (ADR-20261119102741) target flags, so writing one deploys like a flag.
	"GET /v1/projects/{slug}/environments/{environment}/insights/events":                                        authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/events/compare":                               authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/events/accounts":                              authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/events/pair":                                  authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/events/periods":                               authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/events/release-comparison":                    authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/accounts/{customer}/activity":                  authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/paths":                                        authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/paths/accounts":                               authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/event-catalog":                                 authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/requests":                                      authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/funnel":                                       authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/funnel/periods":                               authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/funnel/accounts":                              authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/funnel/drop-off":                              authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved-cohorts":                                 authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved-cohorts/{cohort_id}/retention-follow-up": authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/saved-cohorts":                                authz.OrgActionDeployProject,
	"DELETE /v1/projects/{slug}/environments/{environment}/insights/saved-cohorts/{cohort_id}":                  authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/retention":                                    authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/retention/accounts":                           authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/retention/compare":                            authz.OrgActionReadProject,
	// Analytics sources and export (ADR-20261205221000): reads list
	// metadata or download events. Credential and destination changes
	// manage project secrets, and enabling automatic events configures
	// the project.
	"GET /v1/projects/{slug}/environments/{environment}/insights/imports":                       authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/imports":                      authz.OrgActionConfigureProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/imports/{id}/batches":         authz.OrgActionConfigureProject,
	"DELETE /v1/projects/{slug}/environments/{environment}/insights/imports/{id}":               authz.OrgActionConfigureProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/keys":                          authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/keys":                         authz.OrgActionManageProjectSecrets,
	"DELETE /v1/projects/{slug}/environments/{environment}/insights/keys/{id}":                  authz.OrgActionManageProjectSecrets,
	"POST /v1/projects/{slug}/environments/{environment}/insights/event-names":                  authz.OrgActionConfigureProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/settings":                      authz.OrgActionReadProject,
	"PATCH /v1/projects/{slug}/environments/{environment}/insights/settings":                    authz.OrgActionConfigureProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/export":                        authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/export/destinations":           authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/export/destinations":          authz.OrgActionManageProjectSecrets,
	"DELETE /v1/projects/{slug}/environments/{environment}/insights/export/destinations/{name}": authz.OrgActionManageProjectSecrets,

	// Saved insights (ADR-20261122190000) are shared with project readers;
	// saving one deploys like a cohort.
	"GET /v1/projects/{slug}/environments/{environment}/insights/notification-channels":                                                               authz.OrgActionDeployProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved":                                                                               authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/dashboards":                                                                          authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/dashboards":                                                                         authz.OrgActionDeployProject,
	"PUT /v1/projects/{slug}/environments/{environment}/insights/dashboards/{dashboard}":                                                              authz.OrgActionDeployProject,
	"DELETE /v1/projects/{slug}/environments/{environment}/insights/dashboards/{dashboard}":                                                           authz.OrgActionDeployProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}":                                                                         authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/run":                                                                     authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history":                                                           authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}":                                                authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/retention-alert-history/{alert_id}":                                      authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/missed-accounts":   authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/follow-up-cohort": authz.OrgActionDeployProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}":                authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}":               authz.OrgActionDeployProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/release-comparison/{activation}":                                         authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/release-comparison/{activation}":                                        authz.OrgActionDeployProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/deployment-comparison/{change}":                                          authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/deployment-comparison/{change}":                                         authz.OrgActionDeployProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/deployment-changes":                                                                  authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/funnel-release-monitor":                                                              authz.OrgActionReadProject,
	"PUT /v1/projects/{slug}/environments/{environment}/insights/funnel-release-monitor":                                                              authz.OrgActionDeployProject,
	"DELETE /v1/projects/{slug}/environments/{environment}/insights/funnel-release-monitor":                                                           authz.OrgActionDeployProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews":                                                                     authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}":                                                            authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews":                                                                    authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/saved":                                                                              authz.OrgActionDeployProject,
	"PUT /v1/projects/{slug}/environments/{environment}/insights/saved/{key}":                                                                         authz.OrgActionDeployProject,
	"DELETE /v1/projects/{slug}/environments/{environment}/insights/saved/{key}":                                                                      authz.OrgActionDeployProject,

	"POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/retention/accounts":                                 authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/funnel/drop-off":                                    authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/funnel/drop-off/accounts":                           authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries":                                          authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries":                                         authz.OrgActionDeployProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}":                               authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/accounts":                      authz.OrgActionReadProject,
	"PUT /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/fix":                           authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation":                   authz.OrgActionDeployProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts":           authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention":          authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot": authz.OrgActionReadProject,
	"PUT /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot": authz.OrgActionDeployProject,
	"PUT /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule": authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts/cohort":   authz.OrgActionDeployProject,

	"GET /v1/projects/{slug}/environments/{environment}/cohorts":                                          authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/cohorts/{key}":                                    authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/cohorts":                                         authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/cohorts/{key}/refresh":                           authz.OrgActionDeployProject,
	"DELETE /v1/projects/{slug}/environments/{environment}/cohorts/{key}":                                 authz.OrgActionDeployProject,
	"PATCH /v1/projects/{slug}/environments/{environment}/cohorts/{key}":                                  authz.OrgActionDeployProject,
	"GET /v1/projects/{slug}/environments/{environment}/release-sets/staging/{stage}":                     authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs":                   authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs/{run}":             authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs/{run}/diagnostics": authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/activate":                           authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/deactivate":                         authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/prepare":                            authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/prepare-deactivation":               authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/prepare-rollback":                   authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/rollback":                           authz.OrgActionDeployProject,
	"GET /v1/projects/{slug}/environments/{environment}/release-sets/start":                               authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/start":                              authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/staging":                            authz.OrgActionDeployProject,
	"DELETE /v1/projects/{slug}/environments/{environment}/release-sets/staging/{stage}":                  authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs":                  authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs/review":           authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs/{run}/complete":   authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs/{run}/resume":     authz.OrgActionDeployProject,
	"DELETE /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs/{run}":          authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/release-secrets":                                                            authz.OrgActionManageProjectSecrets,
	"POST /v1/projects/{slug}/deployment-readiness":                                                       authz.OrgActionReadProject,
	"DELETE /v1/projects/{slug}":                            authz.OrgActionDeleteProject,
	"DELETE /v1/projects/{slug}/environments/{environment}": authz.OrgActionDeleteProject,
	// Environment branches (ADR-20261031193635, company projects reviewed
	// 2026-11-12). Creating one configures the project; branching a
	// protected environment also needs the approve action (BranchParent).
	// A branch is deleted with the configure action (environmentDeleteAction).
	"GET /v1/projects/{slug}/environments/{environment}/branches":  authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/branches": authz.OrgActionConfigureProject,
	// The branch's own view and lifecycle (reviewed 2026-11-12): extending
	// and resetting configure the project; a reset of a protected parent's
	// branch also needs the approve action (BranchParent).
	"GET /v1/projects/{slug}/environments/{environment}/branch":         authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/branch/extend": authz.OrgActionConfigureProject,
	"POST /v1/projects/{slug}/environments/{environment}/branch/reset":  authz.OrgActionConfigureProject,
	// GitOps, full clones and browser approvals (company projects reviewed
	// 2026-11-12, ADR-20261112230000). Reads and previews need the read
	// action. Binding, changing or detaching the Git source that drives an
	// environment, and adopting it, link a repository the way PATCH
	// /v1/projects/{slug} does, so they need the security action. Approving a
	// revision deploys it; overrides change the environment's configuration. In
	// a protected environment other than production both also need the approve
	// action (ProtectedEnvironmentChange). A full clone configures the project
	// like a branch, and cloning a protected source needs the approve action.
	"GET /v1/projects/{slug}/environments/{environment}/gitops":                    authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/gitops/releases":           authz.OrgActionReadProject,
	"GET /v1/projects/{slug}/environments/{environment}/gitops/adoption-preview":   authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/gitops/revisions/preview": authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/gitops/plan":              authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/gitops/promotion-plan":    authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/gitops/rollback-plan":     authz.OrgActionReadProject,
	"POST /v1/projects/{slug}/environments/{environment}/gitops/source":            authz.OrgActionManageProjectSecurity,
	"PATCH /v1/projects/{slug}/environments/{environment}/gitops/source":           authz.OrgActionManageProjectSecurity,
	"DELETE /v1/projects/{slug}/environments/{environment}/gitops/source":          authz.OrgActionManageProjectSecurity,
	"POST /v1/projects/{slug}/environments/{environment}/gitops/source/rebind":     authz.OrgActionManageProjectSecurity,
	"POST /v1/projects/{slug}/environments/{environment}/gitops/adopt":             authz.OrgActionManageProjectSecurity,
	"POST /v1/projects/{slug}/environments/{environment}/gitops/revisions/approve": authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/gitops/overrides":         authz.OrgActionConfigureProject,
	"DELETE /v1/projects/{slug}/environments/{environment}/gitops/overrides":       authz.OrgActionConfigureProject,
	"POST /v1/projects/{slug}/environment-clones":                                  authz.OrgActionConfigureProject,
	"GET /v1/projects/{slug}/environment-clones/{clone}":                           authz.OrgActionReadProject,
	// An agent asks for a human review of a protected promotion it may start;
	// the member who approves it in the browser needs the approve action,
	// checked on the review page and again at the exchange.
	"POST /v1/projects/{slug}/environments/{environment}/approval-requests":          authz.OrgActionDeployProject,
	"POST /v1/projects/{slug}/environments/{environment}/approval-requests/exchange": authz.OrgActionDeployProject,
}

const environmentDeletePattern = "DELETE /v1/projects/{slug}/environments/{environment}"

// preCreationRoutes may name a personal project that its first deploy will
// create. They create nothing and are reviewed like collection requests.
var preCreationRoutes = map[string]bool{
	"POST /v1/projects/{slug}/deployment-readiness": true,
}

func Action(pattern string) (authz.OrgAction, bool) {
	switch pattern {
	case "POST /dashboard/projects/{slug}/update":
		return authz.OrgActionManageProjectSecurity, true
	case "POST /dashboard/projects/{slug}/delete":
		return authz.OrgActionDeleteProject, true
	}
	pattern = strings.Replace(pattern, "/v1/orgs/{organization}/projects", "/v1/projects", 1)
	if pattern == "POST /v1/projects/{slug}/deploy" || pattern == "POST /v1/projects/{slug}/scan" {
		return authz.OrgActionDeployProject, true
	}
	action, ok := routeActions[pattern]
	return action, ok
}
