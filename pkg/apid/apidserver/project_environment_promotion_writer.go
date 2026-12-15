package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/state"
)

func readPromotionPostgresWriterInputs(r *http.Request) (*api.ProjectPromotionPostgresWriterEvidence, *api.ProjectPromotionPostgresWriterSelection, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || query.Has("postgres_writer_evidence") && query.Has("postgres_writer_selection") {
		return nil, nil, errors.New("use either postgres_writer_evidence or postgres_writer_selection")
	}
	if values, ok := query["postgres_writer_evidence"]; ok {
		var evidence api.ProjectPromotionPostgresWriterEvidence
		if !decodePromotionWriterInput(values, &evidence) || !evidence.Valid() {
			return nil, nil, errors.New("postgres_writer_evidence must be one valid version 1 manifest")
		}
		return &evidence, nil, nil
	}
	if values, ok := query["postgres_writer_selection"]; ok {
		var selection api.ProjectPromotionPostgresWriterSelection
		if !decodePromotionWriterInput(values, &selection) || !selection.Valid() {
			return nil, nil, errors.New("postgres_writer_selection must identify one workload, PR, and migration")
		}
		return nil, &selection, nil
	}
	return nil, nil, nil
}

func decodePromotionWriterInput(values []string, input any) bool {
	if len(values) != 1 || len(values[0]) > api.MaxPromotionPostgresWriterEvidenceBytes {
		return false
	}
	decoder := json.NewDecoder(strings.NewReader(values[0]))
	decoder.DisallowUnknownFields()
	return decoder.Decode(input) == nil && decoder.Decode(new(any)) == io.EOF
}

func (s *server) attachPromotionPostgresWriter(r *http.Request, acct state.Account, plan *projectEnvironmentPromotionPlan, evidence api.ProjectPromotionPostgresWriterEvidence) {
	applyPromotionWriterVerdict(plan, s.readPromotionPostgresWriterForRequest(r, acct, plan, evidence))
}

func (s *server) attachSelectedPromotionPostgresWriter(r *http.Request, acct state.Account, plan *projectEnvironmentPromotionPlan, selection api.ProjectPromotionPostgresWriterSelection) {
	evidence := promotion.ResolvePostgresWriterEvidence(selection, promotion.PostgresWriterTarget{})
	if denied := s.promotionPostgresWriterAccess(r, evidence); denied != nil {
		applyPromotionWriterVerdict(plan, *denied)
		return
	}
	evidence = promotion.ResolvePostgresWriterEvidence(selection, promotion.PostgresWriterTarget{
		Source: plan.Sources[selection.App], Destination: plan.Targets[selection.App],
	})
	applyPromotionWriterVerdict(plan, s.readPromotionPostgresWriter(r.Context(), acct, plan, evidence))
}

func applyPromotionWriterVerdict(plan *projectEnvironmentPromotionPlan, gate api.ProjectPromotionPostgresWriterGate) {
	if gate.Matches(gate.Evidence) && plan.Preview.PromotionToken != "" {
		binding := promotion.WriterBinding{Evidence: gate.Evidence, RunID: gate.WriterRunID}
		if problem := bindPromotionPostgresWriter(plan, &binding); problem == nil {
			gate.EnforcedAtPromotion = true
		} else {
			gate = writerGate(gate.Evidence, "insufficient_evidence", "postgres_writer_promotion_identity_unavailable",
				"Refresh the writer preview before requesting approval.")
		}
	}
	plan.Preview.PostgresWriter = &gate
	if gate.Status != "passed" {
		plan.Preview.CanPromote = false
		plan.Preview.PromotionToken = ""
		plan.Preview.BlockingReasons = append(plan.Preview.BlockingReasons, gate.NextStep)
	}
}

func writerGate(evidence api.ProjectPromotionPostgresWriterEvidence, status, code, detail string) api.ProjectPromotionPostgresWriterGate {
	return api.ProjectPromotionPostgresWriterGate{Evidence: evidence, Status: status, Code: code, NextStep: detail}
}

func bindPromotionPostgresWriter(plan *projectEnvironmentPromotionPlan, binding *promotion.WriterBinding) *api.Problem {
	if binding == nil {
		return nil
	}
	if !binding.Valid() || plan.Apps[binding.Evidence.App].ID == "" {
		return promotionResumeConflict("preview the exact workload and its PostgreSQL writer evidence again")
	}
	if plan.Preview.PromotionToken != "" {
		token, err := promotion.TokenWithPostgresWriter(plan.Preview.PromotionToken, *binding)
		if err != nil {
			return api.ErrInternal("could not bind PostgreSQL writer evidence")
		}
		plan.Preview.PromotionToken = token
	}
	plan.WriterBinding = binding
	plan.Preview.PromotionHash = promotion.WriterHash(plan.Preview.PromotionHash, binding)
	return nil
}

func (s *server) readPromotionPostgresWriterForRequest(r *http.Request, acct state.Account, plan *projectEnvironmentPromotionPlan, evidence api.ProjectPromotionPostgresWriterEvidence) api.ProjectPromotionPostgresWriterGate {
	if denied := s.promotionPostgresWriterAccess(r, evidence); denied != nil {
		return *denied
	}
	return s.readPromotionPostgresWriter(r.Context(), acct, plan, evidence)
}

func (s *server) promotionPostgresWriterAccess(r *http.Request, evidence api.ProjectPromotionPostgresWriterEvidence) *api.ProjectPromotionPostgresWriterGate {
	if !s.canReadPromotionPostgres(r) {
		gate := writerGate(evidence, "blocked", "postgres_writer_access_required",
			"Use a credential with project environment read and PostgreSQL read access.")
		return &gate
	}
	if grant, scoped := projectaccess.From(r.Context()); scoped && !grant.Org.Personal {
		gate := writerGate(evidence, "blocked", "postgres_writer_workspace_unavailable",
			"Hosted PostgreSQL PR evidence is available for personal workspace promotions.")
		return &gate
	}
	return nil
}

func (s *server) readPromotionPostgresWriter(ctx context.Context, acct state.Account, plan *projectEnvironmentPromotionPlan, evidence api.ProjectPromotionPostgresWriterEvidence) api.ProjectPromotionPostgresWriterGate {
	if s.postgresRehearsals == nil || !s.postgresRehearsalRollout.Allows(acct.ID) {
		return writerGate(evidence, "insufficient_evidence", "postgres_writer_evidence_unavailable",
			"Enable managed PostgreSQL rehearsal for this workload before checking writer evidence.")
	}
	app := plan.Apps[evidence.App]
	if app.AccountID != acct.ID {
		app = state.App{}
	} else if app.OrgID != "" {
		org, err := s.store.OrgByPersonalAccount(ctx, acct.ID)
		if err != nil || !org.Personal || app.OrgID != org.ID {
			app = state.App{}
		}
	}
	target := promotion.PostgresWriterTarget{
		App: app, Source: plan.Sources[evidence.App], Destination: plan.Targets[evidence.App],
		SourceReleaseSetID: projectEnvironmentPromotionReleaseSetID(plan.FromReleaseSet),
		TargetReleaseSetID: projectEnvironmentPromotionReleaseSetID(plan.ToReleaseSet),
		ResolveSourceRoot: func(ctx context.Context, deployment state.Deployment) (string, bool) {
			return promotionWriterDeploymentRoot(ctx, s.store, app, plan.Preview.ProjectSlug, deployment)
		},
	}
	readEvidence := s.retainedPostgresWriter
	if readEvidence == nil {
		readEvidence = s.postgresMigrationPullRequests().GetRetainedWriterEvidence
	}
	return promotion.CheckPostgresWriter(ctx, evidence, target, s.store.GetGithubInstallBindingForApp, readEvidence)
}

func writerObservation(gate api.ProjectPromotionPostgresWriterGate) api.ProjectPromotionPostgresWriterObservation {
	return api.ProjectPromotionPostgresWriterObservation{CheckedAt: timeNow().UTC(), Verdict: gate}
}

func (s *server) observeAdmissionWriter(r *http.Request, acct state.Account, plan *projectEnvironmentPromotionPlan) api.ProjectPromotionPostgresWriterObservation {
	binding := plan.WriterBinding
	return observeBoundPromotionWriter(s.readPromotionPostgresWriterForRequest(r, acct, plan, binding.Evidence), binding)
}

func observeBoundPromotionWriter(gate api.ProjectPromotionPostgresWriterGate, binding *promotion.WriterBinding) api.ProjectPromotionPostgresWriterObservation {
	if gate.Matches(binding.Evidence) && gate.WriterRunID != binding.RunID {
		gate.Status, gate.Code = "stale", "postgres_writer_run_changed"
		gate.NextStep = "Preview the current writer rehearsal and approve a new promotion."
	}
	return writerObservation(gate)
}

func promotionWriterAdmissionProblem(check api.ProjectPromotionPostgresWriterObservation) *api.Problem {
	status, code := http.StatusConflict, api.CodePromotionPostgresWriterNeedsReview
	retryable := check.Verdict.Retryable()
	if retryable {
		status, code = http.StatusServiceUnavailable, api.CodePromotionPostgresWriterUnavailable
	} else if check.Verdict.Code == "postgres_writer_access_required" {
		status, code = http.StatusForbidden, api.CodePromotionPostgresWriterAccessRequired
	}
	problem := api.NewProblem(status, code, "Promotion writer check blocked", check.Verdict.NextStep)
	problem.Retryable = &retryable
	return problem
}

func storedPromotionWriter(e *state.ProjectPromotionWriterEvidence) *promotion.WriterBinding {
	if e == nil {
		return nil
	}
	v := e.Receipt.Admission.Verdict
	return &promotion.WriterBinding{Evidence: v.Evidence, RunID: v.WriterRunID}
}

func matchesStoredPromotionWriter(binding *promotion.WriterBinding, evidence *state.ProjectPromotionWriterEvidence) bool {
	stored := storedPromotionWriter(evidence)
	if binding == nil || stored == nil {
		return binding == nil && stored == nil
	}
	return *binding == *stored
}

func (s *server) observeQueuedPromotionWriter(ctx context.Context, p state.ProjectEnvironmentPromotion) api.ProjectPromotionPostgresWriterObservation {
	retained := p.WriterEvidence.Receipt.Admission.Verdict
	evidence := retained.Evidence
	unavailable := writerGate(evidence, "insufficient_evidence", "postgres_writer_evidence_unavailable",
		"Wait for writer evidence and inspect the promotion again.")
	changed := writerGate(evidence, "stale", "postgres_writer_promotion_snapshot_changed",
		"Preview the current releases and review writer evidence before approving a new promotion.")
	acct, err := state.ProjectResourceAccountByID(ctx, s.store, p.ProjectID)
	if err != nil {
		return writerObservation(unavailable)
	}
	if acct.ID != p.AccountID {
		return writerObservation(changed)
	}
	env, err := s.store.ProjectEnvironmentBySlug(ctx, p.AccountID, p.ProjectID, p.ToEnvironment)
	if errors.Is(err, state.ErrNotFound) || err == nil && env.ID != p.WriterEvidence.EnvironmentID {
		return writerObservation(changed)
	}
	if err != nil {
		return writerObservation(unavailable)
	}
	app, err := s.store.AppBySlug(ctx, evidence.App)
	if errors.Is(err, state.ErrNotFound) || err == nil && (app.AccountID != p.AccountID || app.ProjectID != p.ProjectID) {
		return writerObservation(changed)
	}
	if err != nil {
		return writerObservation(unavailable)
	}
	source, sourceProblem := s.activeProjectEnvironmentReleaseSet(ctx, p.AccountID, p.ProjectID, p.FromEnvironment)
	destination, destinationProblem := s.activeProjectEnvironmentReleaseSet(ctx, p.AccountID, p.ProjectID, p.ToEnvironment)
	if sourceProblem != nil || destinationProblem != nil {
		return writerObservation(unavailable)
	}
	if destination.ID != retained.Destination.ReleaseSetID {
		changed.Code = "postgres_writer_destination_release_changed"
		return writerObservation(changed)
	}
	if source.ID != retained.Source.ReleaseSetID {
		changed.Code = "postgres_writer_source_release_changed"
		return writerObservation(changed)
	}
	sourceDeployment, sourceErr := promotion.SelectedDeployment(ctx, s.store, app, p.FromEnvironment, &source)
	destinationDeployment, destErr := promotion.SelectedDeployment(ctx, s.store, app, p.ToEnvironment, &destination)
	if errors.Is(sourceErr, state.ErrConflict) || errors.Is(sourceErr, state.ErrNotFound) ||
		errors.Is(destErr, state.ErrConflict) || errors.Is(destErr, state.ErrNotFound) {
		return writerObservation(changed)
	}
	if sourceErr != nil || destErr != nil {
		return writerObservation(unavailable)
	}
	plan := projectEnvironmentPromotionPlan{
		Apps:           map[string]state.App{app.Slug: app},
		Sources:        map[string]state.Deployment{app.Slug: sourceDeployment},
		Targets:        map[string]state.Deployment{app.Slug: destinationDeployment},
		FromReleaseSet: &source, ToReleaseSet: &destination,
		Preview: api.ProjectEnvironmentPromotionPreviewResponse{ProjectSlug: p.ProjectSlug},
	}
	gate := s.readPromotionPostgresWriter(ctx, acct, &plan, evidence)
	if gate.Matches(evidence) && !gate.SamePassingRun(retained) {
		return writerObservation(changed)
	}
	return writerObservation(gate)
}

// Copying a release reuses its built artifact and clears the local build-input
// fields. Resolve its original source directory through the promotion receipt.
type promotionWriterLineageStore interface {
	ProjectEnvironmentPromotionByID(context.Context, string, string, string, string) (state.ProjectEnvironmentPromotion, []state.ProjectEnvironmentPromotionWorkload, error)
	DeploymentByID(context.Context, string) (state.Deployment, error)
}

func promotionWriterDeploymentRoot(ctx context.Context, store promotionWriterLineageStore, app state.App, project string, deployment state.Deployment) (string, bool) {
	const maxPromotionHistory = 8
	for hop := 0; ; hop++ {
		id, copied := strings.CutPrefix(deployment.Reason, projectEnvironmentPromotionDeploymentReason(""))
		if !copied {
			return deployment.SourceRoot, true
		}
		if hop == maxPromotionHistory || !ci.ValidID(id) {
			return "", false
		}
		environment := deployment.Scope
		if state.IsProductionScope(environment) {
			environment = "production"
		}
		receipt, workloads, err := store.ProjectEnvironmentPromotionByID(ctx, app.AccountID, project, environment, id)
		if err != nil {
			return "", false
		}
		var sourceID string
		for _, workload := range workloads {
			if workload.WorkloadSlug == app.Slug && workload.TargetDeploymentID == deployment.ID {
				sourceID = workload.SourceDeploymentID
				break
			}
		}
		if sourceID == "" || sourceID == deployment.ID {
			return "", false
		}
		parent, err := store.DeploymentByID(ctx, sourceID)
		if err != nil || parent.ID != sourceID || parent.AppID != app.ID || parent.Kind != deployment.Kind ||
			parent.CommitSHA != deployment.CommitSHA || parent.SourceURL != deployment.SourceURL ||
			!state.EnvironmentOwnsScope(receipt.FromEnvironment, parent.Scope) {
			return "", false
		}
		deployment = parent
	}
}
