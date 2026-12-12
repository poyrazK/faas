package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appevents"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/state"
	pkgtrace "github.com/onebox-faas/faas/pkg/trace"
)

func (s *server) publishAppEvent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), api.EventRecoveryRequestTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	var req api.AppPublishEventRequest
	if err := decodeJSONSized(r, &req, api.AppEventPublishBodyMaxBytes); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			api.WriteProblem(w, api.NewProblem(http.StatusRequestEntityTooLarge, "app_event_publish_too_large", "Event too large", "publication exceeds the body byte limit"))
		} else {
			api.WriteProblem(w, api.ErrValidation("invalid event JSON"))
		}
		return
	}
	if err := req.Validate(); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if req.ExpectedAppID != "" && req.ExpectedAppID != app.ID {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "app_event_identity_mismatch", "Application changed", "expected_app_id does not match the resolved application"))
		return
	}
	if problem := s.appEvents.PublishRateProblem(ctx, acct, 1); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	appID, source, id, err := appProducerEventIdentity(app.ID, req.Key)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("application identity"))
		return
	}
	envelope, err := appevents.NormalizePublishRequest(api.PublishEventRequest{ID: id, Source: source, Type: req.Type, Time: req.Time, Data: req.Data, SchemaVersion: req.SchemaVersion}, acct.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if envelope.EnvironmentID, ok = s.appEventEnvironment(w, r, acct, app, req.Environment); !ok {
		return
	}
	envelope.Producer = eventcontract.AppProducer(appID)
	// An event published while handling an async delivery is one hop past
	// it, as on /v1/events:publish. Duplicates compare type, schema version
	// and data only, so a retry from another hop is still a duplicate.
	envelope.AsyncHop = api.NextAsyncHop(r.Header.Get(api.AsyncHopHeader))
	trace := pkgtrace.InjectHeaders(ctx)
	envelope.Traceparent, envelope.Tracestate, envelope.Baggage = trace["traceparent"], trace["tracestate"], trace["baggage"]
	payload, err := json.Marshal(envelope)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid event data"))
		return
	}
	lookup, ok := s.store.(state.PublishedEventLookupStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("event acceptance lookup"))
		return
	}
	store, ok := s.store.(state.PublishedEventAcceptanceStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("event acceptance store"))
		return
	}
	fits := api.WorkflowEventEnvelopeFits(payload)
	accepted, err := lookup.LookupPublishedEventAcceptance(ctx, acct.ID, payload)
	// Preserve a retained duplicate even if it predates the envelope bound.
	// Invalid oversized numbers can also make PostgreSQL's lookup fail while
	// decoding jsonb, so report the size limit rather than a transient error.
	if !fits && err != nil && !errors.Is(err, state.ErrConflict) {
		api.WriteProblem(w, api.ErrWorkflowEventEnvelopeTooLarge())
		return
	}
	if errors.Is(err, state.ErrNotFound) {
		if !s.appEvents.ValidateEventSchemaForIngress(w, r, acct.ID, envelope) {
			return
		}
		// A linked Auth app's organization changes its tenants first, so
		// a failure leaves the event unaccepted and the app retries it
		// with the same key (ADR-20261209093623 slice 2).
		if problem := s.authCustomers.ApplyEvent(ctx, acct, app, req.Type, req.Data); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		accepted, err = store.AcceptPublishedEvent(ctx, "apid", acct.ID, payload)
	}
	if err != nil {
		if appevents.WriteEventStorageCapacity(w, err) {
			return
		}
		if errors.Is(err, state.ErrConflict) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Producer key conflict", "key already identifies different type, schema version, or data for this application"))
			return
		}
		// A commit can succeed even if its response is lost. Keep the key unchanged.
		api.WriteProblem(w, api.ErrCapacity("event acceptance could not be confirmed; retry the same application, key, and content"))
		return
	}
	if !accepted.Duplicate {
		_ = s.notif.Notify(ctx, db.NotifyEventPublished, "1")
	}
	receipt := api.PublishEventResponse{ID: id, AccountID: acct.ID, AcceptedAt: accepted.AcceptedAt, ReceiptURL: appevents.EventReceiptURL(source, id)}
	w.Header().Set("Location", receipt.ReceiptURL)
	writeJSON(w, http.StatusAccepted, api.AppPublishEventResponse{AppID: appID, Source: source, Duplicate: accepted.Duplicate, Receipt: receipt})
}

func appProducerEventIdentity(app, key string) (string, string, string, error) {
	return appevents.AppProducerEventIdentity(app, key)
}

// appEventEnvironment resolves the environment slug an app publish names to
// the event's environment: "" for production (ADR-20261104120000).
func (s *server) appEventEnvironment(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, slug string) (string, bool) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return "", true
	}
	store, ok := s.store.(state.EventEnvironmentStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("event environment store"))
		return "", false
	}
	environment, err := store.AppEventEnvironment(r.Context(), acct.ID, app.ID, slug)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrValidation("environment must name an environment of the app's project"))
		return "", false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("failed to resolve event environment"))
		return "", false
	}
	return environment, true
}
