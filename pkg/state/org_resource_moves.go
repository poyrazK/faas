package state

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	movesql "github.com/onebox-faas/faas/pkg/state/orgmoves/sqlc"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// OrgResourceMoveKind names what a move takes (ADR-20261129140000).
type OrgResourceMoveKind string

const (
	// OrgResourceMoveProject moves a project with every app in it.
	OrgResourceMoveProject OrgResourceMoveKind = "project"
	// OrgResourceMoveApp moves one app that is not in a project.
	OrgResourceMoveApp OrgResourceMoveKind = "app"
)

// OrgResourceMoveRequest asks to move a project or a standalone app from
// FromOrgID to ToOrgID. The caller has checked that the actor is an owner or
// admin of both. PersonalLimits are the plan limits of the target when it is
// a personal account; a shared target uses its own plan.
type OrgResourceMoveRequest struct {
	Kind           OrgResourceMoveKind
	SubjectID      string
	FromOrgID      string
	ToOrgID        string
	ActorAccountID string
	PersonalLimits api.Limits
	// DatabaseFit checks the managed PostgreSQL databases that moved
	// against the plan of the subject whose database limit they now count
	// toward: the target organization once it has adopted resource
	// ownership, otherwise each database's namespace account, as database
	// creation counts them. held is that subject's count after the move.
	// It runs inside the move's transaction, once per subject; its error
	// refuses the move. Nil skips the check.
	DatabaseFit func(plan api.Plan, held int, moving []OrgResourceMoveDatabase) error
	// DryRun runs every check and rolls the move back: the result lists
	// what would move, and a refusal is the error the move would return.
	DryRun bool
}

// OrgResourceMoveDatabase is a managed PostgreSQL database that moves with
// its apps.
type OrgResourceMoveDatabase struct {
	ID           string
	AccountID    string
	Name         string
	ServiceClass string
}

// OrgResourceMove records one committed move.
type OrgResourceMove struct {
	ID             string
	Kind           OrgResourceMoveKind
	SubjectID      string
	FromOrgID      string
	ToOrgID        string
	ActorAccountID string
	AppIDs         []string
	DatabaseIDs    []string
	CreatedAt      time.Time
	// AppSlugs and DatabaseNames name what moved, in AppIDs and DatabaseIDs
	// order. A listed move may leave them empty.
	AppSlugs      []string
	DatabaseNames []string
	// DryRun is set when nothing was committed.
	DryRun bool
	// SubjectName is the project or app slug; only a conversion sets it.
	SubjectName string
}

// OrgResourceMoveBlocker is one thing that keeps a move from happening:
// a bound resource that does not move yet, a source-organization standard
// assigned to the project or app, an open preview, a project slug the target
// already uses, or a namespace a personal target cannot hold.
type OrgResourceMoveBlocker struct {
	Kind string
	Name string
}

// OrgResourceMoveBlockedError lists every blocker of a refused move.
type OrgResourceMoveBlockedError struct {
	Blockers []OrgResourceMoveBlocker
}

func (e *OrgResourceMoveBlockedError) Error() string {
	parts := make([]string, 0, len(e.Blockers))
	for _, b := range e.Blockers {
		parts = append(parts, b.Kind+":"+b.Name)
	}
	return "state: move blocked by " + strings.Join(parts, ", ")
}

// OrgResourceMoveRAMError refuses a move whose app is larger than the
// target plan allows.
type OrgResourceMoveRAMError struct {
	AppSlug string
	RAMMB   int
	Limits  api.Limits
}

func (e *OrgResourceMoveRAMError) Error() string {
	return fmt.Sprintf("state: app %s uses %d MB; the %s plan allows %d MB", e.AppSlug, e.RAMMB, e.Limits.Plan, e.Limits.RAMMB)
}

// ErrOrgResourceMoveSameOrg refuses a move into the organization the
// project or app is already in.
var ErrOrgResourceMoveSameOrg = errors.New("state: already in that organization")

// ErrOrgResourceMoveChanged refuses a move whose project gained or lost an
// app, or whose apps gained or lost a database, while it was checked. Trying
// again checks what is there now.
var ErrOrgResourceMoveChanged = errors.New("state: the project changed during the move")

// OrgResourceMovePlanError names the plan whose cron or alert rule allowance
// a move would exceed: the target organization's once it has adopted
// resource ownership, otherwise the namespace account's.
type OrgResourceMovePlanError struct {
	Plan api.Plan
	Err  error
}

func (e *OrgResourceMovePlanError) Error() string { return e.Err.Error() }
func (e *OrgResourceMovePlanError) Unwrap() error { return e.Err }

// ErrOrgResourceMoveNotAdmin refuses a move whose actor is no longer an
// owner or admin of the source organization when the move takes its locks.
var ErrOrgResourceMoveNotAdmin = errors.New("state: not an owner or admin of the source organization")

// ErrOrgResourceMoveSourceUnavailable refuses a move out of an organization
// that is suspended, past due or being deleted: it keeps what it holds.
var ErrOrgResourceMoveSourceUnavailable = errors.New("state: the source organization is not active")

// OrgResourceMoveStore moves projects and standalone apps between
// organizations.
type OrgResourceMoveStore interface {
	MoveOrgResources(ctx context.Context, req OrgResourceMoveRequest) (OrgResourceMove, error)
	ListOrgResourceMoves(ctx context.Context, orgID string, limit int) ([]OrgResourceMove, error)
}

var (
	_ OrgResourceMoveStore = (*PgStore)(nil)
	_ OrgResourceMoveStore = (*MemStore)(nil)
)

func validateOrgResourceMove(req OrgResourceMoveRequest) error {
	if req.Kind != OrgResourceMoveProject && req.Kind != OrgResourceMoveApp {
		return ErrInvalidArgument
	}
	for _, id := range []string{req.SubjectID, req.FromOrgID, req.ToOrgID, req.ActorAccountID} {
		if _, err := uuid.Parse(id); err != nil {
			return ErrInvalidArgument
		}
	}
	if req.FromOrgID == req.ToOrgID {
		return ErrOrgResourceMoveSameOrg
	}
	return nil
}

// MoveOrgResources moves a project with its apps, or a standalone app, in one
// transaction. The target's app quota fence is taken first, as app creation
// takes it, and the counts are checked after the rows moved.
func (s *PgStore) MoveOrgResources(ctx context.Context, req OrgResourceMoveRequest) (OrgResourceMove, error) {
	if err := validateOrgResourceMove(req); err != nil {
		return OrgResourceMove{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return OrgResourceMove{}, fmt.Errorf("state: move org resources: %w", err)
	}
	defer rollbackOrgAccess(ctx, tx)
	move, err := moveOrgResourcesTx(ctx, tx, req)
	if err != nil {
		return OrgResourceMove{}, err
	}
	if req.DryRun {
		// The deferred rollback undoes every write the checks made; no move
		// was recorded, so it has no id or time.
		move.DryRun, move.ID, move.CreatedAt = true, "", time.Time{}
		return move, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return OrgResourceMove{}, fmt.Errorf("state: commit org resource move: %w", mapOrgResourceMoveErr(err))
	}
	return move, nil
}

func moveOrgResourcesTx(ctx context.Context, tx pgx.Tx, req OrgResourceMoveRequest) (OrgResourceMove, error) {
	q := movesql.New()
	rows, err := q.MoveSubject(ctx, tx, movesql.MoveSubjectParams{Kind: string(req.Kind), SubjectID: mustPgUUID(req.SubjectID)})
	if err != nil {
		return OrgResourceMove{}, fmt.Errorf("state: read move subject: %w", err)
	}
	namespace, projectID := "", ""
	if req.Kind == OrgResourceMoveProject {
		p, err := q.MoveProject(ctx, tx, mustPgUUID(req.SubjectID))
		if errors.Is(err, pgx.ErrNoRows) {
			return OrgResourceMove{}, ErrNotFound
		}
		if err != nil {
			return OrgResourceMove{}, fmt.Errorf("state: read move project: %w", err)
		}
		if pgUUIDString(p.OrgID) != req.FromOrgID {
			return OrgResourceMove{}, ErrNotFound
		}
		namespace, projectID = pgUUIDString(p.AccountID), req.SubjectID
	} else if len(rows) == 0 {
		return OrgResourceMove{}, ErrNotFound
	} else {
		namespace = pgUUIDString(rows[0].AccountID)
	}
	// A deleted app moves with its project but blocks nothing.
	if err := checkOrgResourceMoveBlockersTx(ctx, tx, req, projectID, liveOrgResourceMoveRows(rows)); err != nil {
		return OrgResourceMove{}, err
	}
	databases, err := readOrgResourceMoveDatabasesTx(ctx, tx, req, rows)
	if err != nil {
		return OrgResourceMove{}, err
	}
	subjects, err := lockOrgResourceMoveSubjectsTx(ctx, tx, req, namespace, rows, databases)
	if err != nil {
		return OrgResourceMove{}, err
	}
	// The target's quota fence before any project or app row lock: app
	// creation takes the fence first and then locks the project.
	probe := App{OrgID: req.ToOrgID, AccountID: namespace}
	limits, personal, err := resolveAppQuotaTx(ctx, tx, &probe, req.PersonalLimits)
	if err != nil {
		return OrgResourceMove{}, err
	}
	moveID := uuid.NewString()
	_, err = q.ApplyMove(ctx, tx, movesql.ApplyMoveParams{
		MoveID: mustPgUUID(moveID), Kind: string(req.Kind), SubjectID: mustPgUUID(req.SubjectID),
		FromOrgID: mustPgUUID(req.FromOrgID), ToOrgID: mustPgUUID(req.ToOrgID), ActorAccountID: mustPgUUID(req.ActorAccountID),
	})
	if err != nil {
		return OrgResourceMove{}, mapOrgResourceMoveErr(err)
	}
	if err := checkOrgResourceMoveUnchangedTx(ctx, tx, moveID, rows, databases); err != nil {
		return OrgResourceMove{}, err
	}
	// The procedure holds the app rows now: read them again so the fit
	// sees any RAM or status change committed before the lock.
	rows, err = q.MoveSubject(ctx, tx, movesql.MoveSubjectParams{Kind: string(req.Kind), SubjectID: mustPgUUID(req.SubjectID)})
	if err != nil {
		return OrgResourceMove{}, fmt.Errorf("state: reread moved apps: %w", err)
	}
	apps := make([]App, 0, len(rows))
	for _, row := range rows {
		apps = append(apps, orgResourceMoveApp(row, req.ToOrgID))
	}
	if err := checkOrgResourceMoveFit(apps, limits, func(app App, kind QuotaErrorKind, limit int) error {
		observed, err := countAppQuotaTx(ctx, tx, app, personal, kind)
		if err != nil {
			return err
		}
		if observed > limit {
			return &QuotaError{Kind: kind, Plan: limits.Plan, Limit: limit, Observed: observed}
		}
		return nil
	}); err != nil {
		return OrgResourceMove{}, err
	}
	live := liveOrgResourceMoveRows(rows)
	liveIDs := make([]pgtype.UUID, 0, len(live))
	for _, row := range live {
		liveIDs = append(liveIDs, row.ID)
	}
	if err := checkOrgResourceMoveSchedulesTx(ctx, tx, req.ToOrgID, subjects, liveIDs); err != nil {
		return OrgResourceMove{}, err
	}
	if err := checkOrgResourceMoveDatabaseFitTx(ctx, tx, req, subjects, databases); err != nil {
		return OrgResourceMove{}, err
	}
	databaseIDs, databaseNames := make([]string, 0, len(databases)), make([]string, 0, len(databases))
	for _, d := range databases {
		databaseIDs, databaseNames = append(databaseIDs, d.ID), append(databaseNames, d.Name)
	}
	ids, appSlugs := make([]string, 0, len(live)), make([]string, 0, len(live))
	for _, row := range live {
		ids = append(ids, pgUUIDString(row.ID))
		appSlugs = append(appSlugs, row.Slug)
	}
	return OrgResourceMove{
		ID: moveID, Kind: req.Kind, SubjectID: req.SubjectID, FromOrgID: req.FromOrgID, ToOrgID: req.ToOrgID,
		ActorAccountID: req.ActorAccountID, AppIDs: ids, DatabaseIDs: databaseIDs, CreatedAt: time.Now().UTC(),
		AppSlugs: appSlugs, DatabaseNames: databaseNames,
	}, nil
}

// liveOrgResourceMoveRows leaves out deleted apps: they move with their
// project but block nothing and are not listed.
func liveOrgResourceMoveRows(rows []movesql.MoveSubjectRow) []movesql.MoveSubjectRow {
	out := make([]movesql.MoveSubjectRow, 0, len(rows))
	for _, row := range rows {
		if AppStatus(row.Status) != AppDeleted {
			out = append(out, row)
		}
	}
	return out
}

// orgResourceMoveSubjects are the billing subjects a move's apps and
// databases join in the target.
type orgResourceMoveSubjects struct {
	// adopted is set when the target organization is its apps' billing
	// subject; otherwise each namespace account is.
	adopted bool
	// changes is set when the move changes a billing subject: the source or
	// the target has adopted resource ownership. Otherwise every cron, alert
	// rule and database keeps counting toward the namespace account it
	// counted toward, on the same plan.
	changes bool
	// billing are the subjects whose cron and alert rule allowances the
	// moved apps join.
	billing []string
	// plans holds each subject's plan: the target organization's when
	// adopted, otherwise every locked namespace account's.
	plans map[string]api.Plan
}

// subject is the billing subject an app or database of namespace counts
// toward after the move.
func (s orgResourceMoveSubjects) subject(toOrgID, namespace string) string {
	if s.adopted {
		return toOrgID
	}
	return namespace
}

// limits are subject's plan limits; an unknown plan allows nothing.
func (s orgResourceMoveSubjects) limits(subject string) api.Limits {
	plan := s.plans[subject]
	limits, ok := api.LimitsFor(plan)
	if !ok {
		return api.Limits{Plan: plan}
	}
	return limits
}

// lockOrgResourceMoveSubjectsTx takes the locks cron and alert rule admission
// take, in their order: the moving apps' and databases' namespaces, then both
// organizations in id order (two moves in opposite directions queue rather
// than deadlock), then each namespace's account when the target has not
// adopted billing. With the source locked it checks again that the actor
// administers it: the request checked before the transaction, and the
// request's membership fence covers only the target.
func lockOrgResourceMoveSubjectsTx(ctx context.Context, tx pgx.Tx, req OrgResourceMoveRequest, namespace string, rows []movesql.MoveSubjectRow, databases []OrgResourceMoveDatabase) (orgResourceMoveSubjects, error) {
	q := movesql.New()
	fromOrgID, toOrgID := req.FromOrgID, req.ToOrgID
	appSubjects := map[string]bool{namespace: true}
	for _, row := range rows {
		appSubjects[pgUUIDString(row.AccountID)] = true
	}
	seen := map[string]bool{}
	for id := range appSubjects {
		seen[id] = true
	}
	for _, d := range databases {
		seen[d.AccountID] = true
	}
	order := make([]string, 0, len(seen))
	for id := range seen {
		order = append(order, id)
	}
	sort.Strings(order)
	ids := make([]pgtype.UUID, 0, len(order))
	for _, id := range order {
		ids = append(ids, mustPgUUID(id))
	}
	if _, err := q.LockMoveNamespaces(ctx, tx, ids); err != nil {
		return orgResourceMoveSubjects{}, fmt.Errorf("state: lock moving namespaces: %w", err)
	}
	orgs, err := q.LockMoveOrgs(ctx, tx, []pgtype.UUID{mustPgUUID(fromOrgID), mustPgUUID(toOrgID)})
	if err != nil {
		return orgResourceMoveSubjects{}, fmt.Errorf("state: lock move organizations: %w", err)
	}
	var target, source *movesql.LockMoveOrgsRow
	for i := range orgs {
		switch pgUUIDString(orgs[i].ID) {
		case toOrgID:
			target = &orgs[i]
		case fromOrgID:
			source = &orgs[i]
		}
	}
	if target == nil || source == nil {
		return orgResourceMoveSubjects{}, ErrNotFound
	}
	if err := checkOrgResourceMoveActorTx(ctx, tx, req.ActorAccountID, fromOrgID, source); err != nil {
		return orgResourceMoveSubjects{}, err
	}
	if err := checkOrgResourceMoveActorTx(ctx, tx, req.ActorAccountID, toOrgID, target); err != nil {
		return orgResourceMoveSubjects{}, err
	}
	out := orgResourceMoveSubjects{adopted: target.Adopted, changes: target.Adopted || source.Adopted}
	if target.Adopted {
		out.billing, out.plans = []string{toOrgID}, map[string]api.Plan{toOrgID: api.Plan(target.Plan)}
		return out, nil
	}
	out.plans = make(map[string]api.Plan, len(order))
	for _, id := range order {
		plan, err := q.LockMoveAccount(ctx, tx, mustPgUUID(id))
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return orgResourceMoveSubjects{}, fmt.Errorf("state: lock namespace account: %w", err)
		}
		out.plans[id] = api.Plan(plan)
		if appSubjects[id] {
			out.billing = append(out.billing, id)
		}
	}
	return out, nil
}

// checkOrgResourceMoveActorTx refuses a move whose actor does not
// administer the locked organization, the source and the target alike: the
// owner of a personal organization, or a live owner or admin member, whose
// membership row stays locked to commit. The target is checked here too, not
// only by the handler, so no request shape can move into an organization the
// actor merely belongs to (org review 2026-12-19).
func checkOrgResourceMoveActorTx(ctx context.Context, tx pgx.Tx, actorID, orgID string, org *movesql.LockMoveOrgsRow) error {
	if org.PersonalOrg {
		if pgUUIDString(org.PersonalOwnerAccountID) != actorID {
			return ErrOrgResourceMoveNotAdmin
		}
		return nil
	}
	role, err := movesql.New().LockMoveActorRole(ctx, tx, movesql.LockMoveActorRoleParams{
		OrgID: mustPgUUID(orgID), AccountID: mustPgUUID(actorID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrOrgResourceMoveNotAdmin
	}
	if err != nil {
		return fmt.Errorf("state: lock actor membership: %w", err)
	}
	if OrgRole(role) != OrgRoleOwner && OrgRole(role) != OrgRoleAdmin {
		return ErrOrgResourceMoveNotAdmin
	}
	return nil
}

// checkOrgResourceMoveSchedulesTx refuses a move whose crons or alert rules
// do not fit their billing subject's plan once moved: per app, and per
// subject. It runs after the rows moved, so the subject counts include them.
// A move that changes no billing subject changes no count, so it passes.
func checkOrgResourceMoveSchedulesTx(ctx context.Context, tx pgx.Tx, toOrgID string, subjects orgResourceMoveSubjects, apps []pgtype.UUID) error {
	if !subjects.changes {
		return nil
	}
	q := movesql.New()
	refuse := func(subject string, err error) error {
		return &OrgResourceMovePlanError{Plan: subjects.limits(subject).Plan, Err: err}
	}
	crons, err := q.MovedAppCrons(ctx, tx, apps)
	if err != nil {
		return fmt.Errorf("state: count moving crons: %w", err)
	}
	if len(crons) > 0 {
		for _, c := range crons {
			subject := subjects.subject(toOrgID, pgUUIDString(c.AccountID))
			if limit := subjects.limits(subject).CronLimitPerApp; int(c.Crons) > limit {
				return refuse(subject, &CronQuotaError{Scope: CronQuotaScopeApp, Limit: limit, Observed: int(c.Crons)})
			}
		}
		schedules, err := q.MovedAppCronSchedules(ctx, tx, apps)
		if err != nil {
			return fmt.Errorf("state: read moving cron schedules: %w", err)
		}
		for _, c := range schedules {
			subject := subjects.subject(toOrgID, pgUUIDString(c.AccountID))
			if err := CheckCronFrequency(subjects.limits(subject), c.Schedule); err != nil {
				return refuse(subject, err)
			}
		}
		for _, subject := range subjects.billing {
			n, err := countQuotaSubjectCronsTx(ctx, tx, subject)
			if err != nil {
				return err
			}
			if limit := subjects.limits(subject).CronLimitPerAccount; n > limit {
				return refuse(subject, &CronQuotaError{Scope: CronQuotaScopeAccount, Limit: limit, Observed: n})
			}
		}
	}
	rules, err := q.MovedAppAlertRules(ctx, tx, apps)
	if err != nil {
		return fmt.Errorf("state: count moving alert rules: %w", err)
	}
	if len(rules) == 0 {
		return nil
	}
	for _, r := range rules {
		subject := subjects.subject(toOrgID, pgUUIDString(r.AccountID))
		if limit := subjects.limits(subject).AlertRuleLimitPerApp; int(r.Rules) > limit {
			return refuse(subject, &AlertRuleQuotaError{Scope: AlertRuleQuotaScopeApp, Limit: limit, Observed: int(r.Rules)})
		}
	}
	for _, subject := range subjects.billing {
		n, err := q.SubjectAlertRules(ctx, tx, mustPgUUID(subject))
		if err != nil {
			return fmt.Errorf("state: count alert rules of %s: %w", subject, err)
		}
		if limit := subjects.limits(subject).AlertRuleLimitPerAccount; int(n) > limit {
			return refuse(subject, &AlertRuleQuotaError{Scope: AlertRuleQuotaScopeAccount, Limit: limit, Observed: int(n)})
		}
	}
	return nil
}

// readOrgResourceMoveDatabasesTx reads the managed PostgreSQL databases
// that would move with these apps: the source organization's databases bound
// to them.
func readOrgResourceMoveDatabasesTx(ctx context.Context, tx pgx.Tx, req OrgResourceMoveRequest, rows []movesql.MoveSubjectRow) ([]OrgResourceMoveDatabase, error) {
	appIDs := make([]pgtype.UUID, 0, len(rows))
	for _, row := range rows {
		appIDs = append(appIDs, row.ID)
	}
	found, err := movesql.New().MovingDatabases(ctx, tx, movesql.MovingDatabasesParams{AppIds: appIDs, FromOrgID: mustPgUUID(req.FromOrgID)})
	if err != nil {
		return nil, fmt.Errorf("state: read moving databases: %w", err)
	}
	out := make([]OrgResourceMoveDatabase, 0, len(found))
	for _, d := range found {
		out = append(out, OrgResourceMoveDatabase{ID: pgUUIDString(d.ID), AccountID: pgUUIDString(d.AccountID), Name: d.Name, ServiceClass: d.ServiceClass})
	}
	return out, nil
}

// checkOrgResourceMoveUnchangedTx refuses a move whose apps or databases are
// not the ones checked: an app joined or left the project, or a binding
// changed, between the read and the move's row locks.
func checkOrgResourceMoveUnchangedTx(ctx context.Context, tx pgx.Tx, moveID string, rows []movesql.MoveSubjectRow, databases []OrgResourceMoveDatabase) error {
	record, err := movesql.New().MoveRecord(ctx, tx, mustPgUUID(moveID))
	if err != nil {
		return fmt.Errorf("state: read recorded move: %w", err)
	}
	checkedApps := make([]string, 0, len(rows))
	for _, row := range rows {
		checkedApps = append(checkedApps, pgUUIDString(row.ID))
	}
	checkedDatabases := make([]string, 0, len(databases))
	for _, d := range databases {
		checkedDatabases = append(checkedDatabases, d.ID)
	}
	if !sameOrgResourceMoveIDs(checkedApps, record.AppIds) || !sameOrgResourceMoveIDs(checkedDatabases, record.DatabaseIds) {
		return ErrOrgResourceMoveChanged
	}
	return nil
}

func sameOrgResourceMoveIDs(checked []string, recorded []pgtype.UUID) bool {
	if len(checked) != len(recorded) {
		return false
	}
	want := make(map[string]bool, len(checked))
	for _, id := range checked {
		want[id] = true
	}
	for _, id := range recorded {
		if !want[pgUUIDString(id)] {
			return false
		}
	}
	return true
}

// checkOrgResourceMoveDatabaseFitTx runs req.DatabaseFit once per subject
// whose database limit the moved databases now count toward, with that
// subject's count after the move.
func checkOrgResourceMoveDatabaseFitTx(ctx context.Context, tx pgx.Tx, req OrgResourceMoveRequest, subjects orgResourceMoveSubjects, databases []OrgResourceMoveDatabase) error {
	// A move that changes no billing subject leaves every count and plan as
	// it was: a namespace already over its limit can still move.
	if req.DatabaseFit == nil || len(databases) == 0 || !subjects.changes {
		return nil
	}
	groups := map[string][]OrgResourceMoveDatabase{}
	for _, d := range databases {
		subject := subjects.subject(req.ToOrgID, d.AccountID)
		groups[subject] = append(groups[subject], d)
	}
	order := make([]string, 0, len(groups))
	for subject := range groups {
		order = append(order, subject)
	}
	sort.Strings(order)
	q := sqlc.New()
	for _, subject := range order {
		var held int64
		var err error
		if subjects.adopted {
			held, err = q.CountManagedPostgresOrgDatabases(ctx, tx, mustPgUUID(subject))
		} else {
			held, err = q.CountManagedPostgresLifecycleDatabases(ctx, tx, mustPgUUID(subject))
		}
		if err != nil {
			return fmt.Errorf("state: count databases of %s: %w", subject, err)
		}
		if err := req.DatabaseFit(subjects.plans[subject], int(held), groups[subject]); err != nil {
			return err
		}
	}
	return nil
}

func checkOrgResourceMoveBlockersTx(ctx context.Context, tx pgx.Tx, req OrgResourceMoveRequest, projectID string, rows []movesql.MoveSubjectRow) error {
	params := movesql.MoveBlockersParams{FromOrgID: mustPgUUID(req.FromOrgID), ToOrgID: mustPgUUID(req.ToOrgID)}
	if projectID != "" {
		params.ProjectID = mustPgUUID(projectID)
	}
	for _, row := range rows {
		params.AppIds = append(params.AppIds, row.ID)
	}
	if params.AppIds == nil {
		params.AppIds = []pgtype.UUID{}
	}
	found, err := movesql.New().MoveBlockers(ctx, tx, params)
	if err != nil {
		return fmt.Errorf("state: read move blockers: %w", err)
	}
	if len(found) == 0 {
		return nil
	}
	blocked := &OrgResourceMoveBlockedError{}
	for _, b := range found {
		blocked.Blockers = append(blocked.Blockers, OrgResourceMoveBlocker{Kind: b.Kind, Name: b.Name})
	}
	return blocked
}

func orgResourceMoveApp(row movesql.MoveSubjectRow, orgID string) App {
	return App{
		ID: pgUUIDString(row.ID), AccountID: pgUUIDString(row.AccountID), OrgID: orgID, Slug: row.Slug,
		RAMMB: int(row.RamMb), Status: AppStatus(row.Status), PreviewOfSlug: row.PreviewOfSlug.String,
		PreviewPrNumber: int(row.PreviewPrNumber.Int32), PreviewPrState: row.PreviewPrState.String,
		SandboxTemplate: row.SandboxTemplate,
	}
}

// checkOrgResourceMoveFit refuses a move whose live apps do not fit the
// target plan once they are counted there: an app larger than the plan's RAM,
// or more apps of one kind than it allows. count reports the target's count
// of one kind, which already includes the moved apps.
func checkOrgResourceMoveFit(apps []App, limits api.Limits, count func(App, QuotaErrorKind, int) error) error {
	kinds := map[QuotaErrorKind]App{}
	for _, app := range apps {
		if app.Status != AppActive && app.Status != AppEvictedCold {
			continue
		}
		if limits.RAMMB > 0 && app.RAMMB > limits.RAMMB {
			return &OrgResourceMoveRAMError{AppSlug: app.Slug, RAMMB: app.RAMMB, Limits: limits}
		}
		if _, kind := appQuotaLimit(app, limits); kinds[kind].ID == "" {
			kinds[kind] = app
		}
	}
	order := make([]string, 0, len(kinds))
	for kind := range kinds {
		order = append(order, string(kind))
	}
	sort.Strings(order)
	for _, kind := range order {
		app := kinds[QuotaErrorKind(kind)]
		limit, k := appQuotaLimit(app, limits)
		if err := count(app, k, limit); err != nil {
			return err
		}
	}
	return nil
}

func mapOrgResourceMoveErr(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	switch pgErr.ConstraintName {
	case "org_resource_move_subject":
		return ErrNotFound
	case "org_resource_move_same_org":
		return ErrOrgResourceMoveSameOrg
	case "org_resource_move_source_unavailable":
		return ErrOrgResourceMoveSourceUnavailable
	case "org_resource_move_blocked":
		blocked := &OrgResourceMoveBlockedError{}
		for _, part := range strings.Split(pgErr.Detail, "\x1f") {
			kind, name, _ := strings.Cut(part, ":")
			blocked.Blockers = append(blocked.Blockers, OrgResourceMoveBlocker{Kind: kind, Name: name})
		}
		return blocked
	}
	// A deadlock or serialization failure is a concurrent change: trying
	// again sees what is there now.
	if pgErr.Code == "40P01" || pgErr.Code == "40001" {
		return ErrOrgResourceMoveChanged
	}
	if mapped := mapErr(err); !errors.Is(mapped, err) {
		return mapped
	}
	// An ownership trigger refused a row the move rewrote: what is bound
	// to the apps does not fit the move, so it conflicts rather than fails.
	if pgErr.Code == "23514" || pgErr.Code == "23503" {
		return fmt.Errorf("%w: %s", ErrConflict, pgErr.Message)
	}
	return err
}

// ListOrgResourceMoves lists moves into or out of an organization, newest
// first.
func (s *PgStore) ListOrgResourceMoves(ctx context.Context, orgID string, limit int) ([]OrgResourceMove, error) {
	if _, err := uuid.Parse(orgID); err != nil || limit <= 0 {
		return nil, ErrInvalidArgument
	}
	rows, err := movesql.New().ListMoves(ctx, s.pool, movesql.ListMovesParams{
		OrgID: mustPgUUID(orgID), RowLimit: int32(min(limit, 1000)), // #nosec G115 -- bounded by min
	})
	if err != nil {
		return nil, fmt.Errorf("state: list org resource moves: %w", err)
	}
	out := make([]OrgResourceMove, 0, len(rows))
	for _, row := range rows {
		ids := make([]string, 0, len(row.AppIds))
		for _, id := range row.AppIds {
			ids = append(ids, pgUUIDString(id))
		}
		databases := make([]string, 0, len(row.DatabaseIds))
		for _, id := range row.DatabaseIds {
			databases = append(databases, pgUUIDString(id))
		}
		out = append(out, OrgResourceMove{
			ID: pgUUIDString(row.ID), Kind: OrgResourceMoveKind(row.Kind), SubjectID: pgUUIDString(row.SubjectID),
			FromOrgID: pgUUIDString(row.FromOrgID), ToOrgID: pgUUIDString(row.ToOrgID),
			ActorAccountID: pgUUIDString(row.ActorAccountID), AppIDs: ids, DatabaseIDs: databases, CreatedAt: row.CreatedAt.Time,
		})
	}
	return out, nil
}
