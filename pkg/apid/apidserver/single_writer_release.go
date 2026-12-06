package apidserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/managedpostgres/releasewriter"
	"github.com/onebox-faas/faas/pkg/state"
)

// Dark, single-account preview; ordinary deployment and binding paths are
// unchanged unless an operator explicitly enrolls an isolated account.
func (s *server) singleWriterRelease(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if os.Getenv("FAAS_SINGLE_WRITER_PREVIEW_ACCOUNT") != acct.ID || acct.ID == "" || s.managedPostgresBindings == nil {
		s.notFound(w, "single-writer preview not available")
		return
	}
	store, ok := s.store.(*state.PgStore)
	if !ok {
		s.notFound(w, "single-writer preview not available")
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if app.OrgID != "" || app.ProjectID != "" {
		api.WriteProblem(w, api.ErrValidation("single-writer preview requires a standalone app on the enrolled account"))
		return
	}
	if p, ok := principalFrom(r); !ok || !principalHasScope(p, api.ScopesManagedPostgresManageSurface) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Insufficient scope", "Single-writer releases need postgres:manage as well as deploy access."))
		return
	}
	var req struct {
		Binding string `json:"binding_id"`
		Source  string `json:"source_deployment_id"`
		Target  string `json:"target_deployment_id"`
	}
	if err := decodeJSON(r, &req); err != nil || !validCutoverIDs(req.Binding, req.Source, req.Target) || req.Source == req.Target {
		api.WriteProblem(w, api.ErrValidation("supply the exact binding, serving deployment, and distinct staged deployment IDs"))
		return
	}
	ctx := r.Context()
	b, err := s.managedPostgresBindings.ResolveReleaseWriterBinding(ctx, acct.ID, app.ID, req.Binding)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	dep, err := s.store.DeploymentByID(ctx, req.Target)
	if err != nil || dep.AppID != app.ID || dep.Scope != "default" || dep.DeletedAt != nil {
		s.notFound(w, "staged deployment not found")
		return
	}
	if !acct.Plan.TrafficSplitAllowed() {
		api.WriteProblem(w, api.ErrPlanTrafficSplitNotAllowed(acct.Plan))
		return
	}
	policy, err := store.GetBindingReleasePolicy(ctx, acct.ID, app.ID, "default")
	if err != nil {
		writeSingleWriterError(w, err)
		return
	}
	if policy.Mode == "enforce" {
		api.WriteProblem(w, api.ErrValidation("this preview cannot stage a binding-acknowledged candidate before the writer handoff"))
		return
	}
	if problem := s.releaseApprovalTrafficProblem(r, app, dep); problem != nil {
		api.WriteProblem(w, problem)
		return
	}

	// Reuse a deterministic receipt for this exact pair. A client can repeat
	// the request to advance one step or inspect a completed publication.
	opID := uuid.NewSHA1(uuid.MustParse(app.ID), []byte("postgres-release-writer-v1\x00"+req.Binding+"\x00"+req.Source+"\x00"+req.Target)).String()
	journal := releasewriter.PostgresJournal{DB: store.SingleWriterCatalog()}
	i := releasewriter.Intent{ID: opID, Account: acct.ID, App: app.ID, Scope: "default", Database: b.Database.ID, Binding: b.ID,
		Backend: b.Database.BackendID, Fingerprint: b.Database.BackendFingerprint, ProviderResource: b.Database.DataResourceID,
		BackendGeneration: b.Database.DesiredGeneration, BindingGeneration: b.CredentialGeneration,
		SourceDeployment: req.Source, TargetDeployment: req.Target, SourceIdentity: b.InitialIdentity, TargetIdentity: "release-writer/" + req.Target}
	already, err := journal.Read(ctx, opID)
	if err == nil {
		// The source identity is part of the immutable durable receipt.
		i.SourceIdentity = already.SourceIdentity
	} else if errors.Is(err, pgx.ErrNoRows) {
		last, err := store.LastSingleWriterDeployment(ctx, app.ID)
		if err != nil {
			writeSingleWriterError(w, err)
			return
		}
		if last != "" {
			if last != req.Source {
				writeSingleWriterError(w, releasewriter.ErrConflict)
				return
			}
			i.SourceIdentity = "release-writer/" + last
		}
	} else {
		writeSingleWriterError(w, err)
		return
	}

	rt := &singleWriterRuntime{server: s, store: store, request: r, account: acct, binding: b}
	c := &releasewriter.Controller{Journal: journal, Runtime: rt, Writer: b.Provider}
	record, err := c.Begin(ctx, i)
	if err == nil && record.Phase != releasewriter.Published {
		record, err = c.Step(ctx, i.ID)
	}
	if err != nil && !errors.Is(err, releasewriter.ErrPending) {
		writeSingleWriterError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	status := http.StatusAccepted
	if record.Phase == releasewriter.Published {
		status = http.StatusOK
	}
	writeJSON(w, status, map[string]any{"operation_id": i.ID, "phase": record.Phase, "source_deployment_id": i.SourceDeployment, "target_deployment_id": i.TargetDeployment})
}

func writeSingleWriterError(w http.ResponseWriter, err error) {
	if errors.Is(err, releasewriter.ErrConflict) || errors.Is(err, state.ErrConflict) || errors.Is(err, managedpostgres.ErrConflict) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "single_writer_release_conflict", "Single-writer handoff blocked", "An exact deployment, credential, or fence prerequisite is missing. Do not bypass the retained handoff with a normal promotion."))
		return
	}
	api.WriteProblem(w, api.ErrCapacity("Could not advance the single-writer handoff. Retry the exact original request."))
}

type singleWriterRuntime struct {
	server  *server
	store   *state.PgStore
	request *http.Request
	account state.Account
	binding managedpostgres.ReleaseWriterBinding
}

func writerPin(i releasewriter.Intent) state.SingleWriterReleasePin {
	return state.SingleWriterReleasePin{Operation: i.ID, Account: i.Account, App: i.App, Database: i.Database, Binding: i.Binding,
		Source: i.SourceDeployment, Target: i.TargetDeployment, Provider: i.Backend, Dataset: i.ProviderResource, Fingerprint: i.Fingerprint,
		DatabaseGeneration: i.BackendGeneration, BindingGeneration: i.BindingGeneration}
}
func (r *singleWriterRuntime) Fence(ctx context.Context, i releasewriter.Intent) (string, error) {
	return r.store.FenceSingleWriterRelease(ctx, writerPin(i))
}
func (r *singleWriterRuntime) ValidateFence(ctx context.Context, i releasewriter.Intent, identity string) error {
	if identity != i.ID {
		return releasewriter.ErrConflict
	}
	_, err := r.store.ValidateSingleWriterRelease(ctx, writerPin(i))
	return err
}
func (r *singleWriterRuntime) Deliver(ctx context.Context, i releasewriter.Intent, f string, m managedpostgres.CredentialMaterial) (string, error) {
	if err := r.ValidateFence(ctx, i, f); err != nil {
		return "", err
	}
	sealed, err := r.binding.Sealer.SealCredential(ctx, r.binding.Binding, m)
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	secret := state.AppSecret{AccountID: i.Account, AppID: i.App, Scope: i.Scope, Key: "DATABASE_URL", SecretClass: api.SecretClassPersistent,
		Ciphertext: sealed.Ciphertext, Kid: sealed.Kid, ValueHash: sealed.ValueHash, SecretVersion: 1, DeliveryVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := r.store.DeliverSingleWriterRelease(ctx, writerPin(i), secret); err != nil {
		return "", err
	}
	return i.TargetDeployment, nil
}
func (r *singleWriterRuntime) Publish(ctx context.Context, i releasewriter.Intent, f, delivery string) (string, error) {
	if f != i.ID || delivery != i.TargetDeployment {
		return "", releasewriter.ErrConflict
	}
	pin := writerPin(i)
	phase, err := r.store.ValidateSingleWriterRelease(ctx, pin)
	if err != nil {
		return "", err
	}
	if phase == "published" {
		return i.ID, nil
	}
	if phase != "delivered" {
		return "", releasewriter.ErrConflict
	}
	// On a lost response, always check the real serving state before retry.
	if err := r.store.FinishSingleWriterRelease(ctx, pin); err == nil {
		return i.ID, nil
	} else if !errors.Is(err, state.ErrConflict) {
		return "", err
	}
	payload, err := json.Marshal(map[string]any{"traffic_percent": 100, "expected_serving_deployment_id": i.SourceDeployment})
	if err != nil {
		return "", err
	}
	review := httptest.NewRequestWithContext(ctx, http.MethodPatch, "/v1/deployments/"+i.TargetDeployment+"/traffic", bytes.NewReader(payload))
	review.Header = r.request.Header.Clone()
	review.Header.Set(api.DeploymentPromotionAttemptHeader, strings.ReplaceAll(i.ID, "-", ""))
	review.SetPathValue("id", i.TargetDeployment)
	recorder := httptest.NewRecorder()
	r.server.updateDeploymentTraffic(recorder, review, r.account)
	if recorder.Code < 200 || recorder.Code >= 300 {
		if recorder.Code >= 500 {
			return "", releasewriter.ErrPending
		}
		return "", releasewriter.ErrConflict
	}
	if err := r.store.FinishSingleWriterRelease(ctx, pin); err != nil {
		return "", err
	}
	return i.ID, nil
}
