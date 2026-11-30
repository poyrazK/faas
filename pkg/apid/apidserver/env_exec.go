package apidserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

// ADR-20261128195037 §3: `gregale env exec` runs a local command with a
// non-production scope's environment. apid checks the person; secretd checks
// the scope again, opens the values and records the open.

// envExecOpener opens a scope's sealed values for one person.
type envExecOpener interface {
	OpenAppSecretsForDeveloper(ctx context.Context, appID, scope, userID string) (map[string]string, error)
}

type secretdEnvExec struct{ client secretdpb.SecretdClient }

func (o secretdEnvExec) OpenAppSecretsForDeveloper(ctx context.Context, appID, scope, userID string) (map[string]string, error) {
	resp, err := o.client.OpenAppSecretsForDeveloper(ctx, &secretdpb.OpenAppSecretsForDeveloperRequest{AppId: appID, Scope: scope, UserId: userID})
	return resp.GetValues(), err
}

// configureEnvExec dials secretd with apid's developer-exec leaf. Without
// the leaf (the operator has not set faas_env_exec_enabled) env exec stays
// off and the route answers env_exec_unavailable.
func (s *server) configureEnvExec(ctx context.Context, getenv func(string) string) error {
	target, cert, key, ca := getenv("FAAS_APID_SECRETD_TARGET"), getenv("FAAS_APID_ENV_EXEC_TLS_CERT_PATH"),
		getenv("FAAS_APID_ENV_EXEC_TLS_KEY_PATH"), getenv("FAAS_APID_SECRETD_TLS_CA_PATH")
	if strings.TrimSpace(target) == "" || strings.TrimSpace(cert) == "" {
		return nil
	}
	if strings.TrimSpace(key) == "" || strings.TrimSpace(ca) == "" {
		return fmt.Errorf("env exec requires its TLS key and CA paths")
	}
	tls, err := wire.LoadClientTLSConfigWithPrefix("apid_env_exec_", cert, key, ca)
	if err != nil {
		return err
	}
	if tls == nil {
		return fmt.Errorf("env exec requires mutual TLS")
	}
	tls.ServerName = pki.SecretdServerName
	conn, err := wire.Dial(ctx, target, tls)
	if err != nil {
		return err
	}
	s.envExec = secretdEnvExec{client: secretdpb.NewSecretdClient(conn)}
	return nil
}

// envExecApp serves POST /v1/apps/{slug}/env/exec?scope=.
func (s *server) envExecApp(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.envExec == nil {
		api.WriteProblem(w, api.ErrEnvExecUnavailable())
		return
	}
	app, scope, _, ok := s.configRevisionScope(w, r, acct)
	if !ok {
		return
	}
	if prob := s.envExecScopeProblem(r.Context(), app, scope); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	plain, err := s.envExecPlainValues(r.Context(), app, scope)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read config"))
		return
	}
	actor := actorAccount(r, acct)
	sealed, err := s.envExec.OpenAppSecretsForDeveloper(r.Context(), app.ID, scope, actor.ID)
	if err != nil {
		api.WriteProblem(w, envExecOpenProblem(scope, err))
		return
	}
	resp := envExecResponse(app.Slug, scope, plain, sealed)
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
	session := s.requireStepUpStrict(envExecStepUpTTL)(next)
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
		if !envExecPersonalKey(key) {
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

// envExecStepUpTTL is how recent a browser session's authenticator check
// must be.
const envExecStepUpTTL = 15 * time.Minute

// envExecPersonalKey reports whether key is a person's own full-access key.
func envExecPersonalKey(key *state.APIKey) bool {
	return key.AppID == "" && !key.ProjectLimited && key.PlatformTenantID == "" &&
		key.HostingSiteID == "" && slices.Contains(key.Scopes, api.ScopeAdmin)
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
		return api.ErrEnvExecProductionRefused(scopeOrDefault(scope))
	}
	protected, prob := protectedNonProductionEnvironment(ctx, s.store, app.AccountID, app.ProjectID, scope)
	if prob != nil {
		return prob
	}
	if protected {
		return api.ErrEnvExecProductionRefused(scope)
	}
	known, err := s.envExecScopeKnown(ctx, app, scope)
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

// envExecScopeKnown reports whether scope names one of the app's
// environments: its project's environment, or a scope holding values.
func (s *server) envExecScopeKnown(ctx context.Context, app state.App, scope string) (bool, error) {
	if lookup, ok := s.store.(projectEnvironmentLookup); ok && app.ProjectID != "" {
		_, err := lookup.ProjectEnvironmentBySlug(ctx, app.AccountID, app.ProjectID, scope)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, state.ErrNotFound) {
			return false, err
		}
	}
	plain, err := s.store.ListAppEnvInScope(ctx, app.AccountID, app.ID, scope)
	if err != nil || len(plain) > 0 {
		return len(plain) > 0, err
	}
	sealed, err := s.store.ListAppSecretsInScope(ctx, app.AccountID, app.ID, scope)
	return len(sealed) > 0, err
}

func envExecOpenProblem(scope string, err error) *api.Problem {
	switch status.Code(err) {
	case codes.PermissionDenied:
		return api.ErrEnvExecProductionRefused(scope)
	case codes.ResourceExhausted:
		return api.ErrEnvExecRateLimited()
	}
	slog.Warn("apid: env exec open failed", "err", err)
	return api.ErrCapacity("could not open the environment's values; try again")
}

// envExecResponse merges plain values under sealed ones, as at runtime.
func envExecResponse(slug, scope string, plain map[string]string, sealed map[string]string) api.EnvExecResponse {
	resp := api.EnvExecResponse{App: slug, Scope: scope, Variables: make(map[string]string, len(plain)+len(sealed)), SealedKeys: []string{}}
	for key, value := range plain {
		resp.Variables[key] = value
	}
	for key, value := range sealed {
		resp.Variables[key] = value
		resp.SealedKeys = append(resp.SealedKeys, key)
	}
	sort.Strings(resp.SealedKeys)
	return resp
}

func scopeOrDefault(scope string) string {
	if scope == "" {
		return api.DefaultEnvScope
	}
	return scope
}

// envExecPlainValues returns the scope's readable values in runtime order
// (ADR-20261128195037 §3.1): the project environment's configuration
// (ADR-1136), then the app's default-scope plain variables (ADR-090 D4: the
// default scope layers under every scope), then the scope's own. A PR
// preview inherits no project configuration, as at runtime. Sealed
// default-scope values are production's and stay closed, as do the project
// environment's shared secrets (ADR-1139).
func (s *server) envExecPlainValues(ctx context.Context, app state.App, scope string) (map[string]string, error) {
	out := map[string]string{}
	if app.ProjectID != "" && app.PreviewOfSlug == "" {
		config, err := s.store.ProjectEnvironmentConfigLatest(ctx, app.AccountID, app.ProjectID, scope)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return nil, err
		}
		if err == nil {
			inherited, err := api.ProjectEnvironmentConfigEnv(config.Values)
			if err != nil {
				return nil, err
			}
			for key, value := range inherited {
				out[key] = value
			}
		}
	}
	for _, layer := range []string{"default", scope} {
		rows, err := s.store.ListAppEnvInScope(ctx, app.AccountID, app.ID, layer)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			out[row.Key] = row.Value
		}
	}
	return out, nil
}
