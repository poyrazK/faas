package imaged

import (
	"slices"

	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/state"
)

// applySourceBuildProcess applies a built service's frozen Compose user,
// working_dir and stop contract (ADR-20261022160000) to the built image's
// config, as a prebuilt image's overrides are applied. The entrypoint is
// not applied here: the scan folded it into the service's start command.
func applySourceBuildProcess(config oci.Config, dep state.Deployment) oci.Config {
	profile, ok := persistedProfile(dep)
	if !ok || profile.BuildProcess == nil {
		return config
	}
	process := profile.BuildProcess
	if process.User != "" {
		config.User = process.User
	}
	if process.WorkingDir != "" {
		config.WorkingDir = process.WorkingDir
	}
	if process.StopSignal != "" {
		config.StopSignal = process.StopSignal
	}
	if process.StopGracePeriodS != nil {
		config.StopGracePeriodS = *process.StopGracePeriodS
	}
	return config
}

// applyUploadedImageCommand applies an uploaded image's frozen Compose
// command and entrypoint (ADR-20261130140000 amendment 1) the way
// applyComposeProcess does for a pulled image: a command replaces CMD, and an
// entrypoint replaces ENTRYPOINT and drops the image CMD.
func applyUploadedImageCommand(config oci.Config, dep state.Deployment) (oci.Config, error) {
	profile, ok := persistedProfile(dep)
	if !ok || profile.UploadedImage == nil {
		return config, nil
	}
	command, err := frameworkprofile.ImageCommandFromProfile(dep.InferredProfile)
	if err != nil || command == nil {
		return config, err
	}
	if command.Cmd != nil {
		config.Cmd = slices.Clone(command.Cmd)
	}
	if command.Process != nil && command.Process.Entrypoint != nil {
		config.Entrypoint = slices.Clone(*command.Process.Entrypoint)
		config.Cmd = slices.Clone(command.Cmd)
	}
	return config, nil
}
