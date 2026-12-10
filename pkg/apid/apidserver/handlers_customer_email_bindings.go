package apidserver

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/queueleases"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

// Keyless email bindings (ADR-20261209094951 §6, amendment 1). A binding
// lets one app's instances in one environment send email with a
// gregale:email workload token instead of an API key. Without a binding a
// workload token is refused, so no app sends mail its owner did not opt in.

// CodeEmailBindingMissing refuses a workload token from an app with no email
// binding in its environment.
const CodeEmailBindingMissing = "email_binding_missing"

// emailSender is the app a workload-token send runs for.
type emailSender struct {
	App        state.App
	InstanceID string
}

type emailSenderKey struct{}

func (s *server) emailBindingStore(w http.ResponseWriter) (state.CustomerEmailBindingStore, bool) {
	store, ok := s.store.(state.CustomerEmailBindingStore)
	if !ok {
		writeCustomerEmailProblem(w, errors.New("email binding store unavailable"))
	}
	return store, ok
}

// listEmailBindings is GET /v1/email/bindings?app=SLUG.
func (s *server) listEmailBindings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	slug := r.URL.Query().Get("app")
	if slug == "" {
		api.WriteProblem(w, api.ErrValidation("app is required"))
		return
	}
	app, ok := s.loadApp(w, r, acct, slug)
	if !ok {
		return
	}
	store, ok := s.emailBindingStore(w)
	if !ok {
		return
	}
	rows, err := store.CustomerEmailBindings(r.Context(), app.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not list email bindings; retry shortly"))
		return
	}
	out := api.ListEmailBindingsResponse{Bindings: []api.EmailBinding{}}
	for _, b := range rows {
		out.Bindings = append(out.Bindings, api.EmailBinding{App: app.Slug, Environment: b.Environment, CreatedAt: b.CreatedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

// emailBindingTarget loads the app and environment of a binding path.
func (s *server) emailBindingTarget(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, string, state.CustomerEmailBindingStore, bool) {
	environment := r.PathValue("environment")
	if problem := api.ValidateScope(environment); problem != nil {
		api.WriteProblem(w, problem)
		return state.App{}, "", nil, false
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("app"))
	if !ok {
		return state.App{}, "", nil, false
	}
	store, ok := s.emailBindingStore(w)
	return app, state.CustomerEmailBindingEnvironment(environment), store, ok
}

// putEmailBinding is PUT /v1/email/bindings/{app}/{environment}: 201 when
// it adds the binding, 200 when it already existed.
func (s *server) putEmailBinding(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, environment, store, ok := s.emailBindingTarget(w, r, acct)
	if !ok {
		return
	}
	created, err := store.PutCustomerEmailBinding(r.Context(), app.ID, environment)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not save the email binding; retry shortly"))
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
		s.audit.Emit(r.Context(), "email.binding_created", &acct.ID, map[string]any{"app_id": app.ID, "environment": environment})
	}
	writeJSON(w, status, api.EmailBinding{App: app.Slug, Environment: environment})
}

// deleteEmailBinding is DELETE /v1/email/bindings/{app}/{environment}.
func (s *server) deleteEmailBinding(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, environment, store, ok := s.emailBindingTarget(w, r, acct)
	if !ok {
		return
	}
	switch err := store.DeleteCustomerEmailBinding(r.Context(), app.ID, environment); {
	case errors.Is(err, state.ErrNotFound):
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, "email_not_found", "Not found", "This app has no email binding in that environment"))
		return
	case err != nil:
		api.WriteProblem(w, api.ErrInternal("could not remove the email binding; retry shortly"))
		return
	}
	s.audit.Emit(r.Context(), "email.binding_deleted", &acct.ID, map[string]any{"app_id": app.ID, "environment": environment})
	w.WriteHeader(http.StatusNoContent)
}

func emailWorkloadUnauthorized(detail string) *api.Problem {
	return api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "Workload identity required",
		"a live gregale:email workload token is required: "+detail)
}

// emailWorkloadRefused is 403, not 401, for the reason bindingCallerRefused
// gives: a refused workload retries, and 401s count against the shared
// per-IP auth-failure limiter.
func emailWorkloadRefused(detail string) *api.Problem {
	return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Email binding not allowed",
		"a live gregale:email workload token is required: "+detail)
}

func emailBindingMissing(app state.App, environment string) *api.Problem {
	return api.NewProblem(http.StatusForbidden, CodeEmailBindingMissing, "Email binding missing",
		"app "+app.Slug+" has no email binding in environment "+environment).
		WithHint("Bind email to the app in this environment: gregale email binding create --app " + app.Slug + " --env " + environment + ".")
}

// emailWorkloadRoute serves an email route to API keys and to gregale:email
// workload tokens. A token must come from a live instance of an app that
// holds an email binding in the environment its deployment runs in; the
// handler then runs as the app's resource account, with the caller's
// Idempotency-Key scoped to the app. Every other credential takes keyed.
func (s *server) emailWorkloadRoute(keyed http.HandlerFunc, next accountHandler) http.HandlerFunc {
	workload := middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			caller, instanceID, acct, scope, problem := s.verifyWorkloadToken(r, workloadidentity.EmailAudience, emailWorkloadUnauthorized, emailWorkloadRefused)
			if problem != nil {
				api.WriteProblem(w, problem)
				return
			}
			if !s.capabilityEnabledFor("email", acct, caller) {
				writeMissingRoute(w, r)
				return
			}
			if !acct.EmailVerified() {
				api.WriteProblem(w, api.ErrEmailVerificationRequired())
				return
			}
			store, ok := s.emailBindingStore(w)
			if !ok {
				return
			}
			environment := state.CustomerEmailBindingEnvironment(scope)
			bound, err := store.CustomerEmailBound(r.Context(), caller.ID, environment)
			if err != nil {
				api.WriteProblem(w, api.ErrInternal("could not check the email binding; retry shortly"))
				return
			}
			if !bound {
				api.WriteProblem(w, emailBindingMissing(caller, environment))
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), emailSenderKey{}, emailSender{App: caller, InstanceID: instanceID}))
			if key := r.Header.Get("Idempotency-Key"); key != "" {
				// Apps of one account must not replay each other's sends.
				r.Header = r.Header.Clone()
				r.Header.Set("Idempotency-Key", bindingIdempotencyKey(caller.ID, key))
			}
			s.requireAPIRequestBudget(s.customerEmail(next))(w, r, acct)
		}))
	return func(w http.ResponseWriter, r *http.Request) {
		if queueleases.WorkloadBearer(r) {
			workload.ServeHTTP(w, r)
			return
		}
		keyed(w, r)
	}
}
