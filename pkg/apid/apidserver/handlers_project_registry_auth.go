package apidserver

// Project private-registry credentials (ADR-20261205140000):
//
//	GET    /v1/projects/{slug}/registry-credentials
//	PUT    /v1/projects/{slug}/registry-credentials
//	DELETE /v1/projects/{slug}/registry-credentials?registry=<host>
//
// The same surface as an app's (handlers_registry_auth.go); the project's
// apps pull with these for the hosts they hold no credential of their own
// for. The password is sealed on arrival and never returned or logged.

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/registrycreds"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

// sealRegistryPassword seals a registry password for app and project
// credentials alike: namespace "registry_creds", the registry recipients.
func sealRegistryPassword(password string) ([]byte, *api.Problem) {
	recipients, err := registryCredentialRecipients()
	if err != nil {
		// Apid started without a host.age.pub (or the build domain's
		// recipient its write mode needs); refuse to accept plaintext.
		return nil, api.ErrCapacity("host age recipient not loaded — refusing to seal")
	}
	ciphertext, err := secretbox.SealBytesTo(recipients, "registry_creds", []byte(password), api.MaxRegistryPasswordBytes)
	if err != nil {
		if prob := api.AsProblem(err); prob != nil {
			return nil, prob
		}
		return nil, api.ErrCapacity("could not seal registry credential")
	}
	return ciphertext, nil
}

func (s *server) projectRegistryStore(w http.ResponseWriter) (state.ProjectRegistryCredentialStore, bool) {
	store, ok := s.store.(state.ProjectRegistryCredentialStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("project registry credentials are unavailable"))
	}
	return store, ok
}

func (s *server) listProjectRegistryCredentials(w http.ResponseWriter, r *http.Request, acct state.Account) {
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	store, ok := s.projectRegistryStore(w)
	if !ok {
		return
	}
	rows, err := store.ListProjectRegistryCredentials(r.Context(), acct.ID, project.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list registry credentials"))
		return
	}
	writeJSON(w, http.StatusOK, registrycreds.ListResponse(rows, api.MustLimitsFor(acct.Plan)))
}

func (s *server) setProjectRegistryCredential(w http.ResponseWriter, r *http.Request, acct state.Account) {
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	store, ok := s.projectRegistryStore(w)
	if !ok {
		return
	}
	var req api.PutAppRegistryCredentialRequest
	if err := decodeJSONSized(r, &req, maxRegistryBodyBytes); err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid JSON body"))
		return
	}
	host, prob := s.putProjectRegistryCredential(r.Context(), store, acct, project, req, "api")
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	row, err := store.GetProjectRegistryCredential(r.Context(), acct.ID, project.ID, host)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read back credential"))
		return
	}
	writeJSON(w, http.StatusOK, registrycreds.Response(row))
}

// putProjectRegistryCredential stores one credential on the project and
// records it; via says whether the API or a deploy set it. The password never
// reaches a log or audit record.
func (s *server) putProjectRegistryCredential(ctx context.Context, store state.ProjectRegistryCredentialStore, acct state.Account, project state.Project,
	req api.PutAppRegistryCredentialRequest, via string,
) (string, *api.Problem) {
	host, prob := registrycreds.PutProject(ctx, store, api.MustLimitsFor(acct.Plan), acct.ID, project.ID, req, sealRegistryPassword)
	if prob != nil {
		return "", prob
	}
	s.log.Info("project registry credential set", "project", project.Slug, "account", acct.ID,
		"registry", logsanitize.Field(host), "username", logsanitize.Field(req.Username), "via", via)
	s.audit.Emit(ctx, "project_registry_credential.set", &acct.ID, map[string]any{
		"project_id": project.ID, "registry": host, "username": req.Username, "via": via,
	})
	return host, nil
}

func (s *server) deleteProjectRegistryCredential(w http.ResponseWriter, r *http.Request, acct state.Account) {
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	store, ok := s.projectRegistryStore(w)
	if !ok {
		return
	}
	host, err := normalizeRegistryHost(r.URL.Query().Get("registry"))
	if err != nil {
		api.WriteProblem(w, api.ErrInvalidRegistryHost(err))
		return
	}
	if err := store.DeleteProjectRegistryCredential(r.Context(), acct.ID, project.ID, host); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			prob := api.ErrRegistryCredentialNotFound(host)
			prob.Detail = fmt.Sprintf("no credential stored for registry %q on project %q.", host, project.Slug)
			api.WriteProblem(w, prob)
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not delete registry credential"))
		return
	}
	s.log.Info("project registry credential deleted", "project", project.Slug, "account", acct.ID, "registry", logsanitize.Field(host))
	s.audit.Emit(r.Context(), "project_registry_credential.deleted", &acct.ID, map[string]any{
		"project_id": project.ID, "registry": host,
	})
	w.WriteHeader(http.StatusNoContent)
}
