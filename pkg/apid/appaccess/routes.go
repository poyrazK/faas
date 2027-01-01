// Package appaccess authorizes shared application operations without replacing
// the authenticated principal with the account that currently pays for the app.
package appaccess

import (
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/authz"
)

// Reviewed routes are explicit: adding a new app endpoint never implicitly
// grants organization members access to a creator's other resources.
var routeActions = map[string]authz.OrgAction{
	// The resumable upload routes name their app in the request body or the
	// stored session, so the handlers call Authorize once they resolve it.
	// The agent callback routes name a realtime endpoint in the body and
	// authorize its app (ADR-20261030125501 §3). A callback URL keeps working
	// after the member who asked for it leaves, so issuing and revoking take
	// the permission of the app's other credentials.
	"POST /v1/uploads":                                                             authz.OrgActionDeployApp,
	"GET /v1/uploads/{id}":                                                         authz.OrgActionDeployApp,
	"PATCH /v1/uploads/{id}":                                                       authz.OrgActionDeployApp,
	"POST /v1/uploads/{id}/commit":                                                 authz.OrgActionDeployApp,
	"DELETE /v1/uploads/{id}":                                                      authz.OrgActionDeployApp,
	"POST /v1/agent-callbacks":                                                     authz.OrgActionManageAppSecurity,
	"POST /v1/execution-files/{id}/agent-grants":                                   authz.OrgActionManageAppSecurity,
	"POST /v1/agent-callbacks/revocations":                                         authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/agent-artifacts/{id}":                                     authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/run-artifact-deliveries/{route}":                         authz.ManageObjectStorage,
	"GET /v1/apps/{slug}/run-artifact-deliveries/{route}/{delivery}":               authz.ReadObjectStorage,
	"POST /v1/apps/{slug}/run-artifact-deliveries/{route}/{delivery}/download-url": authz.ManageObjectStorage,
	"GET /v1/apps/{slug}":                                                          authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/github/pushes/{commit_sha}":                               authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/github/pushes/{commit_sha}":                              authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/resource-inventory":                                       authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/operation-preview":                                        authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/costs":                                                    authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/env/batch":                                               authz.OrgActionConfigureApp,
	"GET /v1/apps/{slug}/scaling":                                                  authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/scaling":                                                 authz.OrgActionConfigureApp,
	"GET /v1/apps/{slug}/scaling/requests/{request_id}":                            authz.OrgActionReadApp,
	"PATCH /v1/apps/{slug}":                                                        authz.OrgActionConfigureApp,
	"PATCH /v1/apps/{slug}/labels":                                                 authz.OrgActionConfigureApp,
	"DELETE /v1/apps/{slug}":                                                       authz.OrgActionDeleteApp,
	"POST /v1/apps/{slug}/restore":                                                 authz.OrgActionDeleteApp,
	"POST /v1/apps/{slug}/park":                                                    authz.OrgActionDeployApp,
	"POST /v1/apps/{slug}/park/conditional":                                        authz.OrgActionDeployApp,
	"POST /v1/apps/{slug}/wake":                                                    authz.OrgActionDeployApp,
	// A restart parks and wakes the app, so it takes their permission
	// (bug hunt 2026-10-28 B36).
	"POST /v1/apps/{slug}/restart":                        authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/env":                             authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/env/batch/requests/{request_id}": authz.OrgActionReadApp,
	"PUT /v1/apps/{slug}/env/{key}":                       authz.OrgActionConfigureApp,
	"DELETE /v1/apps/{slug}/env/{key}":                    authz.OrgActionConfigureApp,
	"GET /v1/apps/{slug}/env-diff":                        authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/secrets":                         authz.OrgActionReadApp,
	"PUT /v1/apps/{slug}/secrets/{key}":                   authz.OrgActionManageAppSecrets,
	"DELETE /v1/apps/{slug}/secrets/{key}":                authz.OrgActionManageAppSecrets,
	"POST /v1/apps/{slug}/secrets/{key}/rotate":           authz.OrgActionManageAppSecrets,
	"POST /v1/apps/{slug}/secrets/{key}/undo":             authz.OrgActionManageAppSecrets,
	"DELETE /v1/apps/{slug}/secrets/{key}/versions":       authz.OrgActionManageAppSecrets,
	// Rotation policies only report (ADR-20261205144951): reading them takes
	// read access, setting one takes the app's secret permission.
	"GET /v1/apps/{slug}/secrets/rotation":                 authz.OrgActionReadApp,
	"PUT /v1/apps/{slug}/secrets/{key}/rotation":           authz.OrgActionManageAppSecrets,
	"DELETE /v1/apps/{slug}/secrets/{key}/rotation":        authz.OrgActionManageAppSecrets,
	"POST /v1/apps/{slug}/env/exec":                        authz.OrgActionReadAppSecretValues,
	"POST /v1/apps/{slug}/secret-requests":                 authz.OrgActionManageAppSecrets,
	"POST /v1/apps/{slug}/secret-requests/status":          authz.OrgActionManageAppSecrets,
	"GET /v1/apps/{slug}/security":                         authz.OrgActionReadApp,
	"PATCH /v1/apps/{slug}/security":                       authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/security/recover":                authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/trusted_signers":                  authz.OrgActionManageAppSecurity,
	"PUT /v1/apps/{slug}/trusted_signers/{name}":           authz.OrgActionManageAppSecurity,
	"DELETE /v1/apps/{slug}/trusted_signers/{name}":        authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/deployments":                      authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/deployments/latest":               authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/rollouts/active":                  authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/rollouts/history":                 authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/deployments/{id}/summary":         authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/deployments/{id}/efficiency":      authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/deployments":                     authz.OrgActionDeployApp,
	"POST /v1/apps/{slug}/deployments/{id}/cancel":         authz.OrgActionDeployApp,
	"POST /v1/apps/{slug}/environments/{environment}/stop": authz.OrgActionDeployApp,
	"POST /v1/apps/{slug}/deployments/clear-obsolete":      authz.OrgActionDeployApp,
	"GET /v1/deployments/{id}":                             authz.OrgActionReadApp,
	"GET /v1/deployments/{id}/logs":                        authz.OrgActionReadAppLogs,
	"GET /v1/deployments/{id}/stages":                      authz.OrgActionReadApp,
	"GET /v1/deployments/{id}/scan":                        authz.OrgActionReadApp,
	"GET /v1/deployments/{id}/secret-scan":                 authz.OrgActionReadApp,
	"GET /v1/deployments/{id}/audit":                       authz.OrgActionReadApp,
	"PATCH /v1/deployments/{id}":                           authz.OrgActionConfigureApp,
	"POST /v1/deployments/{id}/retry":                      authz.OrgActionDeployApp,
	"GET /v1/builds/{id}":                                  authz.OrgActionReadApp,
	"GET /v1/builds/{id}/provenance":                       authz.OrgActionReadApp,
	"GET /v1/builds/{id}/sbom":                             authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/logs":                             authz.OrgActionReadAppLogs,

	// Historical receipts require the same app-read permission as deployments.
	"GET /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair":                                   authz.OrgActionReadApp,
	"PUT /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair":                                   authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission":                        authz.OrgActionReadApp,
	"PUT /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission":                        authz.OrgActionDeployApp,
	"POST /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/apply":                 authz.OrgActionDeployApp,
	"POST /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/recover":               authz.OrgActionDeployApp,
	"POST /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/patch-runs":            authz.OrgActionDeployApp,
	"POST /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/patch-runs/revalidate": authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/patch-runs/{run_id}":    authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/deployment-promotions/{attempt_id}":                                          authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/deployment-promotions/{attempt_id}/verify":                                  authz.OrgActionDeployApp,
	"PUT /v1/apps/{slug}/postgres/app-recovery-rehearsals/{run}":                                      authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/postgres/app-recovery-rehearsals/check":                                      authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/postgres/app-recovery-rehearsals/preflight":                                  authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/postgres/app-recovery-rehearsals/{run}":                                      authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/postgres/app-recovery-rehearsals/{run}/probe":                                authz.OrgActionReadApp,
	"PUT /v1/apps/{slug}/deployment-promotions/{attempt_id}/replays/{run}":                            authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/deployment-promotions/{attempt_id}/replays/{run}":                            authz.OrgActionReadApp,
	"PUT /v1/apps/{slug}/deployment-promotions/{attempt_id}/replay-comparisons/{comparison}":          authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/deployment-promotions/{attempt_id}/replay-comparisons/{comparison}":          authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/replay-comparisons/{comparison}/repair":                                      authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/replay-comparisons/{comparison}/draft":                                       authz.OrgActionReadApp,
	"PUT /v1/apps/{slug}/replay-comparisons/{comparison}/draft":                                       authz.OrgActionDeployApp,
	"PUT /v1/apps/{slug}/replay-comparisons/{comparison}/draft/verification":                          authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/service-aborts/{attempt_id}":                                                 authz.OrgActionReadApp,

	// Release approvals (ADR-20261020085706): only owners and admins may
	// change the policy, so a developer cannot switch approvals off.
	"GET /v1/apps/{slug}/release-approval-policy":    authz.OrgActionReadApp,
	"PUT /v1/apps/{slug}/release-approval-policy":    authz.OrgActionManageAppSecurity,
	"DELETE /v1/apps/{slug}/release-approval-policy": authz.OrgActionManageAppSecurity,
	// Verification contracts gate promotion (ADR-20261122220000): reading one
	// is reading the app; changing or removing one changes a release gate.
	"GET /v1/apps/{slug}/verification-contract":    authz.OrgActionReadApp,
	"PUT /v1/apps/{slug}/verification-contract":    authz.OrgActionManageAppSecurity,
	"DELETE /v1/apps/{slug}/verification-contract": authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/release-approvals":        authz.OrgActionReadApp,
	"GET /v1/deployments/{id}/approvals":           authz.OrgActionReadApp,
	"POST /v1/deployments/{id}/approvals":          authz.OrgActionApproveAppRelease,
	// A check after a release command with an unknown outcome (ADR-1448 amendment 1).
	"POST /v1/deployments/{id}/release-outcome": authz.OrgActionDeployApp,
	// Release diff (ADR-20261021101117).
	"GET /v1/deployments/{id}/diff":                   authz.OrgActionReadApp,
	"GET /v1/deployments/{id}/diff/activations":       authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/release-notes-delivery":      authz.OrgActionReadApp,
	"PUT /v1/apps/{slug}/release-notes-delivery":      authz.OrgActionManageAppSecurity,
	"DELETE /v1/apps/{slug}/release-notes-delivery":   authz.OrgActionManageAppSecurity,
	"GET /v1/deployments/{id}/migration-check":        authz.OrgActionReadApp,
	"GET /v1/deployments/{id}/release-notes":          authz.OrgActionReadApp,
	"GET /v1/deployments/{id}/release-notes/summary":  authz.OrgActionReadApp,
	"POST /v1/deployments/{id}/release-notes/summary": authz.OrgActionDeployApp,

	"POST /v1/apps/{slug}/preview-comment-links":                   authz.OrgActionDeployApp,
	"POST /v1/apps/{slug}/preview-comment-links/external":          authz.OrgActionConfigureApp,
	"DELETE /v1/apps/{slug}/preview-comment-links":                 authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/preview-comments":                         authz.OrgActionReadApp,
	"PATCH /v1/apps/{slug}/preview-comments/{id}":                  authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/preview-tester":                           authz.OrgActionReadApp,
	"PUT /v1/apps/{slug}/preview-tester":                           authz.OrgActionConfigureApp,
	"DELETE /v1/apps/{slug}/preview-tester":                        authz.OrgActionConfigureApp,
	"GET /v1/apps/{slug}/preview-tests":                            authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/preview-tests":                           authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/preview-tests/{id}":                       authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/preview-tests/{id}/cancel":               authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/preview-tests/{id}/pictures/{picture}":    authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/visual-check":                             authz.OrgActionReadApp,
	"PUT /v1/apps/{slug}/visual-check":                             authz.OrgActionConfigureApp,
	"DELETE /v1/apps/{slug}/visual-check":                          authz.OrgActionConfigureApp,
	"GET /v1/deployments/{id}/visual-check":                        authz.OrgActionReadApp,
	"GET /v1/deployments/{id}/visual-check/pages/{page}/{picture}": authz.OrgActionReadApp,
	"POST /v1/deployments/{id}/visual-check/accept":                authz.OrgActionDeployApp,
	// Release timeline (ADR-20261022120744).
	"GET /v1/deployments/{id}/timeline":                        authz.OrgActionReadApp,
	"GET /v1/deployments/{id}/rebuilds/{rebuild_id}":           authz.OrgActionReadApp,
	"POST /v1/deployments/{id}/rebuilds":                       authz.OrgActionDeployApp,
	"POST /v1/deployments/{id}/rebuilds/{rebuild_id}/apply":    authz.OrgActionDeployApp,
	"GET /v1/deployments/{id}/check-retries/{retry_id}":        authz.OrgActionReadApp,
	"POST /v1/deployments/{id}/check-retries":                  authz.OrgActionDeployApp,
	"POST /v1/deployments/{id}/check-retries/{retry_id}/apply": authz.OrgActionDeployApp,
	"GET /v1/preview/{slug}/production":                        authz.OrgActionReadApp,
	"GET /v1/preview/{slug}/environment":                       authz.OrgActionReadApp,
	"GET /v1/deployments/{id}/event-handler-check":             authz.OrgActionReadApp,
	"POST /v1/deployments/{id}/event-handler-check":            authz.OrgActionDeployApp,
	// Scheduled releases (ADR-20261021152201): scheduling a release is
	// deploying it.
	"GET /v1/deployments/{id}/schedule":    authz.OrgActionReadApp,
	"PUT /v1/deployments/{id}/schedule":    authz.OrgActionDeployApp,
	"DELETE /v1/deployments/{id}/schedule": authz.OrgActionDeployApp,

	// Operating a release (release review 2026-10-28). Unmapped, these were
	// left to the app's creator, so on a company app no other member could
	// roll back, advance or abort a canary, or move traffic, even during an
	// incident. Members who deploy also operate releases; viewers read their
	// state. Release gates and the route-health guard stop releases, so only
	// owners and admins change them, as with the approval policy.
	"POST /v1/apps/{slug}/rollback":                             authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/rollbacks/preflight":                   authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/rollbacks/targets":                     authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/rollbacks/protect":                    authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/rollbacks/{operation}":                 authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/rollbacks/{operation}/verify":         authz.OrgActionDeployApp,
	"POST /v1/apps/{slug}/rollbacks/{operation}/cancel":         authz.OrgActionDeployApp,
	"POST /v1/apps/{slug}/rollbacks/{operation}/recheck":        authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/rollbacks/{operation}/undo/preview":    authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/rollbacks/{operation}/undo":           authz.OrgActionDeployApp,
	"PUT /v1/apps/{slug}/regression-incidents/{id}/repair":      authz.OrgActionDeployApp,
	"POST /v1/apps/{slug}/rollouts/recover":                     authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/rollouts/{id}/observation":             authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/debug/rollout":                         authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/release-review":                        authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/config/rollback":                      authz.OrgActionConfigureApp,
	"GET /v1/apps/{slug}/config/rollback/requests/{request_id}": authz.OrgActionReadApp,
	"POST /v1/deployments/{id}/canary/advance":                  authz.OrgActionDeployApp,
	"GET /v1/deployments/{id}/canary/profile-gate":              authz.OrgActionReadApp,
	"PATCH /v1/deployments/{id}/traffic":                        authz.OrgActionDeployApp,
	"POST /v1/deployments/{id}/promote":                         authz.OrgActionDeployApp,
	"POST /v1/deployments/{id}/promote-with-application-ack":    authz.OrgActionDeployApp,
	"POST /v1/deployments/{id}/promote-with-prepared-cache":     authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/freeze-status":                         authz.OrgActionReadApp,
	// Deploy freezes (ADR-20261019071733 amendment 4): a member who deploys
	// may freeze an app with a window and lift a window they created; the
	// handlers hold standing policies and everyone else's freezes to owners
	// and admins.
	"GET /v1/apps/{slug}/freezes":                                                     authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/freezes":                                                    authz.OrgActionDeployApp,
	"DELETE /v1/apps/{slug}/freezes/{id}":                                             authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/release-automation":                                          authz.OrgActionReadApp,
	"PUT /v1/apps/{slug}/release-automation":                                          authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/deployment-check-policy":                                     authz.OrgActionReadApp,
	"PUT /v1/apps/{slug}/deployment-check-policy":                                     authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/release-gates":                                               authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/release-gates":                                              authz.OrgActionManageAppSecurity,
	"DELETE /v1/apps/{slug}/release-gates/{name}":                                     authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/route-health/gate":                                           authz.OrgActionReadApp,
	"PUT /v1/apps/{slug}/route-health/gate":                                           authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/route-health/deployments/{deployment}":                       authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/route-health/deployments/{deployment}/history":               authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/route-health/deployments/{deployment}/history/{decision_id}": authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/route-health/deployments/{deployment}/impact":                authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/route-health/deployments/{deployment}/investigation":         authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/alert-rollbacks":                                             authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/alert-rollbacks/{fire}":                                      authz.OrgActionReadApp,

	// Durable workflows (Hunt 13 H13-2). Viewers read runs; developers start,
	// steer and replay them, as they deploy the code the runs execute.
	// Binding a callback's webhook verification secret manages a secret. Run
	// URLs name no app, so indirectlyAddressedApp resolves the run's app.
	"POST /v1/apps/{slug}/workflows/{name}/runs":           authz.OrgActionDeployApp,
	"POST /v1/apps/{slug}/workflows/{name}/agent-sessions": authz.OrgActionDeployApp,
	// A team runs the app's agents, as a deploy may.
	"GET /v1/apps/{slug}/agent-teams":                                        authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/agent-teams/{name}/missions":                       authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/session-agents":                                     authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/workflows/run-starts/{name}":                        authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/workflows/runs":                                     authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/workflows/runs:cancel-preview":                     authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/workflows/runs:cancel-queued":                      authz.OrgActionDeployApp,
	"GET /v1/apps/{slug}/workflows/schedules":                                authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/workflows/schedules/{name}/preview":                 authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/workflows/schedules/occurrences":                    authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/workflows/schedules/occurrences:replay-preview":    authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/workflows/schedules/occurrences:replay":            authz.OrgActionDeployApp,
	"GET /v1/workflows/runs/{id}":                                            authz.OrgActionReadApp,
	"GET /v1/workflows/runs/{id}/steps":                                      authz.OrgActionReadApp,
	"GET /v1/workflows/runs/{id}/steps/{step}/attempts":                      authz.OrgActionReadApp,
	"GET /v1/workflows/runs/{id}/diagnostics":                                authz.OrgActionReadApp,
	"GET /v1/workflows/runs/{id}/resumes":                                    authz.OrgActionReadApp,
	"GET /v1/workflows/runs/{id}/callbacks":                                  authz.OrgActionReadApp,
	"GET /v1/workflows/runs/{id}/callbacks/{callback_id}/webhook-binding":    authz.OrgActionReadApp,
	"POST /v1/workflows/runs/{id}/cancel":                                    authz.OrgActionDeployApp,
	"POST /v1/workflows/runs/{id}/resume":                                    authz.OrgActionDeployApp,
	"POST /v1/workflows/runs/{id}/events":                                    authz.OrgActionDeployApp,
	"POST /v1/workflows/runs/{id}/steps/{step}/retry":                        authz.OrgActionDeployApp,
	"POST /v1/workflows/runs/{id}/callbacks/{callback_id}":                   authz.OrgActionDeployApp,
	"PUT /v1/workflows/runs/{id}/callbacks/{callback_id}/webhook-binding":    authz.OrgActionManageAppSecrets,
	"DELETE /v1/workflows/runs/{id}/callbacks/{callback_id}/webhook-binding": authz.OrgActionManageAppSecrets,

	// Company-app integrations (ADR-20261026151103): the organization, not
	// only the app's creator, governs where a company app's alerts, logs and
	// events go. Members read them; owners and admins create, change and
	// remove them, since each sends company data to a destination outside
	// Gregale. The handlers keep the creator's account-wide alert rules and
	// notification channels to the creator. Binding an outbound integration
	// spends the creator's provider credential, so only unbinding is shared.
	"GET /v1/apps/{slug}/alerts":                     authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/alerts":                    authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/alerts/{id}":                authz.OrgActionReadApp,
	"PATCH /v1/apps/{slug}/alerts/{id}":              authz.OrgActionManageAppSecurity,
	"DELETE /v1/apps/{slug}/alerts/{id}":             authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/alerts/{id}/rotate-secret": authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/alerts/{id}/deliveries":     authz.OrgActionReadApp,
	// The anomaly preview reads the app's own metrics, like an alert's history.
	"GET /v1/apps/{slug}/alerts/anomaly-preview": authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/log-drains":             authz.OrgActionReadApp,
	// AI gateway access tokens act as their app. Minting stays with the
	// app's creator (their standing keeps the tokens working); a company's
	// owners and admins can see and revoke them once the creator is gone.
	"GET /v1/apps/{slug}/ai-access-tokens":                        authz.OrgActionManageAppSecurity,
	"DELETE /v1/apps/{slug}/ai-access-tokens/{token}":             authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/log-drains":                             authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/log-drains/{id}":                         authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/log-drains/{id}/health":                  authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/log-drains/{id}/analytics":               authz.OrgActionReadApp,
	"PATCH /v1/apps/{slug}/log-drains/{id}":                       authz.OrgActionManageAppSecurity,
	"DELETE /v1/apps/{slug}/log-drains/{id}":                      authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/webhooks":                                authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/webhooks":                               authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/webhooks/{id}":                           authz.OrgActionReadApp,
	"PATCH /v1/apps/{slug}/webhooks/{id}":                         authz.OrgActionManageAppSecurity,
	"DELETE /v1/apps/{slug}/webhooks/{id}":                        authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/webhooks/{id}/rotate-secret":            authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/webhooks/{id}/rollout-outcomes":         authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/webhooks/{id}/health":                    authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/webhooks/{id}/deliveries":                authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/webhooks/{id}/deliveries/{did}/attempts": authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/webhooks/{id}/deliveries/{did}/retry":   authz.OrgActionManageAppSecurity,
	// Sends a sample data_api.change delivery to the endpoint (ADR-20261130140000).
	"POST /v1/apps/{slug}/webhooks/{id}/data-change-test":    authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/outbound-bindings":                  authz.OrgActionReadApp,
	"DELETE /v1/apps/{slug}/outbound-bindings/{integration}": authz.OrgActionManageAppSecurity,

	// Standalone issue deletion complements the Issues feature route inventory.
	"DELETE /v1/apps/{slug}/issues/{issue_id}": authz.OrgActionDeployApp,

	// Metrics and request analytics are aggregates the app page already
	// shows every member who can read the app. Unreviewed, they answered
	// only the app's creator, and only while an owner or admin.
	"GET /v1/apps/{slug}/metrics":                          authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/analytics":                        authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/analytics/execution-paths":        authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/analytics/execution-path-history": authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/analytics/timeseries":             authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/analytics/route-customers":        authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/analytics/route-resources":        authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/mcp-tool-insights":                authz.OrgActionReadApp,
	// A route split creates an app, writes edge rules, resizes and may
	// delete the app it made; it takes the strictest of those (owner,
	// admin), as edge rules and app deletion do (ADR-20261121170000
	// amendment 2).
	"POST /v1/apps/{slug}/route-splits":        authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/route-splits":         authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/route-splits/{id}":    authz.OrgActionReadApp,
	"DELETE /v1/apps/{slug}/route-splits/{id}": authz.OrgActionManageAppSecurity,

	// Credentials a company app issues (ADR-20261026151103 amendment 1).
	// Each one is shown once to the member who mints or sets it and keeps
	// working after that member leaves, so owners and admins, not only the
	// app's creator, list, rotate and revoke them: consumer API keys,
	// inbound-webhook signing secrets, issue ingest tokens, the realtime
	// endpoint's client authentication and its publisher and worker
	// credentials, and AI gateway access tokens. Minting an AI access token
	// spends the creator's provider credential, so only revoking is shared.
	"GET /v1/apps/{slug}/consumers":                                                                                     authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/consumers/{consumer_id}":                                                                       authz.OrgActionManageAppSecurity,
	"DELETE /v1/apps/{slug}/consumers/{consumer_id}":                                                                    authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/consumers/{consumer_id}/keys":                                                                  authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/consumers/{consumer_id}/keys":                                                                 authz.OrgActionManageAppSecurity,
	"DELETE /v1/apps/{slug}/consumers/{consumer_id}/keys/{key_id}":                                                      authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/inbound-webhooks":                                                                              authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/inbound-webhooks/{id}":                                                                         authz.OrgActionManageAppSecurity,
	"PATCH /v1/apps/{slug}/inbound-webhooks/{id}":                                                                       authz.OrgActionManageAppSecurity,
	"DELETE /v1/apps/{slug}/inbound-webhooks/{id}":                                                                      authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/issue-ingest-tokens":                                                                           authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/issue-ingest-tokens":                                                                          authz.OrgActionManageAppSecurity,
	"DELETE /v1/apps/{slug}/issue-ingest-tokens/{token_id}":                                                             authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/issue-browser-keys":                                                                            authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/issue-browser-keys":                                                                           authz.OrgActionManageAppSecurity,
	"DELETE /v1/apps/{slug}/issue-browser-keys/{key_id}":                                                                authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/realtime/endpoints":                                                                            authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/realtime/endpoints/{id}":                                                                       authz.OrgActionManageAppSecurity,
	"PATCH /v1/apps/{slug}/realtime/endpoints/{id}":                                                                     authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/auth/rotate":                                                          authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/auth/rotate/finalize":                                                 authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/publish-credentials":                                                   authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/publish-credentials":                                                  authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/publish-credentials/{credential_id}/rotate":                           authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/publish-credentials/{credential_id}/revoke":                           authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/credentials":                         authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/credentials":                        authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/credentials/{credential_id}/rotate": authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/credentials/{credential_id}/revoke": authz.OrgActionManageAppSecurity,

	// Custom domains, crons and invocations (ADR-20261026151103 amendment 4).
	// Their URLs name a domain, cron or invocation, or the create request
	// names the app in its body; indirectlyAddressedApp or the handler
	// resolves the app. Unmapped, only the app's creator reached them, so a
	// company's owners could not remove a production domain or stop a cron on
	// an app another member created, and the creator's personal plan priced
	// them (bug hunt 2026-10-28 B9, H90). Members read them; members who
	// deploy configure and operate them, as they do the app's code and
	// environment. Legacy /v1/triggers stay personal-only (QueuePattern;
	// docs/organization-queues.md).
	"POST /v1/domains":                         authz.OrgActionConfigureApp,
	"POST /v1/domains/plan":                    authz.OrgActionConfigureApp,
	"POST /v1/domains/apply":                   authz.OrgActionConfigureApp,
	"GET /v1/domains/{domain}":                 authz.OrgActionReadApp,
	"GET /v1/domains/{domain}/doctor":          authz.OrgActionReadApp,
	"DELETE /v1/domains/{domain}":              authz.OrgActionConfigureApp,
	"POST /v1/domains/{domain}/verify":         authz.OrgActionConfigureApp,
	"POST /v1/domains/{domain}/default":        authz.OrgActionConfigureApp,
	"POST /v1/domains/{domain}/retry":          authz.OrgActionConfigureApp,
	"GET /v1/domains/{domain}/hosts":           authz.OrgActionReadApp,
	"PUT /v1/domains/{domain}/hosts":           authz.OrgActionConfigureApp,
	"DELETE /v1/domains/{domain}/hosts":        authz.OrgActionConfigureApp,
	"GET /v1/crons":                            authz.OrgActionReadApp,
	"POST /v1/crons":                           authz.OrgActionConfigureApp,
	"GET /v1/crons/{id}":                       authz.OrgActionReadApp,
	"GET /v1/crons/{id}/status":                authz.OrgActionReadApp,
	"PATCH /v1/crons/{id}":                     authz.OrgActionConfigureApp,
	"PATCH /v1/crons/{id}/labels":              authz.OrgActionConfigureApp,
	"DELETE /v1/crons/{id}":                    authz.OrgActionConfigureApp,
	"GET /v1/crons/{id}/occurrences":           authz.OrgActionReadApp,
	"GET /v1/crons/{id}/runs":                  authz.OrgActionReadApp,
	"GET /v1/crons/{id}/runs/{run_id}":         authz.OrgActionReadAppLogs,
	"POST /v1/crons/{id}/run":                  authz.OrgActionDeployApp,
	"POST /v1/crons/{id}/runs/{run_id}/cancel": authz.OrgActionDeployApp,
	// A manual run's request is read by whoever may read its cron: a member
	// who ran a company cron polls it under the company's account.
	"GET /v1/cron-fire-now-requests/{request_id}": authz.OrgActionReadApp,
	"GET /v1/invocations/{id}":                    authz.OrgActionReadAppLogs,
	"POST /v1/invocations/{id}/replay":            authz.OrgActionDeployApp,
	"POST /v1/invocations/{id}/replay-keyed":      authz.OrgActionDeployApp,

	// Session-only dashboard and GitHub install routes (Authorize, called
	// from the dashboard session gate). Their reads take OrgActionReadApp
	// (see dashboardRead); writes with a /v1 twin take the twin's action, and
	// every other write keeps the creator-owner/admin fallback.
	"GET /v1/apps/{slug}/install":                                authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/install/bind":                           authz.OrgActionReadApp,
	"POST /dashboard/apps/{slug}/env":                            authz.OrgActionConfigureApp,
	"POST /dashboard/apps/{slug}/env/{key}/delete":               authz.OrgActionConfigureApp,
	"POST /dashboard/apps/{slug}/secrets":                        authz.OrgActionManageAppSecrets,
	"POST /dashboard/apps/{slug}/secrets/{key}/delete":           authz.OrgActionManageAppSecrets,
	"POST /dashboard/apps/{slug}/secrets/{key}/rotate":           authz.OrgActionManageAppSecrets,
	"POST /dashboard/apps/{slug}/secret-references":              authz.OrgActionManageAppSecrets,
	"POST /dashboard/apps/{slug}/secret-references/{key}/delete": authz.OrgActionManageAppSecrets,
	// Park, wake and restart; rollback; deployment retry; outbound webhooks
	// (bug hunt 2026-10-28 B36).
	"POST /dashboard/apps/{slug}/instances/{action}":                                           authz.OrgActionDeployApp,
	"POST /dashboard/apps/{slug}/rollback":                                                     authz.OrgActionDeployApp,
	"POST /dashboard/apps/{slug}/deployments/{id}/retry":                                       authz.OrgActionDeployApp,
	"POST /dashboard/apps/{slug}/rollouts/{attempt_id}/repair-draft":                           authz.OrgActionDeployApp,
	"POST /dashboard/apps/{slug}/rollouts/{attempt_id}/revalidate-repair":                      authz.OrgActionDeployApp,
	"GET /dashboard/apps/{slug}/rollouts/{attempt_id}/repair-promotion":                        authz.OrgActionReadApp,
	"POST /dashboard/apps/{slug}/rollouts/{attempt_id}/repair-promotion":                       authz.OrgActionDeployApp,
	"POST /dashboard/apps/{slug}/deployments/{id}/preview-response":                            authz.OrgActionDeployApp,
	"GET /dashboard/apps/{slug}/deployments/{id}/preview-fix":                                  authz.OrgActionReadApp,
	"GET /dashboard/apps/{slug}/deployments/{id}/preview-fix-track":                            authz.OrgActionReadApp,
	"GET /dashboard/apps/{slug}/deployments/{id}/preview-regression":                           authz.OrgActionReadApp,
	"GET /dashboard/apps/{slug}/preview-production/{id}":                                       authz.OrgActionReadApp,
	"POST /dashboard/apps/{slug}/deployments/{id}/preview-fix":                                 authz.OrgActionDeployApp,
	"POST /dashboard/apps/{slug}/preview-request-comparisons/{before_request}/{after_request}": authz.OrgActionDeployApp,
	"POST /dashboard/apps/{slug}/deployments/{id}/preview-review-link":                         authz.OrgActionManageAppSecurity,
	"POST /dashboard/apps/{slug}/deployment-check-policy":                                      authz.OrgActionManageAppSecurity,
	"POST /dashboard/apps/{slug}/deployments/{id}/preview-browser":                             authz.OrgActionManageAppSecurity,
	// App viewers are invited to review as well as developers. This action
	// only updates the feedback record and never changes the deployment.
	"POST /dashboard/apps/{slug}/deployments/{id}/preview-feedback":    authz.OrgActionReadApp,
	"POST /dashboard/apps/{slug}/webhooks":                             authz.OrgActionManageAppSecurity,
	"POST /dashboard/apps/{slug}/webhooks/{id}/delete":                 authz.OrgActionManageAppSecurity,
	"POST /dashboard/apps/{slug}/webhooks/{id}/toggle":                 authz.OrgActionManageAppSecurity,
	"POST /dashboard/apps/{slug}/webhooks/{id}/rotate-secret":          authz.OrgActionManageAppSecurity,
	"POST /dashboard/apps/{slug}/webhooks/{id}/deliveries/{did}/retry": authz.OrgActionManageAppSecurity,
	// Team triage (ADR-1456–1498): members claim and acknowledge incidents;
	// the handlers require the deploy-write scope.
	"POST /dashboard/apps/{slug}/issues/{issue_id}/triage":                              authz.OrgActionDeployApp,
	"POST /dashboard/apps/{slug}/issues/tracker-notifications/triage/{notification_id}": authz.OrgActionDeployApp,
	// Edge rules (ADR-091 amendment 2026-10-31, round 7). Unreviewed, they
	// fell back to the creator alone: no other owner or admin could change a
	// company app's rules or switch on attack mode, and once the creator left
	// nobody could. Members who can read the app read its rules, history,
	// events and trace; owners and admins change them, as they do the app's
	// security settings. Purging cached responses is a deploy-level action.
	// The other surfaces that write a company app's edge rules (ADR-091
	// amendment 2026-11-02, review round 8): an OpenAPI policy apply and a
	// route-policy apply create rules as the edge-rule routes do, so they
	// take the same permission; importing or editing the contract they read
	// is app configuration; previews, plans, receipts and suggestions read.
	"GET /v1/apps/{slug}/openapi":                                                 authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/openapi/preview":                                         authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/openapi/diff":                                            authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/openapi/dry-run":                                        authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/openapi":                                                authz.OrgActionConfigureApp,
	"DELETE /v1/apps/{slug}/openapi":                                              authz.OrgActionConfigureApp,
	"POST /v1/apps/{slug}/openapi/apply":                                          authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/deployments/{deployment}/openapi":                        authz.OrgActionReadApp,
	"PATCH /v1/apps/{slug}/deployments/{deployment}/openapi":                      authz.OrgActionConfigureApp,
	"DELETE /v1/apps/{slug}/deployments/{deployment}/openapi":                     authz.OrgActionConfigureApp,
	"GET /v1/apps/{slug}/deployments/{deployment}/route-policy":                   authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/route-policy/plan":                                      authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/route-policy/apply":                                     authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/route-policy/receipts/{receipt_id}":                      authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/throttle-suggestions":                                    authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/policy/status":                                           authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/edge-rules":                                              authz.OrgActionReadApp,
	"GET /v1/edge-rules/{id}":                                                     authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/edge-rules/versions":                                     authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/edge-rules/versions/{version}":                           authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/edge-rules/stats":                                        authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/edge-rules/suggestions":                                  authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/edge-rules/events":                                       authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/edge-rules/waf-review":                                   authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/edge-protection":                                         authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/protection":                                              authz.OrgActionReadApp,
	"PUT /v1/apps/{slug}/protection":                                              authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/edge-protection/attack-mode":                             authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/edge-rules":                                             authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/edge-rules/{id}/cache-check":                            authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/edge-rules/{id}/cache-inspect":                          authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/cache-saved-checks":                                      authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/cache-saved-checks":                                     authz.OrgActionConfigureApp,
	"POST /v1/apps/{slug}/cache-saved-checks/{check_id}/run":                      authz.OrgActionConfigureApp,
	"PATCH /v1/apps/{slug}/cache-saved-checks/{check_id}":                         authz.OrgActionConfigureApp,
	"DELETE /v1/apps/{slug}/cache-saved-checks/{check_id}":                        authz.OrgActionConfigureApp,
	"POST /v1/apps/{slug}/edge-rules/{id}/cache-refresh":                          authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/edge-rules/{id}/cache-refresh/{receipt_id}/recheck":     authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/edge-rules/{id}/cache-refresh/{receipt_id}/recheck-all": authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/edge-rules/{id}/cache-refresh/{receipt_id}/save-check":  authz.OrgActionConfigureApp,
	"GET /v1/apps/{slug}/edge-rules/{id}/cache-refresh":                           authz.OrgActionReadApp,
	"GET /v1/apps/{slug}/cache-refresh-plan":                                      authz.OrgActionReadApp,
	"PUT /v1/apps/{slug}/cache-refresh-plan":                                      authz.OrgActionManageAppSecurity,
	"PATCH /v1/apps/{slug}/cache-refresh-plan":                                    authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/deployments/{deployment}/cache-refresh":                  authz.OrgActionReadApp,
	"POST /v1/apps/{slug}/deployments/{deployment}/cache-refresh":                 authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/deployments/{deployment}/cache-preflight":               authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/deployments/{deployment}/cache-preflight/start":         authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/deployments/{deployment}/cache-preflight/prepare":       authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/deployments/{deployment}/cache-preflight/edge-readiness": authz.OrgActionReadApp,
	"PATCH /v1/edge-rules/{id}":                                                   authz.OrgActionManageAppSecurity,
	"DELETE /v1/edge-rules/{id}":                                                  authz.OrgActionManageAppSecurity,
	"POST /v1/edge-rules/{id}/waf-exclusions":                                     authz.OrgActionManageAppSecurity,
	"GET /v1/apps/{slug}/edge-rules/waf-emergency":                                authz.OrgActionReadApp,
	"PUT /v1/apps/{slug}/edge-rules/waf-emergency/{rule}/exclusion":               authz.OrgActionManageAppSecurity,
	"DELETE /v1/apps/{slug}/edge-rules/waf-emergency/{rule}/exclusion":            authz.OrgActionManageAppSecurity,
	"POST /v1/apps/{slug}/edge-rules/rollback":                                    authz.OrgActionManageAppSecurity,
	"PUT /v1/apps/{slug}/edge-protection/attack-mode":                             authz.OrgActionManageAppSecurity,
	"DELETE /v1/apps/{slug}/edge-protection/attack-mode":                          authz.OrgActionManageAppSecurity,
	"DELETE /v1/apps/{slug}/cache":                                                authz.OrgActionDeployApp,
	"POST /dashboard/apps/{slug}/edge-rules/trace":                                authz.OrgActionReadApp,
	"POST /dashboard/apps/{slug}/edge-rules":                                      authz.OrgActionManageAppSecurity,
	"POST /dashboard/apps/{slug}/edge-rules/{id}/toggle":                          authz.OrgActionManageAppSecurity,
	"POST /dashboard/apps/{slug}/edge-rules/{id}/mode":                            authz.OrgActionManageAppSecurity,
	"POST /dashboard/apps/{slug}/edge-rules/{id}/delete":                          authz.OrgActionManageAppSecurity,
	"POST /dashboard/apps/{slug}/edge-rules/{id}/edit":                            authz.OrgActionManageAppSecurity,
	"POST /dashboard/apps/{slug}/edge-rules/{id}/waf-exclusions":                  authz.OrgActionManageAppSecurity,
	"POST /dashboard/apps/{slug}/edge-rules/{id}/waf-block":                       authz.OrgActionManageAppSecurity,
	"POST /dashboard/apps/{slug}/edge-rules/rollback":                             authz.OrgActionManageAppSecurity,
	"POST /dashboard/apps/{slug}/edge-rules/security-headers":                     authz.OrgActionManageAppSecurity,
	"POST /dashboard/apps/{slug}/edge-rules/recipes":                              authz.OrgActionManageAppSecurity,
	"POST /dashboard/apps/{slug}/edge-protection/attack-mode":                     authz.OrgActionManageAppSecurity,
	// The app page's list forms act on the lists of the account the app's
	// rules belong to; a list edit also passes the check of every app whose
	// rules use the list (ADR-091 amendment 2026-10-30).
	"POST /dashboard/apps/{slug}/edge-rule-lists":               authz.OrgActionManageAppSecurity,
	"POST /dashboard/apps/{slug}/edge-rule-lists/{name}/update": authz.OrgActionManageAppSecurity,
	"POST /dashboard/apps/{slug}/edge-rule-lists/{name}/delete": authz.OrgActionManageAppSecurity,
	// With ?app=<slug>, the list and preset APIs manage a company app's own
	// lists and presets (ADR-091 amendment 2026-11-03, review round 9).
	"GET /v1/edge-rule-lists":           authz.OrgActionReadApp,
	"GET /v1/edge-rule-lists/{name}":    authz.OrgActionReadApp,
	"POST /v1/edge-rule-lists":          authz.OrgActionManageAppSecurity,
	"PATCH /v1/edge-rule-lists/{name}":  authz.OrgActionManageAppSecurity,
	"DELETE /v1/edge-rule-lists/{name}": authz.OrgActionManageAppSecurity,
	"GET /v1/cors-presets":              authz.OrgActionReadApp,
	"GET /v1/cors-presets/{id}":         authz.OrgActionReadApp,
	"POST /v1/cors-presets":             authz.OrgActionManageAppSecurity,
	"PATCH /v1/cors-presets/{id}":       authz.OrgActionManageAppSecurity,
	"DELETE /v1/cors-presets/{id}":      authz.OrgActionManageAppSecurity,
}

// dashboardRead reports a read of a session-only dashboard app page, which
// takes the same permission as GET /v1/apps/{slug}.
func dashboardRead(r *http.Request) bool {
	return (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.HasPrefix(r.URL.Path, "/dashboard/apps/")
}
