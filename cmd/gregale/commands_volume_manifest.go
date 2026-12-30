package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

// appVolumesClient changes the named volumes an app reads
// (ADR-20261228093500).
type appVolumesClient interface {
	AppVolumes(ctx context.Context, slug string) (api.AppVolumeList, error)
	PutAppVolumes(ctx context.Context, slug string, req api.PutAppVolumesRequest) (api.AppVolumeList, error)
}

// deployManifestVolumes applies gregale.yaml `volumes:` before the deployment
// is created, which fixes the versions it reads. The volumes belong to the
// app in every environment, so only a production deploy changes them.
func deployManifestVolumes(ctx context.Context, client appVolumesClient, slug, cwd, environment string) error {
	if strings.TrimSpace(environment) != "" {
		return nil
	}
	manifest, present, err := gregalemanifest.Load(cwd)
	if err != nil || !present || manifest == nil || manifest.Volumes == nil {
		return err
	}
	if err := manifest.Validate(); err != nil {
		return err
	}
	return applyAppVolumes(ctx, client, slug, manifest.Volumes)
}

// applyAppVolumes brings an app to the declared volumes; nil leaves them alone.
func applyAppVolumes(ctx context.Context, client appVolumesClient, slug string, mounts []gregalemanifest.VolumeMount) error {
	if mounts == nil {
		return nil
	}
	current, err := client.AppVolumes(ctx, slug)
	if err != nil {
		var remote *api.APIError
		if len(mounts) == 0 && errors.As(err, &remote) && remote.Problem.Code == api.CodeAppVolumesUnavailable {
			return nil // nothing to remove where apps have no volumes
		}
		return fmt.Errorf("read the volumes of %s: %w", slug, err)
	}
	want := gregalemanifest.AppVolumes(mounts)
	if appVolumesEqual(current.Volumes, want) {
		return nil
	}
	if _, err := client.PutAppVolumes(ctx, slug, api.PutAppVolumesRequest{Volumes: want}); err != nil {
		return fmt.Errorf("set the volumes of %s: %w", slug, err)
	}
	return nil
}

func appVolumesEqual(current []api.AppVolume, want []api.AppVolumeAttach) bool {
	if len(current) != len(want) {
		return false
	}
	for i, c := range current {
		if w := want[i]; w.Volume != c.Name && w.Volume != c.VolumeID || w.MountPath != c.MountPath || w.Version != c.Version {
			return false
		}
	}
	return true
}
