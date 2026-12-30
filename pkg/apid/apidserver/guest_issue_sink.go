package apidserver

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/receivers"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// guestIssueSink records automatically captured issue events
// (ADR-20261223211542) for the deployment vmmd resolved from the instance,
// exactly as ingestIssueEvent records an event the SDK posts.
type guestIssueSink struct{ s *server }

var _ receivers.GuestIssueSink = guestIssueSink{}

// issueCaptureReleased decides automatic capture for an account and app: the
// ingest capability and its parents, the plan, and the feature's flag.
func (s *server) issueCaptureReleased(subject platformflags.Subject, plan api.Plan) bool {
	return plan.IssueLimits().Enabled &&
		(s.capGate == nil || s.capGate.Enabled(runtimeIssuesCapability, subject)) &&
		s.platformFlagFor(platformflags.IssueAutoCapture, subject)
}

// defaultIssueCapture turns capture on for a new app that did not choose,
// where the feature is released. Apps that already exist opt in.
func (s *server) defaultIssueCapture(app *state.App, subject platformflags.Subject, plan api.Plan) {
	if app.Manifest.IssueCapture == "" && s.issueCaptureReleased(subject, plan) {
		app.Manifest.IssueCapture = api.IssueCaptureAuto
	}
}

// issueAutomaticCapture is what an issue list says about capture; nil where
// it is not released to the account.
func (s *server) issueAutomaticCapture(app state.App, acct state.Account, items []api.Issue) *api.IssueAutomaticCapture {
	if !s.issueCaptureReleased(appFlagSubject(acct, app), acct.Plan) {
		return nil
	}
	return &api.IssueAutomaticCapture{
		Setting: app.Manifest.IssueCapture,
		Suggested: app.Manifest.IssueCapture == "" && slices.ContainsFunc(items, func(i api.Issue) bool {
			return i.State == "open" && strings.HasPrefix(i.Title, "HTTP 5")
		}),
	}
}

func (k guestIssueSink) RecordGuestIssue(ctx context.Context, from receivers.GuestIssueIdentity, in api.IssueEvent) error {
	st, ok := k.s.store.(state.IssueStore)
	if !ok {
		return errors.New("issues persistence is unavailable")
	}
	credential, owner, err := k.principal(ctx, from)
	if err != nil {
		return err
	}
	digest := issues.PayloadDigest(in)
	now := time.Now().UTC()
	event, fp, title, err := issues.Normalize(in, now, owner.Plan.IssueLimits())
	if err != nil {
		return fmt.Errorf("%w: %w", receivers.ErrGuestIssueInvalid, err)
	}
	if event.SourceKind != "exception" {
		return fmt.Errorf("%w: source_kind", receivers.ErrGuestIssueInvalid)
	}
	out, err := st.RecordIssue(ctx, state.RecordIssueParams{Credential: credential, Event: event, Fingerprint: fp, Title: title, PayloadHash: digest,
		GroupingVersion: issues.GroupingVersionFor(event), Limits: owner.Plan.IssueLimits(), Now: now, EnforceResourcePolicy: true})
	k.s.observeIssueEvent(out, err)
	switch {
	case errors.Is(err, state.ErrIssueRateLimited):
		return receivers.ErrGuestIssueLimited
	case errors.Is(err, state.ErrIssueQuota), errors.Is(err, state.ErrIssueEventConflict), errors.Is(err, state.ErrInvalidArgument), errors.Is(err, state.ErrNotFound):
		return fmt.Errorf("%w: %w", receivers.ErrGuestIssueInvalid, err)
	}
	return err
}

// principal checks that the app still wants captured events and returns the
// deployment to file under with the account whose plan bounds it.
func (k guestIssueSink) principal(ctx context.Context, from receivers.GuestIssueIdentity) (state.IssueCredential, state.Account, error) {
	var none state.IssueCredential
	missing := func(err error, what string) error {
		if errors.Is(err, state.ErrNotFound) {
			return receivers.ErrGuestIssueDisabled
		}
		return fmt.Errorf("load %s: %w", what, err)
	}
	app, err := k.s.store.AppByID(ctx, from.AppID)
	if err != nil {
		return none, state.Account{}, missing(err, "app")
	}
	if app.AccountID != from.AccountID || app.Manifest.IssueCapture != api.IssueCaptureAuto {
		return none, state.Account{}, receivers.ErrGuestIssueDisabled
	}
	owner, err := state.AppResourceAccount(ctx, k.s.store, app)
	if err != nil {
		return none, state.Account{}, missing(err, "app owner")
	}
	if !owner.Active() || !k.s.issueCaptureReleased(appFlagSubject(owner, app), owner.Plan) {
		return none, state.Account{}, receivers.ErrGuestIssueDisabled
	}
	deployment, err := k.s.store.DeploymentByID(ctx, from.DeploymentID)
	if err != nil {
		return none, state.Account{}, missing(err, "deployment")
	}
	if deployment.AppID != app.ID {
		return none, state.Account{}, receivers.ErrGuestIssueInvalid
	}
	return state.IssueCredential{AccountID: app.AccountID, AppID: app.ID, DeploymentID: deployment.ID,
		Environment: issueEnvironmentForScope(deployment.Scope)}, owner, nil
}
