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
	if app.ProjectID != "" {
		api.WriteProblem(w, api.ErrValidation("single-writer preview requires a standalone app on the enrolled account"))
		return
	}
	if app.OrgID != "" {
		org, err := store.OrgByID(r.Context(), app.OrgID)
		if err != nil {
			writeSingleWriterError(w, err)
			return
		}
		if !org.Personal || org.PersonalOwnerAccountID == nil || *org.PersonalOwnerAccountID != acct.ID {
			api.WriteProblem(w, api.ErrValidation("single-writer preview requires the enrolled account’s personal workspace"))
			return
		}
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

	// Reuse a deterministic receipt for this exact pair. A client can repeat
	// the request to advance one step or inspect a completed publication.
	opID := uuid.NewSHA1(uuid.MustParse(app.ID), []byte("postgres-release-writer-v1\x00"+req.Binding+"\x00"+req.Source+"\x00"+req.Target)).String()
	journal := releasewriter.PostgresJournal{DB: store.SingleWriterCatalog()}
	i := releasewriter.Intent{ID: opID, Account: acct.ID, App: app.ID, Scope: "default", Database: b.Database.ID, Binding: b.ID,
		Backend: b.Database.BackendID, Fingerprint: b.Database.BackendFingerprint, ProviderResource: b.Database.DataResourceID,
		BackendGeneration: b.Database.DesiredGeneration, BindingGeneration: b.CredentialGeneration,
		SourceDeployment: req.Source, TargetDeployment: req.Target, SourceIdentity: b.InitialIdentity, TargetIdentity: "release-writer/" + req.Target}
	already, err := journal.Read(ctx, opID)
	newIntent := errors.Is(err, pgx.ErrNoRows)
	if err == nil {
		// The source identity is part of the immutable durable receipt.
		i.SourceIdentity = already.SourceIdentity
	} else if newIntent {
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
	if newIntent {
		if err := rt.checkSourceWriter(ctx, i); err != nil {
			writeSingleWriterError(w, err)
			return
		}
		if _, err := store.ReserveAndFenceSingleWriterRelease(ctx, writerPin(i), func(tx state.SingleWriterCatalogQueryer) error {
			_, err := (releasewriter.PostgresJournal{DB: tx}).Reserve(ctx, i)
			return err
		}); err != nil {
			writeSingleWriterError(w, err)
			return
		}
	}
	record, err := journal.Read(ctx, i.ID)
	if err == nil && record.Intent != i {
		err = releasewriter.ErrConflict
	}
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
	var problem *api.Problem
	if errors.As(err, &problem) {
		api.WriteProblem(w, problem)
		return
	}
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

// Check the real database role, not just the catalog binding. The provider
// must prove the retirement checks without persisting any credential change.
func (r *singleWriterRuntime) checkSourceWriter(ctx context.Context, i releasewriter.Intent) error {
	provider, ok := r.binding.Provider.(interface {
		CheckReleaseWriter(context.Context, managedpostgres.CredentialRequest) error
	})
	if !ok {
		return releasewriter.ErrConflict
	}
	return provider.CheckReleaseWriter(ctx, managedpostgres.CredentialRequest{
		ProviderResourceID: i.ProviderResource, BindingID: i.Binding, IdentityKey: i.SourceIdentity, Access: managedpostgres.CredentialReadWrite,
	})
}

// PrepareRetirement runs the real policy-checked promotion while the runtime
// and ingress fences still hold. It never permits retirement on HTTP status
// alone: the historical promotion receipt and current sole target must agree.
func (r *singleWriterRuntime) PrepareRetirement(ctx context.Context, i releasewriter.Intent, fence string) error {
	if err := r.ValidateFence(ctx, i, fence); err != nil {
		return err
	}
	pin := writerPin(i)
	req := api.UpdateDeploymentTrafficRequest{TrafficPercent: 100, ExpectedServingDeploymentID: &i.SourceDeployment}
	attempt := strings.ReplaceAll(i.ID, "-", "")
	hash, err := api.DeploymentPromotionRequestHash(i.TargetDeployment, req)
	if err != nil {
		return err
	}
	if accepted, err := r.preparedPromotion(ctx, i, attempt, hash); err != nil || accepted {
		return err
	}
	if err := r.checkSourceWriter(ctx, i); err != nil {
		if errors.Is(err, managedpostgres.ErrConflict) || errors.Is(err, managedpostgres.ErrInvalid) || errors.Is(err, releasewriter.ErrConflict) {
			return r.rejectUnprepared(ctx, pin, api.NewProblem(http.StatusConflict, "single_writer_release_conflict", "Single-writer handoff blocked", "The existing writer role cannot be retired safely under the preview prerequisites. Traffic preparation was not applied."))
		}
		return err
	}
	policy, err := r.store.GetBindingReleasePolicy(ctx, i.Account, i.App, i.Scope)
	if err != nil {
		return err
	}
	if policy.Mode == "enforce" {
		return r.rejectUnprepared(ctx, pin, api.ErrValidation("this preview cannot stage a binding-acknowledged candidate before the writer handoff"))
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	ctx = state.WithSingleWriterTrafficPreparation(ctx, pin)
	review := httptest.NewRequestWithContext(ctx, http.MethodPatch, "/v1/deployments/"+i.TargetDeployment+"/traffic", bytes.NewReader(payload))
	review.Header = r.request.Header.Clone()
	review.Header.Set(api.DeploymentPromotionAttemptHeader, attempt)
	review.SetPathValue("id", i.TargetDeployment)
	recorder := httptest.NewRecorder()
	r.server.updateDeploymentTraffic(recorder, review, r.account)

	// A response can be lost or a second request may have won the race.
	// Read the authoritative acceptance even when the handler returned an error.
	if accepted, err := r.preparedPromotion(ctx, i, attempt, hash); err != nil || accepted {
		return err
	}
	switch recorder.Code {
	case http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound,
		http.StatusConflict, http.StatusUnprocessableEntity:
		var problem api.Problem
		if err := json.Unmarshal(recorder.Body.Bytes(), &problem); err == nil && problem.Status == recorder.Code {
			return r.rejectUnprepared(ctx, pin, &problem)
		}
		// An unrecognized response is not classified as a durable rejection.
	}
	return releasewriter.ErrPending
}

func (r *singleWriterRuntime) preparedPromotion(ctx context.Context, i releasewriter.Intent, attempt, hash string) (bool, error) {
	receipt, err := r.store.DeploymentPromotionReceipt(ctx, i.App, attempt)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !matchesSingleWriterPromotion(receipt, i, attempt, hash) {
		return false, releasewriter.ErrConflict
	}
	rows, err := r.store.LiveDeployments(ctx, i.App)
	if err != nil {
		return false, err
	}
	if !soleWriterTraffic(rows, i) {
		return false, releasewriter.ErrConflict
	}
	return true, nil
}

func matchesSingleWriterPromotion(receipt api.DeploymentPromotionReceipt, i releasewriter.Intent, attempt, hash string) bool {
	return receipt.AttemptID == attempt && receipt.RequestHash == hash && receipt.AppID == i.App &&
		receipt.DeploymentID == i.TargetDeployment && receipt.ExpectedServingDeploymentID == i.SourceDeployment &&
		receipt.Scope == i.Scope && receipt.ProjectID == "" && receipt.EnvironmentID == "" && !receipt.AcceptedAt.IsZero()
}

func soleWriterTraffic(rows []state.Deployment, i releasewriter.Intent) bool {
	seen := false
	for _, d := range rows {
		if d.TrafficPercent <= 0 {
			continue
		}
		if seen || d.ID != i.TargetDeployment || d.Scope != i.Scope || d.TrafficPercent != 100 {
			return false
		}
		seen = true
	}
	return seen
}

func (r *singleWriterRuntime) rejectUnprepared(ctx context.Context, pin state.SingleWriterReleasePin, problem *api.Problem) error {
	// The catalog cancels only if no promotion was accepted, the old release
	// is still the sole selected deployment, and retirement never started.
	// Failure to prove any of those preserves the fence.
	if err := r.store.CancelUnpreparedSingleWriterRelease(ctx, pin); err != nil {
		return err
	}
	return problem
}

func (r *singleWriterRuntime) Publish(ctx context.Context, i releasewriter.Intent, f, delivery string) (string, error) {
	if f != i.ID || delivery != i.TargetDeployment {
		return "", releasewriter.ErrConflict
	}
	if err := r.ValidateFence(ctx, i, f); err != nil {
		return "", err
	}
	pin := writerPin(i)
	// Traffic was selected, checked and recorded before irreversible
	// retirement. Finalizing opens only the prepared target's runtime lane.
	if err := r.store.FinishSingleWriterRelease(ctx, pin); err != nil {
		return "", err
	}
	return i.ID, nil
}
