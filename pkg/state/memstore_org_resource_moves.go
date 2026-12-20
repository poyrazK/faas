package state

import (
	"context"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// MoveOrgResources mirrors PgStore.MoveOrgResources over the resources the
// MemStore models. Managed databases, caches, environment clone holds and
// GitOps sources live outside it, so their blockers are PostgreSQL-only.
func (m *MemStore) MoveOrgResources(ctx context.Context, req OrgResourceMoveRequest) (OrgResourceMove, error) {
	if err := validateOrgResourceMove(req); err != nil {
		return OrgResourceMove{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return OrgResourceMove{}, err
	}
	return m.moveOrgResourcesLocked(req)
}

// moveOrgResourcesLocked is MoveOrgResources with m.mu held and the caller's
// access checked; a conversion runs several in a row.
func (m *MemStore) moveOrgResourcesLocked(req OrgResourceMoveRequest) (OrgResourceMove, error) {
	var project *Project
	var moving []App
	namespace := ""
	if req.Kind == OrgResourceMoveProject {
		p, ok := m.projects[req.SubjectID]
		if !ok || p.OrgID != req.FromOrgID {
			return OrgResourceMove{}, ErrNotFound
		}
		project, namespace = &p, p.AccountID
		for _, app := range m.apps {
			if app.ProjectID == p.ID {
				moving = append(moving, app)
			}
		}
	} else {
		app, ok := m.apps[req.SubjectID]
		if ok {
			m.ensureAppOrgLocked(&app)
		}
		if !ok || app.ProjectID != "" || app.Status == AppDeleted || app.OrgID != req.FromOrgID {
			return OrgResourceMove{}, ErrNotFound
		}
		moving, namespace = []App{app}, app.AccountID
	}
	sort.Slice(moving, func(i, j int) bool { return moving[i].ID < moving[j].ID })
	// A deleted app moves with its project but blocks nothing and is not
	// listed.
	live := make([]App, 0, len(moving))
	for _, app := range moving {
		if app.Status != AppDeleted {
			live = append(live, app)
		}
	}
	if blockers := m.orgResourceMoveBlockersLocked(req, project, live); len(blockers) > 0 {
		return OrgResourceMove{}, &OrgResourceMoveBlockedError{Blockers: blockers}
	}
	if !m.orgResourceMoveSourceActiveLocked(req.FromOrgID) {
		return OrgResourceMove{}, ErrOrgResourceMoveSourceUnavailable
	}
	if !m.orgResourceMoveActorAdministersLocked(req) {
		return OrgResourceMove{}, ErrOrgResourceMoveNotAdmin
	}
	probe := App{OrgID: req.ToOrgID, AccountID: namespace}
	limits, personal, err := m.resolveAppQuotaLocked(&probe, req.PersonalLimits)
	if err != nil {
		return OrgResourceMove{}, err
	}
	proposed := make(map[string]App, len(m.apps))
	for id, app := range m.apps {
		proposed[id] = app
	}
	moved := make([]App, 0, len(moving))
	for _, app := range moving {
		app.OrgID = req.ToOrgID
		proposed[app.ID] = app
		moved = append(moved, app)
	}
	if err := checkOrgResourceMoveFit(moved, limits, func(app App, kind QuotaErrorKind, limit int) error {
		if observed := countAppQuotaIn(app, personal, kind, proposed); observed > limit {
			return &QuotaError{Kind: kind, Plan: limits.Plan, Limit: limit, Observed: observed}
		}
		return nil
	}); err != nil {
		return OrgResourceMove{}, err
	}
	ids, slugs := make([]string, 0, len(moved)), make([]string, 0, len(moved))
	movedIDs := make([]string, 0, len(moved))
	for _, app := range moved {
		m.apps[app.ID] = app
		movedIDs = append(movedIDs, app.ID)
		if app.Status != AppDeleted {
			ids = append(ids, app.ID)
			slugs = append(slugs, app.Slug)
		}
	}
	err = m.checkOrgResourceMoveSchedulesLocked(req, ids)
	if err != nil || req.DryRun {
		for _, app := range moving {
			m.apps[app.ID] = app
		}
	}
	if err != nil {
		return OrgResourceMove{}, err
	}
	move := OrgResourceMove{
		Kind: req.Kind, SubjectID: req.SubjectID, FromOrgID: req.FromOrgID,
		ToOrgID: req.ToOrgID, ActorAccountID: req.ActorAccountID, AppIDs: ids,
		AppSlugs: slugs, DatabaseIDs: []string{}, DatabaseNames: []string{}, DryRun: req.DryRun,
	}
	if req.DryRun {
		return move, nil
	}
	move.ID, move.CreatedAt = uuid.NewString(), time.Now().UTC()
	if project != nil {
		project.OrgID = req.ToOrgID
		m.projects[project.ID] = *project
	}
	for id, b := range m.objectBuckets {
		if slices.Contains(movedIDs, b.AppID) {
			b.OrgID = req.ToOrgID
			m.objectBuckets[id] = b
		}
	}
	for id, q := range m.queueBindings {
		if slices.Contains(movedIDs, q.AppID) {
			q.OrgID = req.ToOrgID
			m.queueBindings[id] = q
		}
	}
	for id, freeze := range m.releaseFreezes {
		if freeze.OrgID != "" && slices.Contains(movedIDs, freeze.AppID) {
			freeze.OrgID = req.ToOrgID
			m.releaseFreezes[id] = freeze
		}
	}
	m.orgResourceMoves = append(m.orgResourceMoves, move)
	return move, nil
}

// orgResourceMoveSourceActiveLocked mirrors org_resource_move_apply's source
// check: a suspended, past-due or closing organization, or a personal one
// whose owner's account is not active, keeps what it holds.
func (m *MemStore) orgResourceMoveSourceActiveLocked(orgID string) bool {
	from, ok := m.orgs[orgID]
	if !ok || from.DeletedPending || from.Status != OrgStatusActive {
		return false
	}
	if !from.Personal {
		return true
	}
	if from.PersonalOwnerAccountID == nil {
		return false
	}
	owner, ok := m.accounts[*from.PersonalOwnerAccountID]
	return ok && owner.Status == AccountActive
}

// orgResourceMoveActorAdministersLocked mirrors checkOrgResourceMoveActorTx:
// the actor administers both the source and the target.
func (m *MemStore) orgResourceMoveActorAdministersLocked(req OrgResourceMoveRequest) bool {
	return m.orgResourceMoveActorAdministersOrgLocked(req.ActorAccountID, req.FromOrgID) &&
		m.orgResourceMoveActorAdministersOrgLocked(req.ActorAccountID, req.ToOrgID)
}

func (m *MemStore) orgResourceMoveActorAdministersOrgLocked(actorID, orgID string) bool {
	org := m.orgs[orgID]
	if org.Personal {
		return org.PersonalOwnerAccountID != nil && *org.PersonalOwnerAccountID == actorID
	}
	for _, mem := range m.memberships {
		if mem.OrgID == orgID && mem.AccountID == actorID && mem.RemovedAt == nil {
			return mem.Role == OrgRoleOwner || mem.Role == OrgRoleAdmin
		}
	}
	return false
}

// orgResourceMoveBlockersLocked mirrors org_resource_move_blockers.
func (m *MemStore) orgResourceMoveBlockersLocked(req OrgResourceMoveRequest, project *Project, moving []App) []OrgResourceMoveBlocker {
	var out []OrgResourceMoveBlocker
	add := func(kind, name string) { out = append(out, OrgResourceMoveBlocker{Kind: kind, Name: name}) }
	ids := make(map[string]App, len(moving))
	for _, app := range moving {
		ids[app.ID] = app
	}
	has := func(id string) bool { _, ok := ids[id]; return ok }
	for _, d := range m.domains {
		if d.RedirectAppID != "" && has(d.AppID) != has(d.RedirectAppID) {
			add("domain_redirect", d.Domain)
		}
	}
	for _, app := range moving {
		if app.StaticEgressIP != nil {
			add("static_egress_ip", app.Slug)
		}
		if IsPRPreviewApp(app) && (app.Status == AppActive || app.Status == AppEvictedCold) &&
			(app.PreviewPrState == "" || app.PreviewPrState == PreviewPrStateOpen) {
			add("preview", app.Slug)
		}
	}
	for _, s := range m.applicationStandardAssignments {
		if s.Active && s.OrgID == req.FromOrgID &&
			(s.Scope == "project" && project != nil && s.ScopeID == project.ID || s.Scope == "application" && has(s.ScopeID)) {
			add("standard", s.StandardID)
		}
	}
	if project == nil {
		for _, parent := range moving {
			for _, p := range m.apps {
				if p.PreviewOfSlug == parent.Slug && p.AccountID == parent.AccountID && p.ProjectID == "" && p.Status != AppDeleted {
					add("preview", p.Slug)
				}
			}
		}
	} else {
		for _, other := range m.projects {
			if other.OrgID == req.ToOrgID && other.Slug == project.Slug && other.ID != project.ID {
				add("project_slug", project.Slug)
			}
		}
	}
	if target, ok := m.orgs[req.ToOrgID]; ok && target.Personal {
		namespaces := map[string]struct{}{}
		if project != nil {
			namespaces[project.AccountID] = struct{}{}
		}
		for _, app := range moving {
			namespaces[app.AccountID] = struct{}{}
		}
		for ns := range namespaces {
			if target.PersonalOwnerAccountID == nil || *target.PersonalOwnerAccountID != ns {
				add("namespace", ns)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// ListOrgResourceMoves mirrors PgStore.ListOrgResourceMoves.
func (m *MemStore) ListOrgResourceMoves(_ context.Context, orgID string, limit int) ([]OrgResourceMove, error) {
	if _, err := uuid.Parse(orgID); err != nil || limit <= 0 {
		return nil, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []OrgResourceMove
	for i := len(m.orgResourceMoves) - 1; i >= 0 && len(out) < limit; i-- {
		if move := m.orgResourceMoves[i]; move.FromOrgID == orgID || move.ToOrgID == orgID {
			out = append(out, move)
		}
	}
	return out, nil
}

// orgResourceMoveSubjectLimitsLocked is a billing subject's plan limits: an
// organization's plan, else the namespace account's. An unknown plan allows
// nothing.
func (m *MemStore) orgResourceMoveSubjectLimitsLocked(subject string) api.Limits {
	plan := m.accounts[subject].Plan
	if org, ok := m.orgs[subject]; ok {
		plan = org.Plan
	}
	limits, ok := api.LimitsFor(plan)
	if !ok {
		return api.Limits{Plan: plan}
	}
	return limits
}

// checkOrgResourceMoveSchedulesLocked mirrors checkOrgResourceMoveSchedulesTx
// over the apps already moved to the target.
func (m *MemStore) checkOrgResourceMoveSchedulesLocked(req OrgResourceMoveRequest, ids []string) error {
	adopted := func(orgID string) bool {
		org, ok := m.orgs[orgID]
		return ok && !org.Personal && org.ResourceOwnershipEnabled
	}
	if !adopted(req.FromOrgID) && !adopted(req.ToOrgID) {
		return nil
	}
	crons, rules := map[string]int{}, map[string]int{}
	var schedules []Cron
	for _, c := range m.crons {
		if slices.Contains(ids, c.AppID) {
			crons[c.AppID]++
			schedules = append(schedules, c)
		}
	}
	for _, r := range m.alertRules {
		if r.AppID != "" && slices.Contains(ids, r.AppID) {
			rules[r.AppID]++
		}
	}
	subjectOf := func(appID string) string {
		app := m.apps[appID]
		return m.billingSubjectLocked(app.AccountID, app.OrgID)
	}
	subjects := map[string]bool{}
	for _, id := range ids {
		subjects[subjectOf(id)] = true
	}
	refuse := func(subject string, err error) error {
		return &OrgResourceMovePlanError{Plan: m.orgResourceMoveSubjectLimitsLocked(subject).Plan, Err: err}
	}
	if len(crons) > 0 {
		for appID, n := range crons {
			subject := subjectOf(appID)
			if limit := m.orgResourceMoveSubjectLimitsLocked(subject).CronLimitPerApp; n > limit {
				return refuse(subject, &CronQuotaError{Scope: CronQuotaScopeApp, Limit: limit, Observed: n})
			}
		}
		for _, c := range schedules {
			subject := subjectOf(c.AppID)
			if err := CheckCronFrequency(m.orgResourceMoveSubjectLimitsLocked(subject), c.Schedule); err != nil {
				return refuse(subject, err)
			}
		}
		for subject := range subjects {
			if n, limit := m.quotaSubjectCronsLocked(subject), m.orgResourceMoveSubjectLimitsLocked(subject).CronLimitPerAccount; n > limit {
				return refuse(subject, &CronQuotaError{Scope: CronQuotaScopeAccount, Limit: limit, Observed: n})
			}
		}
	}
	if len(rules) == 0 {
		return nil
	}
	for appID, n := range rules {
		subject := subjectOf(appID)
		if limit := m.orgResourceMoveSubjectLimitsLocked(subject).AlertRuleLimitPerApp; n > limit {
			return refuse(subject, &AlertRuleQuotaError{Scope: AlertRuleQuotaScopeApp, Limit: limit, Observed: n})
		}
	}
	for subject := range subjects {
		n := 0
		for _, r := range m.alertRules {
			if m.countsTowardQuotaSubjectLocked(r.AccountID, r.AppID, subject) {
				n++
			}
		}
		if limit := m.orgResourceMoveSubjectLimitsLocked(subject).AlertRuleLimitPerAccount; n > limit {
			return refuse(subject, &AlertRuleQuotaError{Scope: AlertRuleQuotaScopeAccount, Limit: limit, Observed: n})
		}
	}
	return nil
}
