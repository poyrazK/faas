package apidserver

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) listProjectBackupScheduleIssues(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireProjectBackupScheduleRead(w, r) {
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid backup schedule issues query"))
		return
	}
	var diagnose bool
	if values, present := query["diagnose"]; present {
		if len(values) != 1 || values[0] != "true" && values[0] != "false" {
			api.WriteProblem(w, api.ErrValidation("diagnose must be true or false"))
			return
		}
		diagnose = values[0] == "true"
		delete(query, "diagnose")
	}
	options, problem := parseBackupSchedulePagination(query)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	reader, ok := s.store.(state.ProjectBackupScheduleIssueReader)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("The backup schedule issues catalog is unavailable."))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	ctx, err = postgresaccess.PersonalContext(ctx, s.store, acct.ID)
	organization := managedpostgres.Organization(ctx)
	if err != nil || organization == "" {
		api.WriteProblem(w, api.ErrCapacity("The project PostgreSQL ownership could not be established."))
		return
	}
	scope := backupBatchDigest([]string{"backup-schedule-issues-v1", actorAccount(r, acct).ID, acct.ID, organization, project.ID})
	after, problem := decodeBackupScheduleCursor(scope, options.Cursor)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	candidates, err := reader.ListProjectBackupScheduleIssueCandidates(ctx, state.ProjectBackupScheduleIssueQuery{
		OwnerID: acct.ID, OrganizationID: organization, ProjectID: project.ID, ObservedAt: time.Now().UTC().Truncate(time.Microsecond),
		AfterDigest: after, Limit: options.Limit, Diagnose: diagnose,
	})
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("The backup schedule issues could not be read."))
		return
	}
	page := api.ProjectBackupScheduleIssuePage{
		Project: project.Slug, ProjectID: project.ID, CoverageComplete: true,
		Items: make([]api.ProjectBackupScheduleHistoryItem, 0, min(options.Limit, len(candidates))),
	}
	if len(candidates) > options.Limit {
		candidates = candidates[:options.Limit]
		page.NextCursor, err = encodeBackupScheduleCursor(scope, candidates[len(candidates)-1].Item.PlanID)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("The backup schedule issues cursor could not be created."))
			return
		}
	}
	grant, _ := projectaccess.From(ctx)
	canPreviewRecovery := diagnose && s.canPlanEnvironmentBackupRefresh(r)
	for _, candidate := range candidates {
		item := candidate.Item
		if !item.IsCurrentIssue() {
			continue
		}
		item.FirstRun = item.FirstRunCheck(project.Slug, grant.Org.Slug)
		if run := candidate.Run; run != nil {
			run.Project = project.Slug
			item.ScheduledAt, item.VerificationRunID = run.ScheduledAt, run.VerificationRunID
			item.MinimumHeadroomSeconds = &run.MinimumHeadroomSeconds
			item.PendingDiagnostics = run.PendingDiagnostics
			if item.PendingDiagnostics != nil {
				item.PendingDiagnostics.FollowUp = run.PendingDiagnosticFollowUp(grant.Org.Slug)
			}
			item.FollowUp = run.RecoveryFollowUp(grant.Org.Slug, false)
			if candidate.Recovery != nil {
				item.Recovery = candidate.Recovery
				check := run.RecoveryScope(grant.Org.Slug).RecoveryStatusCheck(grant.Org.Slug)
				item.RecoveryStatus = &check
				item.RecoveryNextStep = run.NextRecoveryStep(grant.Org.Slug, candidate.Recovery, canPreviewRecovery)
			}
		}
		page.Items = append(page.Items, item)
	}
	writeJSON(w, http.StatusOK, page)
}
