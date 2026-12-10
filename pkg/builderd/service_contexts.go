package builderd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// Service build contexts (ADR-20261209221722). A build whose image other
// services of its project read keeps its OCI archive in object storage; a
// build that reads one stages that archive on its builder drive, where the
// guest unpacks it as an OCI layout.

// errServiceImageUnavailable fails a build whose service context has no
// stored image to read.
var errServiceImageUnavailable = errors.New("service image unavailable")

// buildOnly reports a deployment that ends once its image is kept: nothing
// images or runs it (ADR-20261209221722 amendment 2).
func buildOnly(app state.App, dep state.Deployment) bool {
	options := declaredDockerfileBuild(app, dep)
	return options != nil && options.BuildOnly
}

// exportBuildImage stores the build's OCI archive when its options ask for it.
func (b *Builderd) exportBuildImage(ctx context.Context, app state.App, dep state.Deployment, layerPath string) error {
	if options := declaredDockerfileBuild(app, dep); options == nil || (!options.ExportImage && !options.BuildOnly) {
		return nil
	}
	if b.sourceStorage == nil {
		return errors.New("keeping a built image for other services needs object storage")
	}
	f, err := os.Open(layerPath) //nolint:forbidigo // the build's own export or cache artifact, the path CompleteBuild records
	if err != nil {
		return fmt.Errorf("open built image: %w", err)
	}
	defer func() { _ = f.Close() }()
	if err := b.sourceStorage.Put(ctx, storagekey.AppBuildImage(app.Slug, dep.ID), f); err != nil {
		return fmt.Errorf("store built image: %w", err)
	}
	return nil
}

// fetchServiceContextImages downloads the stored image of each service
// context in options, by its index, from the deployment the build's gate
// pinned. cleanup removes the downloads.
func (b *Builderd) fetchServiceContextImages(ctx context.Context, options *api.DockerfileBuildOptions, gate *state.BuildDependencyGate, dir string) (archives map[int]string, cleanup func(), err error) {
	cleanup = func() {
		for _, path := range archives {
			_ = os.Remove(path)
		}
	}
	if len(options.ServiceContexts()) == 0 {
		return nil, cleanup, nil
	}
	if b.sourceStorage == nil {
		return nil, cleanup, fmt.Errorf("%w: reading another service's image needs object storage", errServiceImageUnavailable)
	}
	archives = map[int]string{}
	for i, c := range options.Contexts {
		if c.Service == "" {
			continue
		}
		key, err := b.serviceImageKey(ctx, c.Service, gate)
		if err != nil {
			cleanup()
			return nil, func() {}, err
		}
		path, err := b.downloadServiceImage(ctx, key, dir)
		if err != nil {
			cleanup()
			return nil, func() {}, fmt.Errorf("build context %s (service %s): %w", c.Name, c.Service, err)
		}
		archives[i] = path
	}
	return archives, cleanup, nil
}

// serviceImageKey is the stored image of the deployment the gate pinned for
// service.
func (b *Builderd) serviceImageKey(ctx context.Context, service string, gate *state.BuildDependencyGate) (string, error) {
	if gate != nil {
		for _, pin := range gate.Dependencies {
			if pin.Kind != state.DependencyPinImage || !strings.EqualFold(pin.Service, service) {
				continue
			}
			dep, err := b.store.DeploymentByID(ctx, pin.DeploymentID)
			if err != nil {
				return "", fmt.Errorf("load deployment of service %s: %w", service, err)
			}
			app, err := state.AppForDeployment(ctx, b.store, dep)
			if err != nil {
				return "", fmt.Errorf("load app of service %s: %w", service, err)
			}
			return storagekey.AppBuildImage(app.Slug, dep.ID), nil
		}
	}
	return "", fmt.Errorf("%w: service %s was not built before this build; deploy the project again", errServiceImageUnavailable, service)
}

func (b *Builderd) downloadServiceImage(ctx context.Context, key, dir string) (string, error) {
	rc, err := b.sourceStorage.Get(ctx, key)
	if storage.IsNotFound(err) {
		return "", fmt.Errorf("%w: its build kept no image; deploy that service again", errServiceImageUnavailable)
	}
	if err != nil {
		return "", fmt.Errorf("fetch service image: %w", err)
	}
	defer func() { _ = rc.Close() }()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("service image dir: %w", err)
	}
	f, err := os.CreateTemp(dir, ".service-image-*.tar")
	if err != nil {
		return "", fmt.Errorf("service image temp: %w", err)
	}
	n, err := io.Copy(f, io.LimitReader(rc, api.DockerfileBuildServiceImageMaxBytes+1))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil && n > api.DockerfileBuildServiceImageMaxBytes {
		err = fmt.Errorf("%w: the image is larger than %d bytes", errServiceImageUnavailable, api.DockerfileBuildServiceImageMaxBytes)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
