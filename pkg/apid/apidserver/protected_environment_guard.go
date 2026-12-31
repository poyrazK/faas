package apidserver

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/state"
)

// protectedChange names the kind of a request ADR-20261205155648 decision 5
// holds in a protected production environment (slices 3 and 4). A caller who
// does not act directly gets a held change; repeating the same request once
// it is approved applies it (amendment 6).
type protectedChange state.EnvironmentChangeKind

const (
	protectedChangeConfig  = protectedChange(state.EnvironmentChangeConfig)
	protectedChangeScaling = protectedChange(state.EnvironmentChangeScaling)
	protectedChangeRouting = protectedChange(state.EnvironmentChangeRouting)
)

// what describes the change for a refusal when it cannot be held.
func (c protectedChange) what() string {
	switch c {
	case protectedChangeConfig:
		return "changing environment variables, secrets, configuration or feature flags"
	case protectedChangeScaling:
		return "changing the app's settings or scaling"
	default:
		return "changing routes"
	}
}

// protectedChangeRoutes are the write routes whose change decision 5 holds
// and which the guard refuses to a developer or key in a protected
// environment. Organization mirrors use the same patterns
// (protectedChangePattern). TestProtectedChangeRoutesCoverHeldFamilies fails
// when a write route in one of these families is neither listed here nor in
// protectedChangeExempt.
var protectedChangeRoutes = map[string]protectedChange{
	"PUT /v1/apps/{slug}/env/{key}":                                                   protectedChangeConfig,
	"DELETE /v1/apps/{slug}/env/{key}":                                                protectedChangeConfig,
	"POST /v1/apps/{slug}/env/batch":                                                  protectedChangeConfig,
	"PUT /v1/apps/{slug}/secrets/{key}":                                               protectedChangeConfig,
	"DELETE /v1/apps/{slug}/secrets/{key}":                                            protectedChangeConfig,
	"POST /v1/apps/{slug}/secrets/{key}/rotate":                                       protectedChangeConfig,
	"POST /v1/apps/{slug}/secrets/{key}/undo":                                         protectedChangeConfig,
	"PUT /v1/apps/{slug}/secrets/{key}/rotation":                                      protectedChangeConfig,
	"DELETE /v1/apps/{slug}/secrets/{key}/rotation":                                   protectedChangeConfig,
	"POST /v1/apps/{slug}/config/rollback":                                            protectedChangeConfig,
	"PATCH /v1/apps/{slug}":                                                           protectedChangeScaling,
	"POST /v1/apps/{slug}/scaling":                                                    protectedChangeScaling,
	"PUT /v1/projects/{slug}/environments/{environment}/secrets/{key}":                protectedChangeConfig,
	"DELETE /v1/projects/{slug}/environments/{environment}/secrets/{key}":             protectedChangeConfig,
	"POST /v1/projects/{slug}/environments/{environment}/secrets/{key}/rotate":        protectedChangeConfig,
	"PUT /v1/projects/{slug}/environments/{environment}/config":                       protectedChangeConfig,
	"PUT /v1/projects/{slug}/environments/{environment}/flags":                        protectedChangeConfig,
	"POST /v1/projects/{slug}/environments/{environment}/flags/rollback":              protectedChangeConfig,
	"POST /v1/projects/{slug}/environments/{environment}/flags/{key}/rollout/promote": protectedChangeConfig,
	"PUT /v1/projects/{slug}/environments/{environment}/workloads/{workload}/routes":  protectedChangeRouting,
	"POST /v1/apps/{slug}/routes/insights/{id}/fix":                                   protectedChangeRouting,
}

// protectedChangeExempt are write routes in the held families that decision
// 5 never holds, or that change nothing a protected environment guards, each
// with why.
var protectedChangeExempt = map[string]string{
	"POST /v1/apps/{slug}/env/exec":                                                                "runs a command with the app's variables; changes none",
	"DELETE /v1/apps/{slug}/secrets/{key}/versions":                                                "purges past values; the live value is unchanged",
	"DELETE /v1/projects/{slug}/environments/{environment}/secrets/{key}/versions":                 "purges past values; the live value is unchanged",
	"POST /v1/apps/{slug}/rollback":                                                                "held in the handler (rollbackHoldFor, slice 2)",
	"POST /v1/apps/{slug}/rollbacks/{operation}/verify":                                            "verifies a rollback already made",
	"POST /v1/apps/{slug}/rollbacks/protect":                                                       "marks a release as a rollback target; changes no traffic",
	"POST /v1/apps/{slug}/rollbacks/{operation}/cancel":                                            "cancelling a rollback is an abort, never held (decision 5)",
	"POST /v1/apps/{slug}/rollbacks/{operation}/recheck":                                           "re-runs the health check of a rollback already made",
	"POST /v1/apps/{slug}/rollbacks/{operation}/undo":                                              "runs as a checked rollback (prepareCheckedRollback), which holds it or uses its approval",
	"POST /v1/apps/{slug}/edge-rules/rollback":                                                     "edge rules are app security, an owner's or admin's action",
	"POST /v1/projects/{slug}/environments/{environment}/flags/{key}/kill":                         "turning a feature off is incident response (decision 5)",
	"POST /v1/projects/{slug}/environments/{environment}/flags/{key}/inspect":                      "reads a flag's evaluation",
	"PUT /v1/projects/{slug}/environments/{environment}/flags/notifications":                       "who is told about flag changes",
	"POST /v1/projects/{slug}/environments/{environment}/promote":                                  "promotions are approved by an owner or admin already (decision 1)",
	"POST /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/rollback":          "undoes an approved promotion; its traffic is decided as any release's",
	"POST /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/resume":            "finishes a promotion that was approved when it was admitted (decision 1)",
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/rollback":                    "release-set activation is refused to developers (protectedDeployProblem)",
	"POST /v1/projects/{slug}/environments/{environment}/release-sets/start":                       "release-set publication is refused to developers (protectedDeployProblem)",
	"POST /v1/projects/{slug}/rollbacks":                                                           "refused in preflight to callers who do not act directly (projectRollbackHoldProblem)",
	"POST /v1/projects/{slug}/rollbacks/{operation}/pause":                                         "pausing is never held (decision 5)",
	"POST /v1/projects/{slug}/rollbacks/{operation}/resume":                                        "resumes a rollback already started",
	"POST /v1/projects/{slug}/rollbacks/{operation}/undo":                                          "refused to callers who do not act directly (projectRollbackHoldProblem)",
	"POST /v1/projects/{slug}/rollbacks/targets/{deploy}/protection":                               "marks a release as a rollback target; changes no traffic",
	"DELETE /v1/apps/{slug}":                                                                       "deleting an app needs delete_app, an owner's or admin's action",
	"POST /v1/apps/{slug}/routes/verdicts":                                                         "records route verdicts; changes no routing",
	"POST /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/{action}":          "decides or cancels a promotion, which an owner or admin approves (decision 1)",
	"POST /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/recover-migration": "recovers an approved promotion's migration",
	"DELETE /v1/projects/{slug}/environments/{environment}":                                        "deleting an environment needs delete_project, an owner's or admin's action",
	"PATCH /v1/projects/{slug}/environments/{environment}":                                         "protection, expiry and channels need manage_project_security (decision 10)",
}

// neverHeldAppSettings are the PATCH /v1/apps/{slug} fields decision 5
// never holds: pausing or parking an app stays fast.
var neverHeldAppSettings = map[string]bool{"pause": true, "maintenance_mode": true}

// protectedChangePattern maps an organization mirror's pattern to the
// account pattern the tables use.
func protectedChangePattern(pattern string) string {
	pattern = strings.Replace(pattern, "/v1/orgs/{organization}/projects/", "/v1/projects/", 1)
	return strings.Replace(pattern, "/v1/orgs/{organization}/apps/", "/v1/apps/", 1)
}

// protectedChangeGuard holds a request decision 5 holds, in the protected
// production environment of a company project, for a caller who does not
// act there directly, while protected_environment_approvals is on: it
// answers 428 with the held change, and lets the same request through once
// after it is approved (amendment 6). Other environments keep the handlers'
// own rules (promotion or plan only), as does everything with the flag off.
// Personal apps and projects carry no access grant, and their one person
// acts directly, so they pass.
func (s *server) protectedChangeGuard(next accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		change, ok := protectedChangeRoutes[protectedChangePattern(r.Pattern)]
		if !ok {
			next(w, r, acct)
			return
		}
		p, use := s.protectedChangeProblem(r, change)
		if p != nil {
			api.WriteProblem(w, p)
			return
		}
		if use == nil {
			next(w, r, acct)
			return
		}
		// An approval is used only by a request that applies: a refusal or
		// failure further in gives it back.
		rec := &statusRecorder{ResponseWriter: w}
		next(rec, r, acct)
		s.settleApproval(r, use, succeeded(rec.status))
	}
}

func (s *server) protectedChangeProblem(r *http.Request, change protectedChange) (*api.Problem, *approvalUse) {
	app, environment, ok := protectedChangeTarget(r, change)
	if !ok || environmentSlugForScope(environment) != "production" || !s.environmentApprovalsOn(app) {
		return nil, nil
	}
	if change == protectedChangeScaling && r.Method == http.MethodPatch && onlyNeverHeldSettings(r) {
		return nil, nil
	}
	env, direct, p := s.actsDirectlyIn(r.Context(), app, environment)
	if p != nil || direct {
		return p, nil
	}
	return s.heldRequestProblem(r, app, env, change)
}

// protectedChangeTarget names the company app (or, for a project route, a
// stand-in carrying the project) and the environment the change lands in.
// A project route names it in {environment}. An app route names it in the
// query parameter its handler reads, and only that one, so a parameter the
// handler ignores cannot steer the guard: variables, secrets and config
// read ?scope= (scopeFromQuery), settings and scaling read ?environment=
// (appEnvironmentSettings), and route fixes take none. An absent parameter
// is production, as it is for the handler.
func protectedChangeTarget(r *http.Request, change protectedChange) (state.App, string, bool) {
	if grant, ok := projectaccess.From(r.Context()); ok && grant.Project.ID != "" {
		environment := strings.TrimSpace(r.PathValue("environment"))
		if environment == "" {
			return state.App{}, "", false
		}
		return state.App{AccountID: grant.Project.AccountID, OrgID: grant.Project.OrgID, ProjectID: grant.Project.ID}, environment, true
	}
	grant, ok := appaccess.From(r)
	if !ok || grant.App.ProjectID == "" {
		return state.App{}, "", false
	}
	environment := ""
	if param := appChangeEnvironmentParam(change); param != "" {
		environment = strings.TrimSpace(r.URL.Query().Get(param))
	}
	return grant.App, environmentSlugForScope(environment), true
}

// appChangeEnvironmentParam is the query parameter an app route's handler
// reads its environment from, by the kind of change the route makes.
func appChangeEnvironmentParam(change protectedChange) string {
	switch change {
	case protectedChangeConfig:
		return scopeQueryParam
	case protectedChangeScaling:
		return "environment"
	default:
		return ""
	}
}

// onlyNeverHeldSettings reports whether a PATCH body sets only fields
// decision 5 never holds. The body is restored for the handler.
func onlyNeverHeldSettings(r *http.Request) bool {
	if r.Body == nil {
		return true
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, httpkit.DefaultJSONBodyMaxBytes+1))
	r.Body = io.NopCloser(bytes.NewReader(body))
	if err != nil {
		return false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		return false
	}
	for field := range fields {
		if !neverHeldAppSettings[field] {
			return false
		}
	}
	return true
}
