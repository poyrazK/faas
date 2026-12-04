package main

// deploy_atomic_image_pins.go resolves the Compose `image:` tags of an atomic
// project release to digests before the scan (ADR-20261019120004
// amendment 1). The server binds the pins into the plan token and deploys
// them, so a tag that moves between the plan and the cutover changes
// nothing. apid never contacts registries itself.

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/reposcan"
)

// atomicImageResolver reads the digest a tag names.
type atomicImageResolver interface {
	ResolveImage(context.Context, string, *oci.BasicAuth) (oci.ImageResolution, error)
}

// atomicImageCredentials returns the registry credentials for an image, or
// nil to read it anonymously.
type atomicImageCredentials func(ctx context.Context, image string) *oci.BasicAuth

// resolveAtomicImagePins pins every registry image tag in the Compose project
// at root. Digest references and the services --local-images uploads need no
// pin.
func resolveAtomicImagePins(ctx context.Context, root string, local map[string]bool, resolver atomicImageResolver, creds atomicImageCredentials) (map[string]api.ProjectImagePin, error) {
	scan, ok := scanForImagePins(root)
	if !ok {
		// The server scans the upload and explains a project it cannot
		// read; a source-only release needs no pins.
		return nil, nil
	}
	pins := map[string]api.ProjectImagePin{}
	seen := make(map[string]bool, len(scan.Workloads))
	workloads := append([]reposcan.Workload(nil), scan.Workloads...)
	sort.Slice(workloads, func(i, j int) bool { return workloads[i].Name < workloads[j].Name })
	for _, w := range workloads {
		name := strings.ToLower(w.Name)
		if seen[name] && w.Image != "" {
			return nil, fmt.Errorf("atomic image releases need unique service names; %q appears twice", w.Name)
		}
		seen[name] = true
		if w.Image == "" || api.ValidDeploymentImage(w.Image) || local[strings.ToLower(w.Name)] {
			continue
		}
		if len(pins) >= api.MaxProjectImagePins {
			return nil, fmt.Errorf("the project has more than %d image tags; reference some images by digest", api.MaxProjectImagePins)
		}
		resolveCtx, cancel := context.WithTimeout(ctx, time.Duration(api.OCIPullTimeoutSeconds)*time.Second)
		res, err := resolver.ResolveImage(resolveCtx, w.Image, creds(resolveCtx, w.Image))
		cancel()
		if err != nil {
			return nil, fmt.Errorf("service %q: could not pin %s to a digest: %w; run `docker login` for its registry, pass --docker-config, or reference the image by digest", w.Name, w.Image, err)
		}
		pin := res.SourceReference
		if pin == "" {
			pin = res.Reference
		}
		if !api.ValidDeploymentImage(pin) {
			return nil, fmt.Errorf("service %q: %s resolved to %q, which is not a digest reference", w.Name, w.Image, pin)
		}
		pins[w.Name] = api.ProjectImagePin{Image: w.Image, Digest: pin}
	}
	return pins, nil
}

func scanForImagePins(root string) (reposcan.Result, bool) {
	scan, err := reposcan.Scan(os.DirFS(root))
	return scan, err == nil
}

// atomicImagePinsContext makes the scan and apply of an atomic release send
// the pins of every image tag in sourceDir.
func atomicImagePinsContext(ctx context.Context, sourceDir string, localImages []composeLocalImage, dockerConfig string) (context.Context, error) {
	local := make(map[string]bool, len(localImages))
	for _, image := range localImages {
		local[strings.ToLower(image.service)] = true
	}
	resolver := oci.NewRegistryClient(oci.WithHTTPClient(oci.NewEgressHTTPClient()))
	pins, err := resolveAtomicImagePins(ctx, sourceDir, local, resolver, dockerConfigImageCredentials(dockerConfig))
	if err != nil {
		return ctx, err
	}
	if !jsonOutput {
		for _, name := range slices.Sorted(maps.Keys(pins)) {
			PrintProgress(osStderr, "pinned %s to %s", pins[name].Image, pins[name].Digest)
		}
	}
	return api.ContextWithProjectImagePins(ctx, pins), nil
}

// dockerConfigImageCredentials reads image credentials from a Docker config:
// the --docker-config path, else ~/.docker when it exists. An image with no
// credentials there is read anonymously, as a public image.
func dockerConfigImageCredentials(configPath string) atomicImageCredentials {
	if configPath == "" {
		configPath = "~/.docker"
	}
	return func(ctx context.Context, image string) *oci.BasicAuth {
		cred, err := dockerConfigRegistryAuth(ctx, configPath, image, runDockerCredentialHelper)
		if err != nil || cred == nil {
			return nil
		}
		return &oci.BasicAuth{Username: cred.Username, Password: cred.Password}
	}
}
