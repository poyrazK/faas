package builderd

import (
	"encoding/json"

	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/state"
)

// persistedProfileFramework returns the build pipeline selected by the
// profile captured from the exact source archive at enqueue time. A missing,
// malformed, or newer profile is intentionally ignored so legacy deployments
// retain the detector fallback.
func persistedProfileFramework(dep state.Deployment) (Framework, string, bool) {
	profile, ok := persistedProfile(dep)
	if !ok {
		return FrameworkUnknown, "", false
	}
	fw, ok := frameworkprofile.BuildFramework(profile.Framework)
	if !ok {
		return FrameworkUnknown, "", false
	}
	return fw, profile.FrameworkVer, true
}

func persistedProfile(dep state.Deployment) (frameworkprofile.Profile, bool) {
	if len(dep.InferredProfile) == 0 {
		return frameworkprofile.Profile{}, false
	}
	var profile frameworkprofile.Profile
	if err := json.Unmarshal(dep.InferredProfile, &profile); err != nil || profile.Version != frameworkprofile.Version {
		return frameworkprofile.Profile{}, false
	}
	return profile, true
}

func persistedDockerfilePath(dep state.Deployment) (string, bool) {
	profile, ok := persistedProfile(dep)
	if !ok || profile.DockerfilePath == "" {
		return "", false
	}
	return profile.DockerfilePath, true
}

// functionRuntimeFramework selects the builder pipeline from the app's
// explicit function runtime. Runtime is authoritative for functions because a
// valid handler-only source has no framework marker for the detector to read.
func functionRuntimeFramework(app state.App) (Framework, bool) {
	if app.Type != state.AppTypeFunction {
		return FrameworkUnknown, false
	}
	profile, ok := frameworkprofile.ProfileForFunctionRuntime(app.Runtime)
	if !ok {
		return FrameworkUnknown, false
	}
	fw, ok := frameworkprofile.BuildFramework(profile.Framework)
	return fw, ok
}
