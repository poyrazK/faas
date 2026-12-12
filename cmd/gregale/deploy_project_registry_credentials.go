package main

// deploy_project_registry_credentials.go: `gregale deploy --docker-config`
// on a Compose project reads the credential `docker login` stored for each
// registry the project's image: services pull from and sends them with the
// scan and apply (ADR-20261205140000). Gregale checks every image can be
// pulled with them, then stores them on the project, so the apps its deploy
// creates pull with them. Nothing is read without the flag.

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oci"
)

// projectRegistryCredentials reads the Docker config's credential for each
// registry host the Compose project in sourceDir pulls images from, skipping
// the services --local-images uploads. A host without an entry is public.
func projectRegistryCredentials(ctx context.Context, sourceDir string, local []composeLocalImage, configPath string, helper dockerCredentialHelper) ([]api.PutAppRegistryCredentialRequest, error) {
	if configPath == "" {
		return nil, nil
	}
	scan, ok := scanForImagePins(sourceDir)
	if !ok {
		return nil, nil
	}
	uploaded := make(map[string]bool, len(local))
	for _, image := range local {
		uploaded[strings.ToLower(image.service)] = true
	}
	hosts := map[string]string{} // pull host -> one image that uses it
	for _, w := range scan.Workloads {
		if w.Image == "" || uploaded[strings.ToLower(w.Name)] {
			continue
		}
		if ref, err := oci.ParseReference(w.Image); err == nil {
			hosts[ref.APIHost()] = w.Image
		}
	}
	var out []api.PutAppRegistryCredentialRequest
	for _, host := range slices.Sorted(maps.Keys(hosts)) {
		auth, err := dockerConfigRegistryAuth(ctx, configPath, hosts[host], helper)
		var none *dockerNoCredentialsError
		if errors.As(err, &none) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, api.PutAppRegistryCredentialRequest{Registry: "https://" + host, Username: auth.Username, Password: auth.Password})
	}
	if len(out) > api.MaxDeployRegistryCredentials {
		return nil, errors.New("the project pulls from more registries than one deploy can send credentials for; store some with `gregale registry set --project`")
	}
	return out, nil
}

// projectRegistryCredentialsContext makes the next scan and apply send them.
func projectRegistryCredentialsContext(ctx context.Context, sourceDir string, local []composeLocalImage, configPath string) (context.Context, error) {
	creds, err := projectRegistryCredentials(ctx, sourceDir, local, configPath, runDockerCredentialHelper)
	if err != nil {
		return ctx, err
	}
	if !jsonOutput {
		for _, cred := range creds {
			PrintProgress(osStderr, "sending the %s credential from the Docker config; Gregale checks the images with it and saves it to the project", strings.TrimPrefix(cred.Registry, "https://"))
		}
	}
	return api.ContextWithProjectRegistryCredentials(ctx, creds), nil
}
