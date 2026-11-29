package sandboxes

// Secrets and a git source on create (ADR-20261129120000 §1, §2). Secrets
// are sealed as one runtime seal-domain envelope bound to the account; the
// session keeps only their names readable. A source names a GitHub
// repository and ref that agentd fetches through githubd; the store fixes
// the installation at admission.

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// SealSecrets seals a session's secrets for vmmd, bound to the account.
type SealSecrets func(accountID string, secrets map[string]string) ([]byte, *api.Problem)

var (
	secretName       = regexp.MustCompile(api.SecretKeyPattern)
	sourceRepository = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}/[A-Za-z0-9._-]{1,100}$`)
	// sourceRef is a branch, tag or commit as git allows them in a URL
	// path: no spaces, no "..", no leading "-" or "/".
	sourceRef = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/+-]{0,254}$`)
)

// reservedSecretPrefixes are names the platform sets in a session.
var reservedSecretPrefixes = []string{"GREGALE_", "FAAS_"}

// validSecrets checks and seals the secrets of a create request.
func (h *Handler) validSecrets(acctID string, a *agentstore.SandboxAdmission, secrets map[string]string) *api.Problem {
	if len(secrets) == 0 {
		return nil
	}
	if h.SealSecrets == nil {
		return api.ErrSandboxUnsupported("secrets", "session secrets are not on for this control plane yet; set them with PUT /v1/sandboxes/{id}/env once the session runs")
	}
	if len(secrets) > api.SandboxSecretsMax {
		return api.ErrValidation(fmt.Sprintf("secrets takes at most %d names (SandboxSecretsMax); got %d", api.SandboxSecretsMax, len(secrets)))
	}
	total := 0
	for name, value := range secrets {
		switch {
		case len(name) > api.MaxSecretKeyLen || !secretName.MatchString(name):
			return api.ErrValidation(fmt.Sprintf("secret name %q must match %s", name, api.SecretKeyPattern))
		case slices.ContainsFunc(reservedSecretPrefixes, func(p string) bool { return strings.HasPrefix(name, p) }):
			return api.ErrValidation(fmt.Sprintf("secret name %q is reserved: names starting with GREGALE_ or FAAS_ are the platform's", name))
		case len(value) > api.SandboxSecretValueMaxBytes:
			return api.ErrValidation(fmt.Sprintf("secret %s is %d bytes; at most %d (SandboxSecretValueMaxBytes)", name, len(value), api.SandboxSecretValueMaxBytes))
		case strings.ContainsRune(value, 0):
			return api.ErrValidation(fmt.Sprintf("secret %s must not contain NUL characters", name))
		}
		total += len(name) + len(value)
	}
	if total > api.SandboxSecretsTotalMaxBytes {
		return api.ErrValidation(fmt.Sprintf("secrets are %d bytes together; at most %d (SandboxSecretsTotalMaxBytes)", total, api.SandboxSecretsTotalMaxBytes))
	}
	sealed, prob := h.SealSecrets(acctID, secrets)
	if prob != nil {
		return prob
	}
	names := make([]string, 0, len(secrets))
	for name := range secrets {
		names = append(names, name)
	}
	slices.Sort(names)
	a.SecretsSealed, a.SecretNames = sealed, names
	return nil
}

// validSource checks a create request's git source. It runs after
// validShape, so a.Kind is set.
func (h *Handler) validSource(a *agentstore.SandboxAdmission, in *api.SandboxSource) *api.Problem {
	if in == nil {
		return nil
	}
	owner, name, _ := strings.Cut(in.Repository, "/")
	switch {
	case !h.Source:
		return api.ErrSandboxUnsupported("source", "git sources are not on for this control plane yet; upload the repository with workspace:hydrate")
	case !sourceRepository.MatchString(in.Repository) || owner == "." || owner == ".." || name == "." || name == "..":
		return api.ErrValidation("source.repository must be a GitHub repository as owner/name")
	case in.Ref != "" && (!sourceRef.MatchString(in.Ref) || strings.Contains(in.Ref, "..") || strings.HasSuffix(in.Ref, "/") ||
		strings.HasSuffix(in.Ref, ".lock")):
		return api.ErrValidation("source.ref must be a branch, tag or commit SHA")
	case in.InstallationID < 0:
		return api.ErrValidation("source.installation_id must be a GitHub installation ID, or omitted")
	case in.Commit != "":
		return api.ErrValidation("source.commit is what the session got; name a commit as source.ref")
	case a.Kind != api.SandboxKindEphemeral:
		return api.ErrValidation("source starts ephemeral sessions only; a persistent session keeps its files on its volume")
	case a.WorkspaceSnapshotID != "":
		return api.ErrValidation("name one of source and snapshot_id: both fill /workspace")
	case a.Task != nil:
		return api.ErrValidation("a sandbox task takes no source")
	}
	ref := in.Ref
	if isCommitSHA(ref) {
		ref = strings.ToLower(ref)
	}
	a.Source = &agentstore.SandboxSource{Repository: in.Repository, Ref: ref, InstallationID: in.InstallationID}
	return nil
}

// isCommitSHA reports a full 40-character hex commit SHA.
func isCommitSHA(ref string) bool {
	if len(ref) != 40 {
		return false
	}
	for _, c := range strings.ToLower(ref) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
