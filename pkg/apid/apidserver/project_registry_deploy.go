package apidserver

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/registrycreds"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

// checkProjectRegistryImages runs at a project deploy's plan and apply
// (ADR-20261205140000). It validates the credentials the deploy sent, leaving
// them normalized on req, and asks secretd to resolve every registry image
// with the credential its pull would use. A refused or missing image refuses
// the deploy before anything changes; without a configured secretd check, or
// when secretd cannot answer, the deploy goes on as before.
func (s *server) checkProjectRegistryImages(ctx context.Context, acct state.Account, req *scanPlanRequest, workloads []reposcan.Workload, limits api.Limits) *api.Problem {
	images := registrycreds.RegistryImages(workloads, req.LocalImages)
	creds, prob := registrycreds.DeployCredentials(req.RegistryCredentials, images, limits)
	if prob != nil {
		return prob
	}
	req.RegistryCredentials = creds
	if s.registryChecker == nil || len(images) == 0 {
		return nil
	}
	if len(images) > registrycreds.MaxCheckImages {
		images = images[:registrycreds.MaxCheckImages]
	}
	check := registrycreds.CheckRequest{AccountID: acct.ID, Credentials: creds}
	apps := map[string]string{}
	if project, err := s.store.ProjectBySlug(ctx, acct.ID, req.ProjectSlug); err == nil {
		check.ProjectID = project.ID
		apps = s.productionWorkloadApps(ctx, acct, project, req.Environment)
	}
	for _, image := range images {
		check.Images = append(check.Images, registrycreds.CheckImage{Image: image, AppID: apps[image.Service]})
	}
	results, err := s.registryChecker.CheckImages(ctx, check)
	if err != nil {
		s.log.Warn("project deploy: registry image check unavailable", slog.String("project", req.ProjectSlug), slog.String("err", err.Error()))
		return nil
	}
	return registrycreds.Refusal(images, results, req.ProjectSlug)
}

// configureRegistryCheck dials secretd with the registry-check leaf. Without
// it (secretd off, or the leaf not issued yet) project deploys skip the check.
func (s *server) configureRegistryCheck(ctx context.Context, getenv func(string) string) error {
	checker, err := registrycreds.DialChecker(ctx, registrycreds.DialConfig{
		Target: getenv("FAAS_APID_SECRETD_TARGET"), CertPath: getenv("FAAS_APID_REGISTRY_CHECK_TLS_CERT_PATH"),
		KeyPath: getenv("FAAS_APID_REGISTRY_CHECK_TLS_KEY_PATH"), CAPath: getenv("FAAS_APID_SECRETD_TLS_CA_PATH"),
	})
	if err != nil || checker == nil {
		return err
	}
	s.registryChecker = checker
	return nil
}

// configureSandboxGroupCredentials dials secretd with the
// sandbox-credentials leaf (ADR-20261208174206 §4). Without it (secretd off,
// or the leaf not issued yet) sessions refuse secret group credentials.
func (s *server) configureSandboxGroupCredentials(ctx context.Context, getenv func(string) string) error {
	sealer, err := sandboxes.DialGroupSealer(ctx, sandboxes.GroupSealerConfig{
		Target: getenv("FAAS_APID_SECRETD_TARGET"), CertPath: getenv("FAAS_APID_SANDBOX_CREDENTIALS_TLS_CERT_PATH"),
		KeyPath: getenv("FAAS_APID_SANDBOX_CREDENTIALS_TLS_KEY_PATH"), CAPath: getenv("FAAS_APID_SECRETD_TLS_CA_PATH"),
	})
	if err != nil || sealer == nil {
		return err
	}
	s.sandboxGroupSealer.Store(&sealer.Group)
	s.sandboxRegistrySealer.Store(&sealer.Registry)
	return nil
}

// configureA2ACredentials dials secretd with the a2a-credentials leaf
// (ADR-20261218143724 amendment 14). Without it, outside agents whose
// credential is a secret group value refuse their tasks.
func (s *server) configureA2ACredentials(ctx context.Context, getenv func(string) string) error {
	open, err := agents.DialA2ACredentials(ctx, agents.A2ACredentialsConfig{
		Target: getenv("FAAS_APID_SECRETD_TARGET"), CertPath: getenv("FAAS_APID_A2A_CREDENTIALS_TLS_CERT_PATH"),
		KeyPath: getenv("FAAS_APID_A2A_CREDENTIALS_TLS_KEY_PATH"), CAPath: getenv("FAAS_APID_SECRETD_TLS_CA_PATH"),
	})
	if err != nil || open == nil {
		return err
	}
	s.a2aCredentialOpener.Store(&open)
	return nil
}

// sandboxRegistryProject resolves the project a Docker session's registry
// credentials come from (ADR-20261207161113 §12). A key limited to other
// projects sees it as missing.
func (s *server) sandboxRegistryProject(ctx context.Context, acct state.Account, slug string, key *state.APIKey) (string, *api.Problem) {
	project, err := s.store.ProjectBySlug(ctx, acct.ID, slug)
	if errors.Is(err, state.ErrNotFound) || err == nil && key != nil && key.ProjectLimited && !slices.Contains(key.ProjectIDs, project.ID) {
		return "", projectNotFound(slug)
	}
	if err != nil {
		return "", api.ErrCapacity("could not load project")
	}
	return project.ID, nil
}

// productionWorkloadApps maps workload names to the production apps whose
// own credentials their pulls would use. Another environment's apps are
// left out: the check then uses the project's credentials, as those apps'
// pulls do unless they hold their own.
func (s *server) productionWorkloadApps(ctx context.Context, acct state.Account, project state.Project, environment string) map[string]string {
	out := map[string]string{}
	if !reconcileProductionEnvironment(environment) {
		return out
	}
	apps, err := s.store.AppsForProject(ctx, acct.ID, project.ID)
	if err != nil {
		return out
	}
	for _, app := range apps {
		if app.WorkloadName != "" && app.DeletedAt == nil {
			out[app.WorkloadName] = app.ID
		}
	}
	return out
}

// storeDeployRegistryCredentials saves the credentials a deploy sent on its
// project, after the check passed and before any service changes.
func (s *server) storeDeployRegistryCredentials(ctx context.Context, acct state.Account, project state.Project, creds []api.PutAppRegistryCredentialRequest) *api.Problem {
	if len(creds) == 0 {
		return nil
	}
	store, ok := s.store.(state.ProjectRegistryCredentialStore)
	if !ok {
		return api.ErrCapacity("project registry credentials are unavailable")
	}
	for _, cred := range creds {
		cred.Registry = "https://" + cred.Registry
		if _, prob := s.putProjectRegistryCredential(ctx, store, acct, project, cred, "deploy"); prob != nil {
			return prob
		}
	}
	return nil
}
