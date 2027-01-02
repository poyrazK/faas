package sandboxes

// Project registry credentials for Docker sessions (ADR-20261207161113
// §12): a create request names a project and the registries whose stored
// credentials its Docker Engine pulls with. Each becomes a brokered
// credential without an environment variable: secretd seals the stored
// password to the fleet, guest-init writes the username and the placeholder
// into the Docker config, and the egress proxy swaps the placeholder on the
// registry's hosts. Neither apid nor the guest holds the password.

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ProjectResolver returns the ID of the account's project slug, or a
// problem: not found, or one the caller's key may not reach.
type ProjectResolver func(ctx context.Context, acct state.Account, slug string, key *state.APIKey) (string, *api.Problem)

// registryCredentialRequest is a create request's registry credentials,
// resolved: the project's ID and slug, and the registries to seal.
type registryCredentialRequest struct {
	ProjectID, ProjectSlug string
	Registries             []string
}

// registryCredentialAccess refuses registry credentials to a caller whose
// key lacks the registry-credentials read scope, as listing them would, or
// is an app's key.
func registryCredentialAccess(r *http.Request) (*state.APIKey, *api.Problem) {
	_, key, _ := middleware.AccountFromContext(r)
	if key == nil {
		return nil, nil
	}
	if key.AppID != "" {
		return key, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Registry credentials unavailable to this key",
			"a session's registry credentials need an account or organization key; app keys cannot use them")
	}
	if !slices.ContainsFunc(key.Scopes, func(s string) bool { return slices.Contains(api.ScopesRegistryCredentialsReadSurface, s) }) {
		return key, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Insufficient scope",
			"a session's registry credentials need the registry-credentials read scope, as listing them does")
	}
	return key, nil
}

// registryCredentials checks a create request's registry credentials and
// resolves their project. It returns nil when the request names none.
func (h *Handler) registryCredentials(ctx context.Context, acct state.Account, in *api.SandboxRegistryCredentials, caller credentialCaller,
	a *agentstore.SandboxAdmission) (*registryCredentialRequest, *api.Problem) {
	if in == nil {
		return nil, nil
	}
	if !h.DockerRegistryCredentials || h.SealRegistryCredential == nil || h.ResolveProject == nil {
		return nil, api.ErrSandboxUnsupported("registry_credentials", "registry credentials for Docker sessions are not on for this control plane yet")
	}
	if !a.Docker {
		return nil, api.ErrValidation("registry_credentials go with docker: true; only a session's Docker Engine pulls with them")
	}
	if prob := api.ValidateSandboxRegistryCredentials(in); prob != nil {
		return nil, prob
	}
	if caller.RegistryAccess != nil {
		return nil, caller.RegistryAccess
	}
	slug := strings.TrimSpace(in.Project)
	projectID, prob := h.ResolveProject(ctx, acct, slug, caller.RegistryKey)
	if prob != nil {
		return nil, prob
	}
	return &registryCredentialRequest{ProjectID: projectID, ProjectSlug: slug, Registries: in.Registries}, nil
}

// registryBrokeredHosts are the hosts reg's credentials go to.
func registryBrokeredHosts(reg *registryCredentialRequest) []string {
	if reg == nil {
		return nil
	}
	var hosts []string
	for _, r := range reg.Registries {
		hosts = append(hosts, api.RegistryBrokeredHosts(r)...)
	}
	return hosts
}

// sealRegistryCredentials has secretd seal each registry's stored password
// into set's namespace and returns the sealed credentials and their views.
func (h *Handler) sealRegistryCredentials(ctx context.Context, acct state.Account, reg *registryCredentialRequest, set, by string) (
	[]api.SandboxSealedCredential, []api.SandboxCredentialView, *api.Problem) {
	if reg == nil {
		return nil, nil, nil
	}
	sealed := make([]api.SandboxSealedCredential, 0, len(reg.Registries))
	views := make([]api.SandboxCredentialView, 0, len(reg.Registries))
	for _, registry := range reg.Registries {
		ph, err := api.NewSandboxCredentialPlaceholder()
		if err != nil {
			return nil, nil, api.ErrCapacity("could not draw a credential placeholder")
		}
		valueSealed, username, prob := h.SealRegistryCredential(ctx, acct, reg.ProjectID, registry, set, by)
		if prob != nil {
			return nil, nil, prob
		}
		hosts := api.RegistryBrokeredHosts(registry)
		sealed = append(sealed, api.SandboxSealedCredential{Placeholder: ph, ValueSealed: valueSealed, Hosts: hosts,
			DockerRegistry: registry, DockerUsername: username})
		views = append(views, api.SandboxCredentialView{Registry: registry, Hosts: hosts, Placeholder: ph,
			Source: api.SandboxCredentialSourceProjectPrefix + reg.ProjectSlug})
	}
	return sealed, views, nil
}
