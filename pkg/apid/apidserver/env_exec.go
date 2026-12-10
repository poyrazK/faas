package apidserver

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/envvars"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261128195037 §3: `gregale env exec` runs a local command with a
// non-production scope's environment. apid checks the person; secretd checks
// the scope again, opens the values and records the open.

// configureEnvExec dials secretd for env exec (envvars.DialOpener). Without
// the leaf (the operator has not set faas_env_exec_enabled) env exec stays
// off and the route answers env_exec_unavailable.
func (s *server) configureEnvExec(ctx context.Context, getenv func(string) string) error {
	opener, err := envvars.DialOpener(ctx, envvars.DialConfig{
		Target: getenv("FAAS_APID_SECRETD_TARGET"), CertPath: getenv("FAAS_APID_ENV_EXEC_TLS_CERT_PATH"),
		KeyPath: getenv("FAAS_APID_ENV_EXEC_TLS_KEY_PATH"), CAPath: getenv("FAAS_APID_SECRETD_TLS_CA_PATH"),
	})
	if err != nil || opener == nil {
		return err
	}
	s.envExec = opener
	return nil
}

// envExecApp serves POST /v1/apps/{slug}/env/exec?scope=.
func (s *server) envExecApp(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.envExec == nil {
		api.WriteProblem(w, api.ErrEnvExecUnavailable())
		return
	}
	app, scope, _, ok := s.configRevisionRequestedScope(w, r, acct)
	if !ok {
		return
	}
	if prob := s.envExecScopeProblem(r.Context(), app, scope); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	plain, err := envvars.PlainValues(r.Context(), s.store, app, scope)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read config"))
		return
	}
	actor := actorAccount(r, acct)
	sealed, err := s.envExec.OpenAppSecretsForDeveloper(r.Context(), app.ID, scope, actor.ID)
	if err != nil {
		api.WriteProblem(w, envvars.OpenProblem(scope, err))
		return
	}
	resp := envvars.Response(app.Slug, scope, plain, sealed)
	s.audit.Emit(r.Context(), "secrets.exec_opened", &acct.ID, map[string]any{
		"app": app.Slug, "scope": scope, "keys": resp.SealedKeys, "user_id": actor.ID, "client_ip": clientIPFromRequest(r),
	})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, resp)
}

// requireEnvExecProof admits a person who just proved they hold their
// authenticator (ADR-20261128195037 §3.3): a browser session stepped up in the
// last 15 minutes, or their own full-access key with a current code in
// api.EnvExecMFACodeHeader. Deploy tokens, agent connections and keys limited
// to an app, project or tenant are refused.
func (s *server) requireEnvExecProof(next accountHandler) accountHandler {
	session := s.requireStepUpStrict(envvars.StepUpTTL)(next)
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		_, key, ok := middleware.AccountFromContext(r)
		if !ok {
			api.WriteProblem(w, api.ErrEnvExecSessionRequired())
			return
		}
		if key == nil {
			session(w, r, acct)
			return
		}
		if !envvars.PersonalKey(key) {
			api.WriteProblem(w, api.ErrEnvExecSessionRequired())
			return
		}
		code := strings.TrimSpace(r.Header.Get(api.EnvExecMFACodeHeader))
		if code == "" {
			api.WriteProblem(w, api.ErrEnvExecMFACodeRequired())
			return
		}
		if s.acceptEnvExecCode(w, r, actorAccount(r, acct), code) {
			next(w, r, acct)
		}
	}
}

// acceptEnvExecCode checks code against the person's authenticator with the
// same attempt limit and replay guard as /v1/account/mfa/verify.
func (s *server) acceptEnvExecCode(w http.ResponseWriter, r *http.Request, actor state.Account, code string) bool {
	if !requireEnrolledMFA(w, actor) || !s.totpAttemptAllowed(w, r, actor) {
		return false
	}
	secret := readSealedSecret(s, w, r, actor.ID)
	if secret == "" {
		return false
	}
	reason, err := s.acceptTOTP(r.Context(), actor.ID, secret, code)
	if err != nil {
		s.log.Error("env_exec.accept_code", "err", err.Error())
		api.WriteProblem(w, api.ErrCapacity("could not verify the code"))
		return false
	}
	if reason != "" {
		s.audit.Emit(r.Context(), "account.mfa_verify_failed", &actor.ID, map[string]any{"reason": reason, "path": r.URL.Path})
		detail := "the authenticator code did not match"
		if reason == totpCodeReplayed {
			detail = api.MFACodeReusedDetail
		}
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeMFAInvalidCode, "Invalid code", detail))
		return false
	}
	s.resetTOTPAttempts(r.Context(), actor.ID)
	return true
}

// envExecScopeProblem refuses production and protected scopes in apid too.
func (s *server) envExecScopeProblem(ctx context.Context, app state.App, scope string) *api.Problem {
	if state.IsProductionScope(scope) {
		return api.ErrEnvExecProductionRefused(envvars.ScopeOrDefault(scope))
	}
	protected, prob := protectedNonProductionEnvironment(ctx, s.store, app.AccountID, app.ProjectID, scope)
	if prob != nil {
		return prob
	}
	if protected {
		return api.ErrEnvExecProductionRefused(scope)
	}
	known, err := envvars.ScopeKnown(ctx, s.store, app, scope)
	if err != nil {
		return api.ErrCapacity("could not read the environment")
	}
	if !known {
		// A mistyped name would otherwise run with only the default scope's
		// (production's) plain values (review round 6).
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Environment not found",
			fmt.Sprintf("app %s has no environment or values named %q; check --env", app.Slug, scope))
	}
	return nil
}
