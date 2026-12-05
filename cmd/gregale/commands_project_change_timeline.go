package main

import (
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func printProjectReleaseChangeTimeline(page *api.ProjectReleaseChangeTimeline, activationID string, kind api.ProjectReleaseChangeKind) {
	if page.Through != nil {
		_, _ = fmt.Fprintf(osStdout, "Changes since activation %s · Through %s\n", activationID, page.Through.Format(time.RFC3339Nano))
	} else {
		_, _ = fmt.Fprintln(osStdout, "Release change timeline")
	}
	for _, source := range page.Sources {
		_, _ = fmt.Fprintf(osStdout, "  %s · Evidence %s", source.Kind, projectImpactEvidenceLabel(source.Coverage))
		if source.Coverage == api.ProjectReleaseImpactPartial && source.AvailableFrom != nil {
			_, _ = fmt.Fprintf(osStdout, " · History available from %s", source.AvailableFrom.Format(time.RFC3339Nano))
		}
		_, _ = fmt.Fprintln(osStdout)
	}
	if len(page.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No recorded changes on this page.")
	}
	batches := make(map[string]api.ProjectReleaseGatewayEditBatch, len(page.GatewayPolicies))
	for _, batch := range page.GatewayPolicies {
		batches[batch.ID] = batch
	}
	if page.RuntimeConfigAdoption != nil {
		printProjectReleaseConfigAdoption(page.RuntimeConfigAdoption)
	}
	if page.WorkloadConfigAdoption != nil {
		printWorkloadConfigAdoption(page.WorkloadConfigAdoption)
	}
	if page.WorkloadConfig != nil {
		_, _ = fmt.Fprintln(osStdout, "Workload configuration net changes")
		for _, workload := range page.WorkloadConfig.Workloads {
			_, _ = fmt.Fprintf(osStdout, "  %s · Evidence %s\n", workload.AppSlug, projectImpactEvidenceLabel(workload.Coverage))
			printWorkloadConfigKeys(workload)
		}
	}
	if page.EffectiveConfig != nil {
		printProjectReleaseEffectiveConfig(page.EffectiveConfig)
	}
	for _, row := range page.Items {
		at := row.RecordedAt.Format(time.RFC3339Nano)
		switch {
		case row.Activation != nil:
			item := row.Activation
			_, _ = fmt.Fprintln(osStdout, projectActivationLine(item.Activation))
			printProjectActivationWorkloadChanges(item.Workloads, item.Activation.ID, false)
			if item.Impact != nil {
				printProjectReleaseImpact(item.Impact, item.Workloads)
			}
		case row.Config != nil:
			_, _ = fmt.Fprintf(osStdout, "%s · Environment configuration version %d\n", at, row.Config.Version)
			printProjectReleaseConfigChanges(row.Config.Changes, row.Config.Coverage)
		case row.WorkloadConfig != nil:
			change := row.WorkloadConfig
			_, _ = fmt.Fprintf(osStdout, "%s · %s workload configuration revision %d · Evidence %s\n", at, change.AppSlug, change.ToRevision, projectImpactEvidenceLabel(change.Coverage))
			printWorkloadConfigKeys(*change)
		case row.Flag != nil:
			_, _ = fmt.Fprintf(osStdout, "%s · Feature flag version %d", at, row.Flag.Version)
			if row.Flag.RestoredFrom != 0 {
				_, _ = fmt.Fprintf(osStdout, " · Restored from version %d", row.Flag.RestoredFrom)
			}
			_, _ = fmt.Fprintln(osStdout)
			for _, line := range releaseDiffFeatureFlagLines(&row.Flag.Diff) {
				_, _ = fmt.Fprintln(osStdout, "    "+line)
			}
		case row.Gateway != nil:
			printProjectGatewayEdit(*row.Gateway)
			if batch, ok := batches[row.Gateway.PolicyBatchID]; ok && batch.AppID == row.Gateway.AppID {
				for _, line := range releaseDiffRoutePolicyLines(&batch.Diff) {
					_, _ = fmt.Fprintln(osStdout, "    "+line)
				}
			} else {
				_, _ = fmt.Fprintln(osStdout, "    Policy details unavailable")
			}
		case row.Sealed != nil:
			_, _ = fmt.Fprintf(osStdout, "%s · Sealed variable %s · %s\n", at, row.Sealed.Key, row.Sealed.Operation)
		}
	}
	if page.NextBefore != "" {
		_, _ = fmt.Fprint(osStdout, "Older changes ")
		if page.Through != nil {
			_, _ = fmt.Fprintf(osStdout, "--since-activation --activation %s ", activationID)
			if kind != "" {
				_, _ = fmt.Fprintf(osStdout, "--change-kind %s ", kind)
			}
		}
		_, _ = fmt.Fprintln(osStdout, "--change-before "+page.NextBefore)
	}
}

func printProjectReleaseEffectiveConfig(summary *api.ProjectReleaseEffectiveConfigSummary) {
	_, _ = fmt.Fprintf(osStdout, "Effective plain configuration · Evidence %s\n", projectImpactEvidenceLabel(summary.Coverage))
	for _, workload := range summary.Workloads {
		if workload.Coverage == api.ProjectReleaseImpactUnavailable {
			_, _ = fmt.Fprintf(osStdout, "  %s · Evidence unavailable\n", workload.AppSlug)
			continue
		}
		_, _ = fmt.Fprintf(osStdout, "  %s · %d changed · %d source changes · %d masked · %d unknown\n", workload.AppSlug,
			workload.ChangedCount, workload.SourceChangeCount, workload.MaskedCount, workload.UnknownCount)
		for _, key := range workload.Keys {
			_, _ = fmt.Fprintf(osStdout, "    %s · %s", key.Key, key.Kind)
			if key.Kind != api.ProjectEffectiveConfigUnknown {
				_, _ = fmt.Fprintf(osStdout, " · %s → %s", effectiveConfigOriginLabel(key.FromOrigin), effectiveConfigOriginLabel(key.ToOrigin))
			}
			_, _ = fmt.Fprintln(osStdout)
		}
		total := workload.ChangedCount + workload.SourceChangeCount + workload.MaskedCount + workload.UnknownCount
		if total > len(workload.Keys) {
			_, _ = fmt.Fprintf(osStdout, "    Showing %d of %d keys\n", len(workload.Keys), total)
		}
	}
}

func effectiveConfigOriginLabel(origin api.ReleaseDiffConfigOrigin) string {
	switch origin {
	case api.ReleaseDiffAppConfig:
		return "workload override"
	case api.ReleaseDiffProjectEnvironmentConfig:
		return "shared environment"
	default:
		return "unset"
	}
}

func printWorkloadConfigAdoption(adoption *api.ProjectReleaseWorkloadConfigAdoption) {
	_, _ = fmt.Fprintln(osStdout, "Workload configuration adoption")
	switch adoption.Status {
	case api.ProjectReleaseConfigAdoptionInactive:
		_, _ = fmt.Fprintln(osStdout, "  Runtime counts are available for the active release graph.")
	case api.ProjectReleaseConfigAdoptionUnavailable:
		_, _ = fmt.Fprintln(osStdout, "  Runtime adoption evidence is unavailable.")
	case api.ProjectReleaseConfigAdoptionObserved:
		if adoption.ObservedAt != nil {
			_, _ = fmt.Fprintln(osStdout, "  Observed at "+adoption.ObservedAt.Format(time.RFC3339Nano))
		}
		for _, workload := range adoption.Workloads {
			if workload.Running == 0 {
				_, _ = fmt.Fprintf(osStdout, "  %s · No running instances\n", workload.AppSlug)
				continue
			}
			_, _ = fmt.Fprintf(osStdout, "  %s · %d matching · %d different · %d unknown · %d of %d recorded keys checked\n",
				workload.AppSlug, workload.Matching, workload.Different, workload.Unknown, workload.CheckedKeyCount, workload.KeyCount)
		}
	}
}

func printWorkloadConfigKeys(diff api.ProjectReleaseWorkloadConfigDiff) {
	printProjectReleaseConfigChanges(diff.Changes, diff.Coverage)
	if diff.ChangeCount > len(diff.Changes) {
		_, _ = fmt.Fprintf(osStdout, "    Showing %d of %d changed keys\n", len(diff.Changes), diff.ChangeCount)
	}
}

func printProjectReleaseConfigAdoption(observation *api.ProjectReleaseConfigAdoption) {
	_, _ = fmt.Fprintln(osStdout, "Runtime configuration adoption")
	switch observation.Status {
	case api.ProjectReleaseConfigAdoptionInactive:
		_, _ = fmt.Fprintln(osStdout, "  Runtime counts are available for the active release graph.")
	case api.ProjectReleaseConfigAdoptionObserved:
		if observation.ObservedAt != nil {
			_, _ = fmt.Fprintln(osStdout, "  Observed at "+observation.ObservedAt.Format(time.RFC3339Nano))
		}
		if observation.LatestVersion != nil {
			_, _ = fmt.Fprintf(osStdout, "  Latest published version v%d\n", *observation.LatestVersion)
		}
		for _, workload := range observation.Workloads {
			if workload.Running == 0 {
				_, _ = fmt.Fprintf(osStdout, "  %s · No running instances\n", workload.AppSlug)
				continue
			}
			if observation.LatestVersion != nil {
				_, _ = fmt.Fprintf(osStdout, "  %s · %d of %d current · %d behind", workload.AppSlug, workload.Current, workload.Running, workload.Behind)
			} else {
				_, _ = fmt.Fprintf(osStdout, "  %s · %d running", workload.AppSlug, workload.Running)
			}
			for _, version := range workload.Versions {
				if observation.LatestVersion != nil && version.Version == *observation.LatestVersion {
					continue
				}
				_, _ = fmt.Fprintf(osStdout, " · %d on v%d", version.Instances, version.Version)
			}
			if workload.Unknown > 0 {
				_, _ = fmt.Fprintf(osStdout, " · %d unknown", workload.Unknown)
			}
			_, _ = fmt.Fprintln(osStdout)
		}
		if observation.LatestVersion != nil {
			for _, diff := range observation.VersionDiffs {
				_, _ = fmt.Fprintf(osStdout, "  Configuration v%d → v%d · Evidence %s\n", diff.FromVersion, *observation.LatestVersion, projectImpactEvidenceLabel(diff.Coverage))
				printProjectReleaseConfigChanges(diff.Changes, diff.Coverage)
			}
		}
	default:
		_, _ = fmt.Fprintln(osStdout, "  Runtime adoption evidence is unavailable.")
	}
}
