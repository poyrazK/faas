package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
)

const ProjectAddServicesHeader = "Project-Add-Services"

// ProjectReleaseAddition binds the planned source-owned settings of a new
// service. AppID is assigned only when the durable attempt reserves the app.
type ProjectReleaseAddition struct {
	AppID       string `json:"app_id,omitempty"`
	Slug        string `json:"slug"`
	RootDir     string `json:"root_dir"`
	Fingerprint string `json:"fingerprint"`
}

func ProjectReleaseAdditionsPolicyID(additions []ProjectReleaseAddition) string {
	policy := append([]ProjectReleaseAddition(nil), additions...)
	for i := range policy {
		policy[i].AppID = ""
	}
	data, _ := json.Marshal(policy)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// ProjectSafeReleasePolicyID excludes progress and physical reservation IDs.
func ProjectSafeReleasePolicyID(safe *ProjectSafeRelease) string {
	if safe == nil {
		return ""
	}
	identity := safe.PreviousReleaseID
	if safe.AddServices {
		identity += ":add-services:" + ProjectReleaseAdditionsPolicyID(safe.Additions)
	}
	if safe.Verification != nil {
		identity += ":" + ProjectReleaseVerificationPolicyID(safe.Verification)
	}
	if safe.Configuration != nil {
		identity += ":" + ProjectReleaseConfigurationPolicyID(safe.Configuration)
	}
	if safe.ReleaseCommand != nil {
		identity += ":backward-compatible-migration"
	}
	if safe.Worker != nil {
		identity += ":" + ProjectReleaseWorkerPolicyID(safe.Worker)
	}
	if len(safe.ImagePins) > 0 {
		identity += ":image-pins:" + ProjectReleaseImagePinsPolicyID(safe.ImagePins)
	}
	return identity
}

// ProjectReleaseImagePinsPolicyID hashes an atomic release's tag pins, so the
// plan token binds the digests the CLI resolved. Workload names are matched
// case-insensitively, as everywhere in a project release.
func ProjectReleaseImagePinsPolicyID(pins map[string]ProjectImagePin) string {
	lower := make(map[string]ProjectImagePin, len(pins))
	for name, pin := range pins {
		lower[strings.ToLower(name)] = pin
	}
	data, _ := json.Marshal(lower) // map keys marshal sorted
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

type projectAddServicesKey struct{}

func ContextWithProjectServiceAdditions(ctx context.Context) context.Context {
	if projectSafeReleaseMode(ctx) == "" {
		ctx = ContextWithProjectSafeRelease(ctx)
	}
	return context.WithValue(ctx, projectAddServicesKey{}, true)
}

func projectServiceAdditionsRequested(ctx context.Context) bool {
	requested, _ := ctx.Value(projectAddServicesKey{}).(bool)
	return requested
}
