// Package registrycreds holds apid's private-registry credential rules that
// the app, project and deploy surfaces share (ADR-062, ADR-20261205140000):
// host normalization, the plan gate and quota, sealing, and the credentials
// a project deploy sends for its Compose image services.
package registrycreds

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

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

// NormalizeHost lowercases a registry given as https://<host>[:port], drops
// trailing slashes and rejects a path, query or fragment. Plain http:// and
// a missing scheme are refused: a Basic credential never travels in clear,
// and a bare host could be a typo for another one.
func NormalizeHost(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("registry is required")
	}
	switch {
	case strings.HasPrefix(strings.ToLower(s), "https://"):
		s = s[len("https://"):]
	case strings.HasPrefix(strings.ToLower(s), "http://"):
		return "", errors.New("registry must use https:// (cleartext is not allowed)")
	default:
		return "", errors.New("registry must include explicit https:// prefix")
	}
	s = strings.TrimRight(strings.ToLower(s), "/")
	if strings.ContainsAny(s, "/?#") {
		return "", errors.New("registry contains path/query/fragment")
	}
	return s, nil
}

// Sealer seals a registry password under the registry_creds namespace.
type Sealer func(password string) ([]byte, *api.Problem)

// normalized validates req and returns it with its registry normalized.
func normalized(req api.PutAppRegistryCredentialRequest) (api.PutAppRegistryCredentialRequest, *api.Problem) {
	host, err := NormalizeHost(req.Registry)
	if err != nil {
		return req, api.ErrInvalidRegistryHost(err)
	}
	req.Registry = host
	if prob := req.Validate(); prob != nil {
		return req, prob
	}
	return req, nil
}

// PutProject stores req on the project: the plan must allow registry
// credentials and the project must stay within RegistryCredentialMax (a
// replacement is not new). It returns the normalized host.
func PutProject(ctx context.Context, store state.ProjectRegistryCredentialStore, limits api.Limits, accountID, projectID string, req api.PutAppRegistryCredentialRequest, seal Sealer) (string, *api.Problem) {
	req, prob := normalized(req)
	if prob != nil {
		return "", prob
	}
	if limits.RegistryCredentialMax == 0 {
		return "", api.ErrPlanRegistryCredentialsNotAllowed(limits.Plan)
	}
	n, exists, err := store.ProjectRegistryCredentialQuota(ctx, accountID, projectID, req.Registry)
	if err != nil {
		return "", api.ErrCapacity("could not check registry credential quota")
	}
	if !exists && n >= limits.RegistryCredentialMax {
		return "", api.ErrPlanProjectRegistryCredentialQuota(limits, n)
	}
	sealed, prob := seal(req.Password)
	if prob != nil {
		return "", prob
	}
	if err := store.UpsertProjectRegistryCredential(ctx, accountID, projectID, req.Registry, req.Username, sealed); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return "", api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Project not found", "the project no longer exists")
		}
		return "", api.ErrCapacity("could not persist registry credential")
	}
	return req.Registry, nil
}

// Response renders a project credential without its password.
func Response(row state.ProjectRegistryCredential) api.AppRegistryCredentialResponse {
	resp := api.AppRegistryCredentialResponse{
		Registry:  row.Registry,
		Username:  row.Username,
		CreatedAt: row.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt: row.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if row.LastUsedAt != nil {
		resp.LastUsedAt = row.LastUsedAt.UTC().Format(time.RFC3339)
	}
	return resp
}

// ListResponse renders a project's credentials and its quota.
func ListResponse(rows []state.ProjectRegistryCredential, limits api.Limits) api.AppRegistryCredentialListResponse {
	out := api.AppRegistryCredentialListResponse{Credentials: make([]api.AppRegistryCredentialResponse, 0, len(rows)),
		QuotaMax: limits.RegistryCredentialMax, Count: len(rows)}
	for _, row := range rows {
		out.Credentials = append(out.Credentials, Response(row))
	}
	return out
}

// ParseDeployField reads the registry_credentials multipart field.
func ParseDeployField(r io.Reader) ([]api.PutAppRegistryCredentialRequest, *api.Problem) {
	body, err := io.ReadAll(io.LimitReader(r, api.MaxProjectRegistryCredentialsBytes+1))
	var creds []api.PutAppRegistryCredentialRequest
	if err != nil || len(body) > api.MaxProjectRegistryCredentialsBytes || json.Unmarshal(body, &creds) != nil {
		return nil, api.ErrValidation("registry_credentials must be a bounded list of registry, username and password")
	}
	if len(creds) == 0 {
		return nil, api.ErrValidation("registry_credentials must name at least one registry")
	}
	return creds, nil
}

// Image is one registry image a project deploy pulls.
type Image struct {
	Service string
	Image   string
	Host    string // the host pulls authenticate to (registry-1.docker.io for Docker Hub)
}

// RegistryImages lists the scan's registry images, by service name, skipping
// the services a deploy uploads from the developer's machine. An image that
// does not parse is left out: the scan reports it.
func RegistryImages(workloads []reposcan.Workload, local map[string]string) []Image {
	var out []Image
	for _, w := range workloads {
		if w.Image == "" {
			continue
		}
		if _, ok := local[strings.ToLower(w.Name)]; ok {
			continue
		}
		ref, err := oci.ParseReference(w.Image)
		if err != nil {
			continue
		}
		out = append(out, Image{Service: w.Name, Image: w.Image, Host: ref.APIHost()})
	}
	slices.SortFunc(out, func(a, b Image) int { return strings.Compare(a.Service, b.Service) })
	return out
}

// DeployCredentials validates the credentials a project deploy sent: each
// for a host one of images pulls from, at most one per host, at most
// MaxDeployRegistryCredentials, and only on a plan that allows registry
// credentials. Registries come back normalized.
func DeployCredentials(creds []api.PutAppRegistryCredentialRequest, images []Image, limits api.Limits) ([]api.PutAppRegistryCredentialRequest, *api.Problem) {
	if len(creds) == 0 {
		return nil, nil
	}
	if limits.RegistryCredentialMax == 0 {
		return nil, api.ErrPlanRegistryCredentialsNotAllowed(limits.Plan)
	}
	if len(creds) > api.MaxDeployRegistryCredentials {
		return nil, api.ErrValidation(fmt.Sprintf("a deploy sends at most %d registry credentials; got %d", api.MaxDeployRegistryCredentials, len(creds)))
	}
	hosts := map[string]bool{}
	for _, image := range images {
		hosts[image.Host] = true
	}
	out := make([]api.PutAppRegistryCredentialRequest, 0, len(creds))
	seen := map[string]bool{}
	for _, cred := range creds {
		cred, prob := normalized(cred)
		if prob != nil {
			return nil, prob
		}
		if !hosts[cred.Registry] {
			return nil, api.ErrValidation(fmt.Sprintf("registry credential for %s: no image service of this project pulls from it", cred.Registry))
		}
		if seen[cred.Registry] {
			return nil, api.ErrValidation(fmt.Sprintf("registry credential for %s is sent twice", cred.Registry))
		}
		seen[cred.Registry] = true
		out = append(out, cred)
	}
	return out, nil
}
