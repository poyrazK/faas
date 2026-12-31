// Package orgmoves moves a project with its apps, or an app that is not in a
// project, into another organization (ADR-20261129140000). The caller must be
// an owner or admin of both organizations; the target plan must fit what
// moves. Moving back is the undo.
package orgmoves

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// Store is what a move reads and writes.
type Store interface {
	state.OrgResourceMoveStore
	OrgBySlug(ctx context.Context, slug string) (state.Org, error)
	OrgByID(ctx context.Context, id string) (state.Org, error)
	OrgByPersonalAccount(ctx context.Context, accountID string) (state.Org, error)
	OrgAccessSnapshot(ctx context.Context, orgID, accountID string) (state.OrgAccessSnapshot, error)
	ProjectByOrgSlug(ctx context.Context, orgID, slug string) (state.Project, error)
	AppBySlug(ctx context.Context, slug string) (state.App, error)
}

const docsURL = "https://gregale.dev/docs/account#moving-a-project-or-app-into-another-organization"

// Move moves req's project or app from req.FromOrg into target. actor has
// already been loaded as a member of target with targetRole.
func Move(ctx context.Context, store Store, actor state.Account, target state.Org, targetRole state.OrgRole, req api.OrgMoveRequest) (api.OrgMoveResponse, *api.Problem) {
	if req.Kind != api.OrgMoveKindProject && req.Kind != api.OrgMoveKindApp {
		return api.OrgMoveResponse{}, api.ErrValidation(`kind must be "project" or "app"`)
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return api.OrgMoveResponse{}, api.ErrValidation("name is required")
	}
	if !ownerOrAdmin(targetRole) {
		return api.OrgMoveResponse{}, notAdmin(target.Slug)
	}
	from, problem := sourceOrg(ctx, store, actor, req.Kind, name, strings.TrimSpace(req.FromOrg))
	if problem != nil {
		return api.OrgMoveResponse{}, problem
	}
	subject, problem := resolveSubject(ctx, store, from, req.Kind, name)
	if problem != nil {
		return api.OrgMoveResponse{}, problem
	}
	limits, _ := api.LimitsFor(actor.Plan)
	targetPlan := target.Plan
	if target.Personal {
		targetPlan = actor.Plan
	}
	move, err := store.MoveOrgResources(ctx, state.OrgResourceMoveRequest{
		Kind: state.OrgResourceMoveKind(req.Kind), SubjectID: subject, FromOrgID: from.ID, ToOrgID: target.ID,
		ActorAccountID: actor.ID, PersonalLimits: limits, DatabaseFit: databaseFit, DryRun: req.DryRun,
	})
	if err != nil {
		return api.OrgMoveResponse{}, Problem(err, req.Kind, name, target, targetPlan)
	}
	return api.OrgMoveResponse{
		ID: move.ID, Kind: req.Kind, Name: name, FromOrg: from.Slug, ToOrg: target.Slug,
		AppIDs: move.AppIDs, DatabaseIDs: move.DatabaseIDs, CreatedAt: move.CreatedAt,
		Apps: move.AppSlugs, Databases: move.DatabaseNames, DryRun: move.DryRun,
	}, nil
}

// sourceOrg resolves the organization the project or app is in now. An
// empty fromSlug means the app's own organization, or the caller's personal
// organization for a project. The caller must administer it.
func sourceOrg(ctx context.Context, store Store, actor state.Account, kind, name, fromSlug string) (state.Org, *api.Problem) {
	var from state.Org
	var err error
	switch {
	case fromSlug != "":
		from, err = store.OrgBySlug(ctx, fromSlug)
	case kind == api.OrgMoveKindApp:
		app, appErr := store.AppBySlug(ctx, name)
		if appErr != nil {
			return state.Org{}, notFound("app " + name)
		}
		from, err = appOrg(ctx, store, app)
	default:
		from, err = store.OrgByPersonalAccount(ctx, actor.ID)
	}
	what := "organization " + fromSlug
	if fromSlug == "" {
		what = kind + " " + name
	}
	// Not an admin there reads like no such organization: a caller learns
	// nothing about organizations they cannot manage.
	if err != nil || !callerAdministers(ctx, store, actor, from) {
		return state.Org{}, notFound(what)
	}
	return from, nil
}

// databaseFitError refuses a move whose databases the target plan does not
// include.
type databaseFitError struct{ problem *api.Problem }

func (e *databaseFitError) Error() string { return e.problem.Detail }

// databaseFit checks moved managed PostgreSQL databases against the plan of
// the subject whose database limit they now count toward, as database
// creation does: the plan must include managed PostgreSQL and each
// database's service class, and held, the subject's count after the move,
// must be within its database limit.
func databaseFit(plan api.Plan, held int, moving []state.OrgResourceMoveDatabase) error {
	limits, ok := api.ManagedPostgresLimitsFor(plan)
	if !ok || limits.NotIncluded || limits.DatabasesMax == 0 {
		return &databaseFitError{api.NewProblem(http.StatusForbidden, planLimitDatabasesCode, "Plan has no managed PostgreSQL",
			fmt.Sprintf("The %s plan includes no managed PostgreSQL; %d database(s) would move with the apps.", plan, len(moving))).
			WithLimit(0, int64(len(moving))).WithDocs("https://gregale.dev/docs/plans")}
	}
	if held > limits.DatabasesMax {
		return &databaseFitError{api.NewProblem(http.StatusForbidden, planLimitDatabasesCode, "Database limit reached",
			fmt.Sprintf("The %s plan allows %d managed PostgreSQL database(s); after the move its databases would count %d.", plan, limits.DatabasesMax, held)).
			WithLimit(int64(limits.DatabasesMax), int64(held)).WithDocs("https://gregale.dev/docs/plans")}
	}
	for _, d := range moving {
		if !managedpostgres.PlanAllowsClass(limits, managedpostgres.ServiceClass(d.ServiceClass)) {
			return &databaseFitError{api.NewProblem(http.StatusForbidden, planLimitDatabasesCode, "Database class not in plan",
				fmt.Sprintf("Database %s uses the %s class, which the %s plan does not include; resize it first.", d.Name, d.ServiceClass, plan)).
				WithDocs("https://gregale.dev/docs/plans")}
		}
	}
	return nil
}

func ownerOrAdmin(role state.OrgRole) bool {
	return role == state.OrgRoleOwner || role == state.OrgRoleAdmin
}

// callerAdministers reports whether actor is an owner or admin of org. A
// personal account's organization is administered by its owner alone.
func callerAdministers(ctx context.Context, store Store, actor state.Account, org state.Org) bool {
	if org.Personal {
		return org.PersonalOwnerAccountID != nil && *org.PersonalOwnerAccountID == actor.ID
	}
	snapshot, err := store.OrgAccessSnapshot(ctx, org.ID, actor.ID)
	return err == nil && ownerOrAdmin(snapshot.Role)
}

func resolveSubject(ctx context.Context, store Store, from state.Org, kind, name string) (string, *api.Problem) {
	if kind == api.OrgMoveKindProject {
		project, err := store.ProjectByOrgSlug(ctx, from.ID, name)
		if err != nil {
			return "", notFound(fmt.Sprintf("project %s in %s", name, from.Slug))
		}
		return project.ID, nil
	}
	app, err := store.AppBySlug(ctx, name)
	if err == nil {
		var org state.Org
		org, err = appOrg(ctx, store, app)
		if err == nil && org.ID != from.ID {
			err = state.ErrNotFound
		}
	}
	if err != nil {
		return "", notFound(fmt.Sprintf("app %s in %s", name, from.Slug))
	}
	if app.ProjectID != "" {
		return "", api.NewProblem(http.StatusConflict, api.CodeConflict, "App is in a project",
			fmt.Sprintf("%s belongs to a project; move the project instead (kind \"project\").", name)).WithDocs(docsURL)
	}
	return app.ID, nil
}

// appOrg is the organization an app is in. An app from before organizations
// carried one (org_id NULL) is in its creator's personal organization, as
// the move procedure reads it.
func appOrg(ctx context.Context, store Store, app state.App) (state.Org, error) {
	if app.OrgID == "" {
		return store.OrgByPersonalAccount(ctx, app.AccountID)
	}
	return store.OrgByID(ctx, app.OrgID)
}

// Problem maps a refused move to its answer. plan is the target's; a cron
// or alert rule refusal names the plan of the subject it counts toward. It
// offers no plan upgrade: a client would apply one to the caller's own account
// or to the organization the move starts from, and the hint says what to do.
func Problem(err error, kind, name string, target state.Org, plan api.Plan) *api.Problem {
	return refusal(err, kind, name, target, plan).WithoutPlanUpgrade()
}

func refusal(err error, kind, name string, target state.Org, plan api.Plan) *api.Problem {
	var subjectPlan *state.OrgResourceMovePlanError
	if errors.As(err, &subjectPlan) && subjectPlan.Plan != "" {
		plan = subjectPlan.Plan
	}
	var crons *state.CronQuotaError
	var rules *state.AlertRuleQuotaError
	var blocked *state.OrgResourceMoveBlockedError
	var ram *state.OrgResourceMoveRAMError
	var quota *state.QuotaError
	var databases *databaseFitError
	switch {
	case errors.As(err, &databases):
		return databases.problem
	case errors.As(err, &blocked):
		return blockedProblem(blocked, kind, name, target)
	case errors.As(err, &ram):
		return api.ErrPlanLimitRAM(ram.Limits, ram.RAMMB).
			WithHint(fmt.Sprintf("Lower %s's RAM to %d MB or less, or move it to an organization on a larger plan.", ram.AppSlug, ram.Limits.RAMMB))
	case errors.As(err, &quota):
		return quotaProblem(quota, target)
	case errors.As(err, &crons) && crons.Limit == 0:
		return api.ErrPlanCronsNotAllowed(plan).WithHint(fmt.Sprintf("Delete the crons of %s %s, or move it to an organization whose plan includes crons.", kind, name))
	case errors.As(err, &crons):
		return api.ErrPlanCronQuota(plan, string(crons.Scope), crons.Limit, crons.Observed).
			WithHint(fmt.Sprintf("%s would have %d crons there; delete some first or upgrade %s.", kind+" "+name, crons.Observed, target.Slug))
	case errors.As(err, &rules) && rules.Limit == 0:
		return api.ErrPlanAlertRulesNotAllowed(plan).WithHint(fmt.Sprintf("Delete the alert rules of %s %s, or move it to an organization whose plan includes alert rules.", kind, name))
	case errors.As(err, &rules):
		return api.ErrPlanAlertRuleQuota(plan, string(rules.Scope), rules.Limit, rules.Observed).
			WithHint(fmt.Sprintf("%s would have %d alert rules there; delete some first or upgrade %s.", kind+" "+name, rules.Observed, target.Slug))
	case errors.Is(err, state.ErrOrgResourceMoveSameOrg):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Already there",
			fmt.Sprintf("%s %s is already in %s.", kind, name, target.Slug))
	case errors.Is(err, state.ErrNotFound), errors.Is(err, state.ErrOrgResourceMoveNotAdmin):
		return notFound(fmt.Sprintf("%s %s", kind, name))
	case errors.Is(err, state.ErrOrgAppAdmissionUnavailable):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Organization cannot take apps",
			fmt.Sprintf("%s is suspended, past due or being deleted.", target.Slug))
	case errors.Is(err, state.ErrOrgResourceMoveSourceUnavailable):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Organization cannot give up apps",
			fmt.Sprintf("The organization %s %s is in is suspended, past due or being deleted, so nothing moves out of it.", kind, name)).
			WithHint("Settle the organization's billing or account hold first.").WithDocs(docsURL)
	case errors.Is(err, state.ErrOrgResourceMoveChanged):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Changed during the move",
			fmt.Sprintf("An app or database of %s %s was added or removed while it was moving; nothing moved.", kind, name)).
			WithHint("Move it again; the move checks what is there now.")
	case errors.Is(err, state.ErrConflict):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Move conflicts with how a resource is owned",
			fmt.Sprintf("%s %s cannot move to %s: a resource bound to it is owned in a way the move cannot change; nothing moved.", kind, name, target.Slug)).
			WithHint("Detach resources the apps share with other organizations, then move again; if it keeps failing, contact support.").WithDocs(docsURL)
	case errors.Is(err, state.ErrInvalidArgument):
		return api.ErrValidation(fmt.Sprintf("%s %s cannot be moved as asked.", kind, name))
	}
	return api.ErrInternal("Gregale could not move the " + kind + ".").
		WithHint("Try again in a moment; if it keeps failing, contact support.")
}

// quotaProblem answers an app quota refusal with the limit of the kind it
// hit and the plan the admission observed.
func quotaProblem(quota *state.QuotaError, target state.Org) *api.Problem {
	limits, _ := api.LimitsFor(quota.Plan)
	hint := fmt.Sprintf("%s would have %d; upgrade it or delete some there first.", target.Slug, quota.Observed)
	switch quota.Kind {
	case state.QuotaErrorKindSandboxTemplates:
		return api.ErrAgentLimit(quota.Plan, "SandboxTemplatesMax", quota.Limit, quota.Observed).WithHint(hint)
	case state.QuotaErrorKindAgentImages:
		return api.ErrAgentLimit(quota.Plan, "AgentImagesPerAccount", quota.Limit, quota.Observed).WithHint(hint)
	case state.QuotaErrorKindPreviewApps:
		limits.PreviewApps = quota.Limit
		return api.ErrPlanLimitPreviewEnvironments(limits, quota.Observed).WithHint(hint)
	default:
		return appaccess.QuotaProblem(quota, limits).WithHint(hint)
	}
}

var blockerLabels = map[string]string{
	"domain_redirect":   "custom domain redirecting between a moving and a staying app:",
	"environment_clone": "project held for an environment clone:",
	"gitops_queue":      "queue binding managed by an enforcing Git source:",
	"database_org":      "managed PostgreSQL database held by another organization",
	"shared_database":   "managed PostgreSQL database also bound to an app that is not moving",
	"database_restore":  "managed PostgreSQL database restored from, or restored into, one that is not moving",
	"database_export":   "export still running for managed PostgreSQL database",
	"restore_drill":     "running restore drill on database",
	"backup_bucket":     "backup schedule writing to a bucket that is not moving, for database",
	"cache_grant":       "cache grant between a moving and a staying app:",
	"static_egress_ip":  "static egress IP",
	"standard":          "application standard assigned by the current organization",
	"preview":           "open preview",
	"project_slug":      "project slug already used in the target",
	"namespace":         "app created by another account (a personal account holds only its own)",
}

func blockedProblem(blocked *state.OrgResourceMoveBlockedError, kind, name string, target state.Org) *api.Problem {
	items := make([]string, 0, len(blocked.Blockers))
	for _, b := range blocked.Blockers {
		label := blockerLabels[b.Kind]
		if label == "" {
			label = b.Kind
		}
		items = append(items, label+" "+b.Name)
	}
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "Move blocked",
		fmt.Sprintf("%s %s cannot move to %s yet: %s.", kind, name, target.Slug, strings.Join(items, "; "))).
		WithHint("Remove or detach each one, then move again. Databases, caches, domains, crons, queues, buckets and alert rules move with their apps.").
		WithDocs(docsURL)
}

// Notifier records and mails a committed move.
type Notifier interface {
	RecordMoveActivity(ctx context.Context, orgID, resourceType string, data map[string]any)
	OrgOwners(ctx context.Context, orgID string) []string
	MemberLabel(ctx context.Context, accountID string) string
	// MailMove mails change to exactly these accounts about orgID.
	MailMove(ctx context.Context, orgID, change string, accountIDs []string)
}

// Announce records a committed move in both organizations' activity feeds
// and mails both organizations' owners and the actor (ADR-20261129140000
// rule 7), each person once: the target's mail first, then the source's to
// the owners who did not get it.
func Announce(ctx context.Context, store Store, n Notifier, actorID, targetID string, out api.OrgMoveResponse) {
	data := map[string]any{"move_id": out.ID, "kind": out.Kind, "name": out.Name, "from_org": out.FromOrg, "to_org": out.ToOrg, "app_ids": out.AppIDs}
	change := out.Kind + " " + out.Name + " moved from " + out.FromOrg + " to " + out.ToOrg + " by " + n.MemberLabel(ctx, actorID)
	orgIDs := []string{targetID}
	if from, err := store.OrgBySlug(ctx, out.FromOrg); err == nil {
		orgIDs = append(orgIDs, from.ID)
	}
	mailed := map[string]bool{}
	for i, orgID := range orgIDs {
		n.RecordMoveActivity(ctx, orgID, out.Kind, data)
		recipients := n.OrgOwners(ctx, orgID)
		if i == 0 {
			recipients = append(recipients, actorID)
		}
		var to []string
		for _, id := range recipients {
			if id != "" && !mailed[id] {
				mailed[id] = true
				to = append(to, id)
			}
		}
		if len(to) > 0 {
			n.MailMove(ctx, orgID, change, to)
		}
	}
}

func notFound(what string) *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", what+" was not found, or you are not an owner or admin there.")
}

func notAdmin(org string) *api.Problem {
	return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Owner or admin required",
		"Moving into "+org+" needs the owner or admin role there.")
}

// planLimitDatabasesCode is the code database creation and plan
// downgrades answer when the plan does not fit the databases.
const planLimitDatabasesCode = "managed_postgres_quota_exceeded"
