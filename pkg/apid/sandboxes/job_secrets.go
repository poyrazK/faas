package sandboxes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type sandboxJobSecretVault interface {
	FindSandboxJobSecret(ctx context.Context, account, environment, key string) (string, error)
	PutSandboxJobSecret(ctx context.Context, account, environment, key string, ciphertext []byte) (string, int64, error)
	ReadSandboxJobSecret(ctx context.Context, account, binding string) (agentstore.SandboxJobSecret, error)
	RevokeSandboxJobSecret(ctx context.Context, account, environment, key string) error
	SandboxJobUsesSecrets(ctx context.Context, account, sandbox string) (bool, error)
}

type sandboxJobSecretEnvironments interface {
	ProjectBySlug(ctx context.Context, account, slug string) (state.Project, error)
	ProjectEnvironmentBySlug(ctx context.Context, account, project, slug string) (state.ProjectEnvironment, error)
}

type SandboxJobSecretService struct {
	Enabled      bool
	Vault        sandboxJobSecretVault
	Environments sandboxJobSecretEnvironments
	Seal         func(namespace string, value []byte) ([]byte, error)
	Open         func(ciphertext []byte) (string, []byte, error)
	Authorize    func(*http.Request) *api.Problem
}

func (s *SandboxJobSecretService) authorize(r *http.Request) *api.Problem {
	if s == nil || s.Authorize == nil {
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Sandbox job secret access required", "Use an account-wide credential with secrets:read.")
	}
	return s.Authorize(r)
}

type triggerSecretsKey struct{}

// allowTriggerSecrets marks a request that a trigger's worker builds itself. The
// owner's consent, given when the trigger was set, stands in for a credential.
func allowTriggerSecrets(ctx context.Context) context.Context {
	return context.WithValue(ctx, triggerSecretsKey{}, true)
}

func (s *SandboxJobSecretService) environment(ctx context.Context, account string, path api.SandboxJobSecretPath) (string, error) {
	if s.Environments == nil {
		return "", api.ErrCapacity("sandbox job secret scope lookup is unavailable")
	}
	project, err := s.Environments.ProjectBySlug(ctx, account, path.Project)
	if err != nil {
		return "", err
	}
	env, err := s.Environments.ProjectEnvironmentBySlug(ctx, account, project.ID, path.Environment)
	if err != nil {
		return "", err
	}
	return env.ID, nil
}

func sandboxJobSecretNamespace(account, environment, key string) string {
	digest := sha256.Sum256([]byte(account + "\x00" + environment + "\x00" + key))
	return "sandbox-job-secret:" + hex.EncodeToString(digest[:])
}

func sandboxJobSecretProblem(err error) *api.Problem {
	if errors.Is(err, state.ErrNotFound) || errors.Is(err, agentstore.ErrNotFound) {
		return api.ErrSandboxJobSecretUnavailable()
	}
	return api.ErrCapacity("sandbox job secret storage is unavailable")
}

func (h *Handler) PutJobSecret(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s := h.JobSecrets
	if s == nil || !s.Enabled || s.Vault == nil || s.Seal == nil {
		api.WriteProblem(w, api.ErrSandboxUnsupported("secrets", "sandbox job secrets are unavailable on this control plane"))
		return
	}
	ref, prob := jobSecretPath(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	var body api.PutSandboxJobSecretRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.SandboxJobSecretMaxBytes*6+128) {
		return
	}
	if body.Value == "" || len(body.Value) > api.SandboxJobSecretMaxBytes || strings.ContainsRune(body.Value, 0) {
		api.WriteProblem(w, api.ErrValidation("sandbox job secret values must contain 1 to 4096 bytes without a NUL byte"))
		return
	}
	ctx := r.Context()
	environment, err := s.environment(ctx, acct.ID, ref)
	if err != nil {
		api.WriteProblem(w, sandboxJobSecretProblem(err))
		return
	}
	plain := []byte(body.Value)
	cipher, err := s.Seal(sandboxJobSecretNamespace(acct.ID, environment, ref.Key), plain)
	clear(plain)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("sandbox job secret sealing is unavailable"))
		return
	}
	id, version, err := s.Vault.PutSandboxJobSecret(ctx, acct.ID, environment, ref.Key, cipher)
	var limit *agentstore.LimitError
	if errors.As(err, &limit) {
		api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, limit.Limit, limit.Max, limit.Observed))
		return
	}
	if err != nil {
		api.WriteProblem(w, sandboxJobSecretProblem(err))
		return
	}
	result := api.SandboxJobSecret{BindingID: id, Reference: ref.String(), Version: version}
	if h.Audit != nil {
		h.Audit(ctx, "sandbox.job_secret.set", acct.ID, map[string]any{"binding_id": id, "reference": result.Reference, "version": version})
	}
	httpkit.WriteJSON(w, http.StatusOK, result)
}

func (h *Handler) RevokeJobSecret(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s := h.JobSecrets
	if s == nil || s.Vault == nil {
		api.WriteProblem(w, api.ErrSandboxUnsupported("secrets", "sandbox job secrets are unavailable on this control plane"))
		return
	}
	ref, prob := jobSecretPath(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	ctx := r.Context()
	environment, err := s.environment(ctx, acct.ID, ref)
	if err == nil {
		err = s.Vault.RevokeSandboxJobSecret(ctx, acct.ID, environment, ref.Key)
	}
	if err != nil {
		api.WriteProblem(w, sandboxJobSecretProblem(err))
		return
	}
	if h.Audit != nil {
		h.Audit(ctx, "sandbox.job_secret.revoked", acct.ID, map[string]any{"reference": ref.String()})
	}
	w.WriteHeader(http.StatusNoContent)
}

func jobSecretPath(r *http.Request) (api.SandboxJobSecretPath, *api.Problem) {
	return api.ParseSandboxJobSecretPath(r.PathValue("project") + "/" + r.PathValue("environment") + "/" + r.PathValue("key"))
}

func (s *SandboxJobSecretService) bind(r *http.Request, account string, req *agentstore.SandboxJobInput) *api.Problem {
	if len(req.Secrets) == 0 && len(req.SecretBindings) == 0 {
		return nil
	}
	if s == nil || !s.Enabled || s.Vault == nil {
		return api.ErrSandboxUnsupported("secrets", "sandbox job secrets are unavailable on this control plane")
	}
	ctx := r.Context()
	if allowed, _ := ctx.Value(triggerSecretsKey{}).(bool); !allowed {
		if prob := s.authorize(r); prob != nil {
			return prob
		}
	}
	bindings := make([]api.SandboxJobSecretBinding, 0, len(req.Secrets))
	for i, ref := range req.Secrets {
		path, prob := api.ParseSandboxJobSecretPath(ref.Reference)
		if prob != nil {
			return prob
		}
		env, err := s.environment(ctx, account, path)
		if err != nil {
			return sandboxJobSecretProblem(err)
		}
		id, err := s.Vault.FindSandboxJobSecret(ctx, account, env, path.Key)
		if err != nil {
			return sandboxJobSecretProblem(err)
		}
		if len(req.SecretBindings) != 0 && (i >= len(req.SecretBindings) || req.SecretBindings[i].BindingID != id) {
			return api.ErrSandboxJobSecretUnavailable()
		}
		bindings = append(bindings, api.SandboxJobSecretBinding{SandboxJobSecretRef: ref, BindingID: id})
	}
	if len(bindings) == 0 {
		return api.ErrSandboxJobSecretUnavailable()
	}
	req.SecretBindings = bindings
	return nil
}

func (s *SandboxJobSecretService) commandEnv(ctx context.Context, account string, input agentstore.SandboxJobInput) (map[string]string, []api.SandboxJobSecretBinding, *api.Problem) {
	if len(input.Secrets) == 0 && len(input.SecretBindings) == 0 {
		return nil, nil, nil
	}
	if s == nil || s.Vault == nil || s.Open == nil || len(input.SecretBindings) != len(input.Secrets) {
		return nil, nil, api.ErrSandboxJobSecretUnavailable()
	}
	env := make(map[string]string, len(input.SecretBindings))
	resolved := make([]api.SandboxJobSecretBinding, 0, len(input.SecretBindings))
	for _, binding := range input.SecretBindings {
		if binding.Broker != nil {
			// A brokered secret is the session's credential: the guest
			// already holds its placeholder in Env (ADR-20261208174206 §8).
			record, err := s.Vault.ReadSandboxJobSecret(ctx, account, binding.BindingID)
			if err != nil {
				return nil, nil, api.ErrSandboxJobSecretUnavailable()
			}
			binding.Version = record.Version
			resolved = append(resolved, binding)
			continue
		}
		value, version, prob := s.open(ctx, account, binding.BindingID)
		if prob != nil {
			return nil, nil, prob
		}
		env[binding.Env] = string(value)
		clear(value)
		binding.Version = version
		resolved = append(resolved, binding)
	}
	return env, resolved, nil
}

// open reads and opens one bound secret's value.
func (s *SandboxJobSecretService) open(ctx context.Context, account, bindingID string) ([]byte, int64, *api.Problem) {
	record, err := s.Vault.ReadSandboxJobSecret(ctx, account, bindingID)
	if err != nil {
		return nil, 0, api.ErrSandboxJobSecretUnavailable()
	}
	namespace, value, err := s.Open(record.Ciphertext)
	if err != nil || namespace != sandboxJobSecretNamespace(account, record.EnvironmentID, record.Key) {
		clear(value)
		return nil, 0, api.ErrSandboxJobSecretUnavailable()
	}
	return value, record.Version, nil
}

// jobCredentials makes a job's brokered secrets credentials of its session
// (ADR-20261208174206 §8), once bind has resolved their bindings. A check
// opens no secret: it validates the bindings with a stand-in value.
func (h *Handler) jobCredentials(r *http.Request, acct state.Account, req *agentstore.SandboxJobInput, a *agentstore.SandboxAdmission,
	check bool) *api.Problem {
	var creds []api.SandboxCredential
	defer func() {
		for i := range creds {
			creds[i].Value = ""
		}
	}()
	for _, binding := range req.SecretBindings {
		if binding.Broker == nil {
			continue
		}
		s := h.JobSecrets
		if s == nil || s.Vault == nil || s.Open == nil {
			return api.ErrSandboxJobSecretUnavailable()
		}
		if check {
			creds = append(creds, *binding.SandboxCredential(strings.Repeat("x", api.SandboxCredentialValueMinBytes)))
			continue
		}
		value, _, prob := s.open(r.Context(), acct.ID, binding.BindingID)
		if prob != nil {
			return prob
		}
		creds = append(creds, *binding.SandboxCredential(string(value)))
		clear(value)
	}
	if len(creds) == 0 && req.RegistryCredentials == nil {
		return nil
	}
	caller := credentialCaller{By: sessionCreator(r, acct), Check: check, Registry: req.RegistryCredentials}
	if req.RegistryCredentials != nil {
		// Checked against whoever starts this run, a rerun included.
		caller.RegistryKey, caller.RegistryAccess = registryCredentialAccess(r)
	}
	return h.credentials(r.Context(), acct, creds, caller, a)
}

func (h *Handler) sandboxJobUsesSecrets(ctx context.Context, account, sandbox string) (bool, error) {
	if h.JobSecrets == nil || h.JobSecrets.Vault == nil || sandbox == "" {
		return false, nil
	}
	return h.JobSecrets.Vault.SandboxJobUsesSecrets(ctx, account, sandbox)
}

// CheckJobSandboxAccess blocks external session routes from minting a data
// token or forking a confidential job's session.
func (h *Handler) CheckJobSandboxAccess(ctx context.Context, account, sandbox string) *api.Problem {
	confidential, err := h.sandboxJobUsesSecrets(ctx, account, sandbox)
	if err != nil {
		return api.ErrCapacity("sandbox session authorization is unavailable")
	}
	if confidential {
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Sandbox session is job-managed", "Manage this session through its sandbox job.")
	}
	return nil
}
