// adr: 20261218082208
package secretsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/secretgroups"
	core "github.com/onebox-faas/faas/pkg/secretsync"
	"github.com/onebox-faas/faas/pkg/state"
)

// maxBodyBytes caps a request body: a token, a source and at most 200 keys.
const maxBodyBytes = 64 << 10

// confirmFor bounds checking a saved sync's environment, and removing it.
const confirmFor = 10 * time.Second

// Service serves /v1/secret-syncs for the authenticated account.
type Service struct {
	Host   Host
	Runner Runner
}

// Create checks the token with one read, then saves the sync and applies
// its first run. With dry_run it returns the plan and saves nothing.
func (s Service) Create(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.CreateSecretSyncRequest
	if !decode(w, r, &req) {
		return
	}
	if prob := req.Validate(); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	provider, _ := api.ParseSecretSyncSource(req.Source)
	if prob := checkToken(provider, req.Token); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	sync, prob := s.newSync(w, r, acct, req, provider)
	if sync == nil {
		if prob != nil {
			api.WriteProblem(w, prob)
		}
		return
	}
	opts := RunOptions{Adopt: req.Adopt, Token: req.Token}
	if out := s.Runner.Preview(r.Context(), *sync, opts); out.Err != nil || req.DryRun {
		s.writePreview(w, out, req.DryRun)
		return
	}
	created, prob := s.save(r, *sync, req.Token)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := s.confirmScope(r, req.Target, created); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	out := s.runNow(r, created, opts)
	// A Doppler sync gets its webhook at once; the secret is shown only now.
	// A failure here leaves the schedule running: rotate the webhook later.
	var webhook *api.SecretSyncWebhook
	if created.Provider == state.SecretSyncProviderDoppler {
		webhook, _ = s.issueWebhook(r, created)
	}
	s.writeSyncWith(w, r, http.StatusCreated, created.AccountID, created.ID, out.Plan, webhook)
}

// newSync resolves the target and builds the unsaved sync. A nil sync with
// a nil problem means the problem was already written.
func (s Service) newSync(w http.ResponseWriter, r *http.Request, acct state.Account, req api.CreateSecretSyncRequest, provider string) (*state.SecretSync, *api.Problem) {
	only := req.Only
	if only == nil {
		only = []string{}
	}
	if req.Target.Kind != api.SecretSyncTargetApp {
		sync, ok := s.Host.ResolveShared(w, r, acct, req.Target)
		if !ok {
			return nil, nil
		}
		sync.Provider, sync.SourceRef, sync.KeyPrefix, sync.OnlyKeys = provider, req.Source, req.Prefix, only
		sync.RestartOnChange, sync.IntervalSeconds, sync.CreatedBy = req.RestartOnChange, api.SecretSyncIntervalDefaultSeconds, secretgroups.ActorID(r, acct)
		return &sync, nil
	}
	app, ok := s.Host.LoadApp(w, r, acct, req.Target.App)
	if !ok {
		return nil, nil
	}
	owner := app.AccountID
	if r.PathValue("organization") != "" {
		// Behind the organization routes acct is the organization's
		// resource account: the sync lives there, where members find it.
		owner = acct.ID
	} else if prob := s.orgOwnedApp(r, acct, app); prob != nil {
		return nil, prob
	}
	scope, prob := s.Host.AppScope(r.Context(), app, req.Target.Scope)
	if prob == nil {
		prob = s.Host.ConfigProblem(r.Context(), app, scope)
	}
	if prob != nil {
		return nil, prob
	}
	return &state.SecretSync{AccountID: owner, Provider: provider, SourceRef: req.Source,
		TargetKind: state.SecretSyncTargetApp, AppID: app.ID, Scope: scope, KeyPrefix: req.Prefix, OnlyKeys: only,
		RestartOnChange: req.RestartOnChange, IntervalSeconds: api.SecretSyncIntervalDefaultSeconds, CreatedBy: secretgroups.ActorID(r, acct)}, nil
}

// confirmScope removes a sync saved just after its project's first production
// release started: it would write default, which no deployment reads any more
// (ADR-20261223170000). The start moves a sync that was saved before it. A sync
// whose scope cannot be confirmed is removed too, so the create can be retried.
func (s Service) confirmScope(r *http.Request, target api.SecretSyncTarget, created state.SecretSync) *api.Problem {
	if created.TargetKind != state.SecretSyncTargetApp {
		return nil
	}
	// A caller that hung up must not leave the sync behind.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), confirmFor)
	defer cancel()
	kept, err := s.scopeStands(ctx, target, created)
	if kept {
		return nil
	}
	if deleteErr := s.Host.Store().DeleteSecretSync(ctx, created.AccountID, created.ID); deleteErr != nil && !errors.Is(deleteErr, state.ErrNotFound) {
		return api.ErrCapacity("the sync " + created.ID + " was saved, but its environment could not be confirmed; do not create it again, check it with gregale env sync get " + created.ID)
	}
	s.Host.Audit(ctx, "secret.sync.deleted", &created.AccountID, map[string]any{"sync_id": created.ID, "source": created.SourceRef, "target": created.Target()})
	if err != nil {
		return api.ErrCapacity("the sync's environment could not be confirmed, so it was not kept; create it again")
	}
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "Production release started",
		"the project's first production release started while the sync was saved, so it was not kept; create it again")
}

// scopeStands reports whether the saved sync writes the scope its request
// means now, also when a release start moved it there.
func (s Service) scopeStands(ctx context.Context, target api.SecretSyncTarget, created state.SecretSync) (bool, error) {
	app, err := s.Host.Store().AppByID(ctx, created.AppID)
	if err != nil {
		return false, fmt.Errorf("read the sync's app: %w", err)
	}
	scope, prob := s.Host.AppScope(ctx, app, target.Scope)
	if prob != nil {
		return false, errors.New(prob.Detail)
	}
	if scope == created.Scope {
		return true, nil
	}
	current, err := s.Host.Store().GetSecretSync(ctx, created.AccountID, created.ID)
	if err != nil {
		return false, fmt.Errorf("read the saved sync: %w", err)
	}
	return current.Scope == scope, nil
}

// orgOwnedApp refuses a personal-route sync of an app an organization owns
// through resource ownership: it belongs on the organization's routes, where
// its members can see and run it. An organization that hasn't adopted
// resource ownership keeps the member-owned (legacy) behavior.
func (s Service) orgOwnedApp(r *http.Request, acct state.Account, app state.App) *api.Problem {
	if app.AccountID == acct.ID || app.OrgID == "" {
		return nil
	}
	org, err := s.Host.Store().OrgByID(r.Context(), app.OrgID)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity, "Organization lookup failed",
			"could not check the app's organization; try again")
	}
	if org.Personal || !org.ResourceOwnershipEnabled {
		return nil
	}
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "Organization app",
		"this app belongs to the organization "+org.Slug+"; create the sync with gregale env sync create --org "+org.Slug)
}

// save seals the token and inserts the sync under the owner's plan limit.
func (s Service) save(r *http.Request, sync state.SecretSync, token string) (state.SecretSync, *api.Problem) {
	store := s.Host.Store()
	owner, err := store.AccountByID(r.Context(), sync.AccountID)
	if err != nil {
		return sync, api.ErrCapacity("could not load the app's owner")
	}
	limits, ok := api.LimitsFor(owner.Plan)
	if !ok {
		return sync, api.ErrCapacity("could not read the owner's plan")
	}
	sealed, err := s.Host.SealToken(sync.AccountID, token)
	if err != nil {
		return sync, api.ErrCapacity("could not seal the provider token")
	}
	sync.TokenSealed = sealed
	created, err := store.CreateSecretSync(r.Context(), sync, limits.SecretSyncCountMax)
	if errors.Is(err, state.ErrSecretSyncLimit) {
		existing, _ := store.ListSecretSyncs(r.Context(), sync.AccountID)
		return sync, api.ErrPlanLimitSecretSyncs(limits, len(existing))
	}
	if err != nil {
		return sync, api.ErrCapacity("could not save the sync")
	}
	s.Host.Audit(r.Context(), "secret.sync.created", &created.AccountID, map[string]any{
		"sync_id": created.ID, "source": created.SourceRef, "target": created.Target(), "actor_account_id": created.CreatedBy})
	return created, nil
}

// runNow leases a sync and runs it. A lease another run holds is reported
// as a plan-less outcome; the caller answers with the sync as stored.
func (s Service) runNow(r *http.Request, sync state.SecretSync, opts RunOptions) Outcome {
	leased, err := s.Host.Store().ClaimSecretSync(r.Context(), sync.AccountID, sync.ID, s.Runner.Owner, s.Runner.now(), leaseFor)
	if err != nil {
		return Outcome{Err: err}
	}
	return s.Runner.Run(r.Context(), leased, opts)
}

// List answers the account's syncs.
func (s Service) List(w http.ResponseWriter, r *http.Request, acct state.Account) {
	syncs, err := s.Host.Store().ListSecretSyncs(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list secret syncs"))
		return
	}
	out := api.SecretSyncsResponse{Syncs: make([]api.SecretSync, 0, len(syncs))}
	for _, sync := range syncs {
		out.Syncs = append(out.Syncs, s.view(r, sync))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// Get answers one sync.
func (s Service) Get(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.writeSync(w, r, http.StatusOK, acct.ID, r.PathValue("id"), nil)
}

// Run runs a sync now and answers its plan. confirm_removals applies a run
// held as paused_large_removal once.
func (s Service) Run(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.RunSecretSyncRequest
	if !decodeOptional(w, r, &req) {
		return
	}
	sync, ok := s.load(w, r, acct)
	if !ok {
		return
	}
	out := s.runNow(r, sync, RunOptions{ConfirmRemovals: req.ConfirmRemovals})
	if errors.Is(out.Err, state.ErrConflict) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeSecretSyncRunInProgress, "Run in progress",
			"this sync is running now; check `gregale env sync get` in a minute"))
		return
	}
	s.writeSync(w, r, http.StatusOK, acct.ID, sync.ID, out.Plan)
}

// SetToken replaces the provider token after one read with it succeeds, and
// re-enables a disabled sync.
func (s Service) SetToken(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.SetSecretSyncTokenRequest
	if !decode(w, r, &req) {
		return
	}
	sync, ok := s.load(w, r, acct)
	if !ok {
		return
	}
	if prob := checkToken(sync.Provider, req.Token); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if _, err := s.Host.Fetch(r.Context(), sync.Provider, sync.SourceRef, req.Token); err != nil {
		api.WriteProblem(w, unreadable(core.ErrorCode(err)))
		return
	}
	sealed, err := s.Host.SealToken(sync.AccountID, req.Token)
	if err == nil {
		err = s.Host.Store().SetSecretSyncToken(r.Context(), acct.ID, sync.ID, sealed)
	}
	if err == nil {
		err = s.Host.Store().MarkSecretSyncDue(r.Context(), acct.ID, sync.ID)
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not save the provider token"))
		return
	}
	s.Host.Audit(r.Context(), "secret.sync.token_set", &acct.ID, map[string]any{"sync_id": sync.ID, "actor_account_id": secretgroups.ActorID(r, acct)})
	s.writeSync(w, r, http.StatusOK, acct.ID, sync.ID, nil)
}

// Detach stops the sync from managing one key; the value stays as an
// ordinary secret.
func (s Service) Detach(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.DetachSecretSyncKeyRequest
	if !decode(w, r, &req) {
		return
	}
	sync, ok := s.load(w, r, acct)
	if !ok {
		return
	}
	keys, err := s.Host.Store().ListSecretSyncKeys(r.Context(), sync.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the sync's keys"))
		return
	}
	if !slices.Contains(keys, req.Key) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeSecretSyncKeyNotOwned, "Key not managed by this sync",
			fmt.Sprintf("%s is not one of this sync's keys", req.Key)))
		return
	}
	if err := s.Host.Store().ReleaseSecretSyncKeys(r.Context(), sync.ID, []string{req.Key}); err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not detach the key"))
		return
	}
	s.Host.Audit(r.Context(), "secret.sync.detached", &acct.ID, map[string]any{"sync_id": sync.ID, "key": req.Key, "actor_account_id": secretgroups.ActorID(r, acct)})
	s.writeSync(w, r, http.StatusOK, acct.ID, sync.ID, nil)
}

// Delete removes the sync. Its keys stay as ordinary secrets.
func (s Service) Delete(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	if err := s.Host.Store().DeleteSecretSync(r.Context(), acct.ID, id); err != nil {
		writeLoadError(w, err)
		return
	}
	s.Host.Audit(r.Context(), "secret.sync.deleted", &acct.ID, map[string]any{"sync_id": id, "actor_account_id": secretgroups.ActorID(r, acct)})
	w.WriteHeader(http.StatusNoContent)
}

func (s Service) load(w http.ResponseWriter, r *http.Request, acct state.Account) (state.SecretSync, bool) {
	sync, err := s.Host.Store().GetSecretSync(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		writeLoadError(w, err)
		return sync, false
	}
	return sync, true
}

func (s Service) writeSync(w http.ResponseWriter, r *http.Request, status int, accountID, id string, plan *core.Plan) {
	s.writeSyncWith(w, r, status, accountID, id, plan, nil)
}

func (s Service) writeSyncWith(w http.ResponseWriter, r *http.Request, status int, accountID, id string, plan *core.Plan, webhook *api.SecretSyncWebhook) {
	sync, err := s.Host.Store().GetSecretSync(r.Context(), accountID, id)
	if err != nil {
		writeLoadError(w, err)
		return
	}
	view := s.view(r, sync)
	httpkit.WriteJSON(w, status, api.SecretSyncResponse{Sync: &view, Plan: planView(plan), Webhook: webhook})
}

func (s Service) writePreview(w http.ResponseWriter, out Outcome, dryRun bool) {
	if out.Err != nil {
		prob := unreadable(out.ErrorCode)
		if out.ErrorCode == core.CodeTargetLimit || out.ErrorCode == core.CodeSourceInvalid && out.Plan != nil {
			// The source read; what it holds can't be applied. Say why.
			prob.Detail = out.Err.Error()
		}
		api.WriteProblem(w, prob)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.SecretSyncResponse{Plan: planView(out.Plan), DryRun: dryRun})
}

func (s Service) view(r *http.Request, sync state.SecretSync) api.SecretSync {
	v := api.SecretSync{ID: sync.ID, Provider: sync.Provider, Source: sync.SourceRef, Prefix: sync.KeyPrefix,
		Only: nonNil(sync.OnlyKeys), RestartOnChange: sync.RestartOnChange, IntervalSeconds: int(s.Host.Interval().Seconds()),
		Status: sync.Status, LastErrorCode: sync.LastErrorCode, LastChangedKeys: nonNil(sync.LastChangedKeys),
		LastRunAt: timePtr(sync.LastRunAt), LastSuccessAt: timePtr(sync.LastSuccessAt), FailingSince: timePtr(sync.FailingSince),
		NextRunAt: sync.NextRunAt, CreatedAt: sync.CreatedAt, Keys: []string{}, WebhookConfigured: len(sync.WebhookSecretSealed) > 0,
		Target: api.SecretSyncTarget{Kind: sync.TargetKind, Scope: sync.Scope}}
	if sync.TargetKind != state.SecretSyncTargetApp {
		v.Target = s.Host.SharedLabel(r.Context(), sync)
	} else if app, err := s.Host.Store().AppByID(r.Context(), sync.AppID); err == nil {
		v.Target.App = app.Slug
	}
	if keys, err := s.Host.Store().ListSecretSyncKeys(r.Context(), sync.ID); err == nil {
		v.Keys = keys
	}
	return v
}

// checkToken refuses a token that reaches more than one config before any
// call is made.
func checkToken(provider, token string) *api.Problem {
	token = strings.TrimSpace(token)
	if token == "" || len(token) > api.SecretSyncTokenMaxBytes {
		return api.NewProblem(http.StatusBadRequest, api.CodeSecretSyncTokenRefused, "Provider token required",
			"send the provider token in token (the CLI reads it from stdin)")
	}
	switch provider {
	case state.SecretSyncProviderDoppler:
		if err := core.ValidateDopplerToken(token); err != nil {
			return api.NewProblem(http.StatusBadRequest, api.CodeSecretSyncTokenRefused, "Doppler service token required", err.Error())
		}
	case state.SecretSyncProviderOnePasswd:
		if err := core.ValidateOnePasswordToken(token); err != nil {
			return api.NewProblem(http.StatusBadRequest, api.CodeSecretSyncTokenRefused, "1Password service account token required", err.Error())
		}
	}
	return nil
}

func unreadable(code string) *api.Problem {
	detail := map[string]string{
		core.CodeProviderAuthFailed:  "the provider refused the token; check it is a service token (Doppler) or service account token (1Password) that reads this source",
		core.CodeProviderNotFound:    "the token sees no such Doppler config, or 1Password vault or item",
		core.CodeProviderRateLimited: "the provider is rate limiting reads; retry in a minute",
		core.CodeProviderUnavailable: "the provider could not be reached; retry in a minute",
		core.CodeSourceInvalid:       "the source answered with nothing Gregale can sync",
		core.CodeTargetLimit:         "the source has more secrets than the target can hold",
	}[code]
	if detail == "" {
		detail = "the source could not be read"
	}
	return api.NewProblem(http.StatusBadRequest, api.CodeSecretSyncSourceUnreadable, "Source could not be synced", detail+" ("+code+")")
}

func writeLoadError(w http.ResponseWriter, err error) {
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Secret sync not found", "no secret sync with that id"))
		return
	}
	api.WriteProblem(w, api.ErrCapacity("could not read the secret sync"))
}

func decode(w http.ResponseWriter, r *http.Request, into any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid JSON body"))
		return false
	}
	return true
}

// decodeOptional is decode for a body that may be empty.
func decodeOptional(w http.ResponseWriter, r *http.Request, into any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil && !errors.Is(err, io.EOF) {
		api.WriteProblem(w, api.ErrValidation("invalid JSON body"))
		return false
	}
	return true
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func planView(p *core.Plan) *api.SecretSyncPlan {
	if p == nil {
		return nil
	}
	return &api.SecretSyncPlan{Create: keysOf(p.Create), Update: keysOf(p.Update), Adopt: keysOf(p.Adopt), Remove: nonNil(p.Remove),
		SkippedExisting: nonNil(p.SkippedExisting), SkippedInvalid: nonNil(p.SkippedInvalid), SkippedEmpty: nonNil(p.SkippedEmpty),
		Duplicates: nonNil(p.Duplicates), TooLarge: nonNil(p.TooLarge), LargeRemoval: p.LargeRemoval}
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// NewOwner names one apid's leases.
func NewOwner(host string) string {
	return "apid:" + host + ":" + uuid.NewString()[:8]
}
