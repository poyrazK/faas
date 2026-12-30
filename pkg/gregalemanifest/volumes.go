package gregalemanifest

import (
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
)

// VolumeMount is a named volume an app or a function reads
// (ADR-20261228093500 §1). A deployment keeps the version it started with.
type VolumeMount struct {
	// Volume is the volume's name or ID, and Path where its files appear.
	Volume string `yaml:"volume"`
	Path   string `yaml:"path"`
	// Version pins a stored version. Without it each deploy takes the newest.
	Version string `yaml:"version,omitempty"`
}

// AppVolumes is the API's form of a volumes block.
func AppVolumes(mounts []VolumeMount) []api.AppVolumeAttach {
	out := make([]api.AppVolumeAttach, len(mounts))
	for i, m := range mounts {
		out[i] = api.AppVolumeAttach{Volume: m.Volume, MountPath: m.Path, Version: m.Version}
	}
	return out
}

func validateVolumes(mounts []VolumeMount) error {
	if detail := api.AppVolumesProblem(AppVolumes(mounts)); detail != "" {
		return errors.New("volumes: " + detail)
	}
	return nil
}
