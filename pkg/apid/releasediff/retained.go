package releasediff

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func compareRetained(out api.ReleaseDiff, in Inputs) api.ReleaseDiff {
	prior := in.Retained
	out.RetainedBaseline = &api.ReleaseDiffRetainedBaseline{
		Release: api.ReleaseDiffSide{
			DeploymentID: prior.DeploymentID, Revision: prior.Revision,
			CreatedAt: prior.CreatedAt.UTC().Format(time.RFC3339), Commit: prior.CommitSHA,
		},
		RuntimeFields:       []string{},
		UnavailableSections: []string{"dependencies", "api_contract", "route_policy", "feature_flags", "database", "bindings"},
	}
	out.Code = retainedCode(prior, in.To)
	if !bothRecorded(prior.CommitSHA, in.To.CommitSHA) && !bothRecorded(prior.SourceSHA256, in.To.SourceSHA256) &&
		!bothRecorded(prior.ImageDigest, in.To.ImageDigest) {
		out.RetainedBaseline.UnavailableSections = append(out.RetainedBaseline.UnavailableSections, "code")
	}
	out.Config = config(in)
	if !out.Config.Known {
		out.RetainedBaseline.UnavailableSections = append(out.RetainedBaseline.UnavailableSections, "config")
	}
	out.Dependencies.Note = "The baseline build evidence was not retained."
	for _, field := range retainedRuntimeFields(prior, in.To) {
		out.RetainedBaseline.RuntimeFields = append(out.RetainedBaseline.RuntimeFields, field.Field)
		if field.From != field.To {
			out.Runtime = append(out.Runtime, field)
		}
	}
	out.Summary = Summary(out)
	return out
}

func retainedCode(prior *state.ProjectActivationBaselineSnapshot, to state.Deployment) api.ReleaseDiffCode {
	out := api.ReleaseDiffCode{FromCommit: prior.CommitSHA, ToCommit: to.CommitSHA}
	out.ImageChanged = bothRecorded(prior.ImageDigest, to.ImageDigest) && prior.ImageDigest != to.ImageDigest
	out.Changed = out.ImageChanged ||
		bothRecorded(prior.CommitSHA, to.CommitSHA) && prior.CommitSHA != to.CommitSHA ||
		bothRecorded(prior.SourceSHA256, to.SourceSHA256) && prior.SourceSHA256 != to.SourceSHA256
	return out
}

func bothRecorded(a, b string) bool { return a != "" && b != "" }

func retainedRuntimeFields(prior *state.ProjectActivationBaselineSnapshot, to state.Deployment) []api.ReleaseDiffField {
	fields := []api.ReleaseDiffField{
		{Field: "kind", From: string(prior.Kind), To: string(to.Kind)},
		{Field: "port", From: portText(prior.Port), To: portText(to.OverridePort)},
		{Field: "min_instances", From: strconv.Itoa(prior.MinInstances), To: strconv.Itoa(to.MinInstances)},
		{Field: "env_override_keys", From: strings.Join(slices.Sorted(slices.Values(prior.EnvOverrideKeys)), ","), To: strings.Join(jsonKeys(to.OverrideEnv), ",")},
	}
	if prior.HasBuildArtifact && !buildEvidenceMissing(to) {
		fields = slices.Insert(fields, 1, api.ReleaseDiffField{Field: "runtime_base", From: prior.RuntimeBase, To: to.RuntimeBase})
	}
	return fields
}
