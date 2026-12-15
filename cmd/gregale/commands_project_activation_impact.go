package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func printProjectReleaseImpact(impact *api.ProjectReleaseActivationImpact, changes []api.ProjectReleaseActivationChange) {
	switch {
	case impact.FindingCount > 0:
		label := "findings"
		if impact.FindingCount == 1 {
			label = "finding"
		}
		_, _ = fmt.Fprintf(osStdout, "%d %s · Evidence %s\n", impact.FindingCount, label, projectImpactEvidenceLabel(impact.Coverage))
	case impact.Coverage == api.ProjectReleaseImpactComplete:
		_, _ = fmt.Fprintln(osStdout, "No findings for this comparison.")
	case impact.Coverage == api.ProjectReleaseImpactPartial:
		_, _ = fmt.Fprintln(osStdout, "No findings in the available evidence. Coverage is partial.")
	default:
		_, _ = fmt.Fprintln(osStdout, "Review evidence is unavailable.")
	}
	names := make(map[string]string, len(changes))
	for _, row := range changes {
		names[row.AppID] = row.AppSlug
	}
	for _, row := range impact.Workloads {
		name := names[row.AppID]
		if name == "" {
			name = row.AppID
		}
		_, _ = fmt.Fprintln(osStdout, "  "+name)
		if row.APIBreakingCount > 0 {
			_, _ = fmt.Fprintf(osStdout, "    Breaking API changes (%d)\n", row.APIBreakingCount)
			for _, change := range row.APIBreaking {
				target := change.Path
				if change.Method != "" {
					target = strings.TrimSpace(change.Method + " " + target)
				}
				if target == "" {
					target = "API contract"
				}
				_, _ = fmt.Fprintf(osStdout, "      %s · %s\n", target, strings.ReplaceAll(change.Kind, "_", " "))
			}
			if len(row.APIBreaking) < row.APIBreakingCount {
				_, _ = fmt.Fprintf(osStdout, "      Showing %d of %d changes\n", len(row.APIBreaking), row.APIBreakingCount)
			}
		}
		for _, change := range row.PostgresSwitches {
			before, after := projectImpactDatabaseLabel(change.From), projectImpactDatabaseLabel(change.To)
			if before == after {
				before, after = change.From.DatabaseID, change.To.DatabaseID
			}
			_, _ = fmt.Fprintf(osStdout, "    PostgreSQL %s %s · %s → %s\n",
				change.Scope, change.Key, before, after)
		}
		switch row.ReleaseTaskStatus {
		case api.ReleaseDiffRunFailed:
			_, _ = fmt.Fprintln(osStdout, "    Release task failed")
		case api.ReleaseDiffRunTimedOut:
			_, _ = fmt.Fprintln(osStdout, "    Release task timed out")
		}
		coverage := row.Coverage
		_, _ = fmt.Fprintf(osStdout, "    Evidence · API contract %s · Runtime PostgreSQL %s · Migration PostgreSQL %s · Release task %s\n",
			projectImpactEvidenceLabel(coverage.APIContract), projectImpactEvidenceLabel(coverage.RuntimePostgres),
			projectImpactEvidenceLabel(coverage.MigrationPostgres), projectImpactEvidenceLabel(coverage.ReleaseTask))
	}
}

func projectImpactEvidenceLabel(status api.ProjectReleaseImpactEvidence) string {
	switch status {
	case api.ProjectReleaseImpactComplete:
		return "complete"
	case api.ProjectReleaseImpactPartial:
		return "partial"
	case api.ProjectReleaseImpactNotApplicable:
		return "not applicable"
	default:
		return "unavailable"
	}
}

func projectImpactDatabaseLabel(ref api.ReleaseDiffPostgresRef) string {
	if ref.DatabaseName != "" {
		return ref.DatabaseName
	}
	return ref.DatabaseID
}

func printProjectReleaseImpactTimeline(timeline *api.ProjectReleaseImpactTimeline) {
	_, _ = fmt.Fprintln(osStdout, "Activation timeline review")
	if timeline.BaselineMembership != api.ProjectReleaseImpactComplete {
		_, _ = fmt.Fprintln(osStdout, "Baseline membership unavailable for restoration checks.")
	}
	if len(timeline.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No transitions on this page.")
	}
	for _, item := range timeline.Items {
		_, _ = fmt.Fprintln(osStdout, projectActivationLine(item.Activation))
		printProjectActivationWorkloadChanges(item.Workloads, item.Activation.ID, false)
		for _, row := range item.RestoredWorkloads {
			name := row.AppSlug
			if name == "" {
				name = row.AppID
			}
			_, _ = fmt.Fprintf(osStdout, "  %s · Back at selected baseline · %s\n", name, projectActivationRevision(&row.Release))
		}
		if item.Impact != nil {
			printProjectReleaseImpact(item.Impact, item.Workloads)
		}
	}
	if timeline.FlagPublications != nil {
		printProjectReleaseFlagPublications(timeline.FlagPublications)
	}
	if timeline.GatewayEdits != nil {
		printProjectReleaseGatewayEdits(timeline.GatewayEdits)
	}
	if timeline.ConfigPublications != nil {
		printProjectReleaseConfigPublications(timeline.ConfigPublications)
	}
	if timeline.SealedVariableChanges != nil {
		printProjectReleaseSealedVariableChanges(timeline.SealedVariableChanges)
	}
	if timeline.NextBefore != "" {
		_, _ = fmt.Fprintln(osStdout, "Older reviewed activations --before "+timeline.NextBefore)
	}
}

func printProjectReleaseFlagPublications(page *api.ProjectReleaseFlagPublicationPage) {
	_, _ = fmt.Fprintf(osStdout, "Feature flag publications · Evidence %s\n", projectImpactEvidenceLabel(page.Coverage))
	if len(page.Items) == 0 && page.Coverage == api.ProjectReleaseImpactComplete {
		_, _ = fmt.Fprintln(osStdout, "No feature flag publications on this page.")
	}
	for _, item := range page.Items {
		_, _ = fmt.Fprintf(osStdout, "  Version %d · %s", item.Version, item.PublishedAt.Format(time.RFC3339Nano))
		if item.RestoredFrom != 0 {
			_, _ = fmt.Fprintf(osStdout, " · Restored from version %d", item.RestoredFrom)
		}
		_, _ = fmt.Fprintln(osStdout)
		for _, line := range releaseDiffFeatureFlagLines(&item.Diff) {
			_, _ = fmt.Fprintln(osStdout, "  "+line)
		}
	}
	if page.NextBefore > 0 {
		_, _ = fmt.Fprintf(osStdout, "Older flag publications --flag-before %d\n", page.NextBefore)
	}
}

func printProjectReleaseGatewayEdits(page *api.ProjectReleaseGatewayEditPage) {
	_, _ = fmt.Fprintf(osStdout, "Gateway policy edits · Evidence %s\n", projectImpactEvidenceLabel(page.Coverage))
	if page.RetentionCutoff != nil {
		_, _ = fmt.Fprintf(osStdout, "Gateway history before %s may have been pruned.\n", page.RetentionCutoff.Format(time.RFC3339Nano))
	}
	if page.Coverage == api.ProjectReleaseImpactComplete && len(page.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No gateway policy edits on this page.")
	}
	batches := make(map[string]api.ProjectReleaseGatewayEditBatch, len(page.PolicyBatches))
	for _, batch := range page.PolicyBatches {
		batches[batch.ID] = batch
	}
	printed := make(map[string]bool)
	for _, edit := range page.Items {
		batch, ok := batches[edit.PolicyBatchID]
		if !ok || batch.AppID != edit.AppID {
			printProjectGatewayEdit(edit)
			_, _ = fmt.Fprintln(osStdout, "    Policy details unavailable")
			continue
		}
		if printed[batch.ID] {
			continue
		}
		printed[batch.ID] = true
		if batch.BeforeVersion > 0 {
			_, _ = fmt.Fprintf(osStdout, "  %s · Policy version %d → %d\n", edit.AppSlug, batch.BeforeVersion, batch.AfterVersion)
		} else {
			_, _ = fmt.Fprintf(osStdout, "  %s · Policy version %d\n", edit.AppSlug, batch.AfterVersion)
		}
		for _, member := range page.Items {
			if member.PolicyBatchID == batch.ID && member.AppID == batch.AppID {
				printProjectGatewayEdit(member)
			}
		}
		for _, line := range releaseDiffRoutePolicyLines(&batch.Diff) {
			_, _ = fmt.Fprintln(osStdout, "    "+line)
		}
	}
	if page.NextBefore != "" {
		_, _ = fmt.Fprintln(osStdout, "Older gateway policy edits --gateway-before "+page.NextBefore)
	}
}

func printProjectGatewayEdit(edit api.ProjectReleaseGatewayEdit) {
	_, _ = fmt.Fprintf(osStdout, "  %s · %s · %s rule %s\n", edit.RecordedAt.Format(time.RFC3339Nano),
		edit.AppSlug, edit.Operation, edit.RuleID)
	if rollout := edit.Rollout; rollout != nil {
		if rollout.Status != api.ProjectReleaseGatewayRolloutObserved {
			_, _ = fmt.Fprintln(osStdout, "    Gateway rollout evidence unavailable")
			return
		}
		_, _ = fmt.Fprintf(osStdout, "    Gateways · %d caught up · %d behind · %d unknown",
			rollout.CaughtUp, rollout.Behind, rollout.Unknown)
		if rollout.ObservedAt != nil {
			_, _ = fmt.Fprintf(osStdout, " · Observed at %s", rollout.ObservedAt.Format(time.RFC3339Nano))
		}
		_, _ = fmt.Fprintln(osStdout)
	}
}

func printProjectReleaseConfigPublications(page *api.ProjectReleaseConfigPublicationPage) {
	_, _ = fmt.Fprintf(osStdout, "Environment configuration publications · Evidence %s\n", projectImpactEvidenceLabel(page.Coverage))
	if len(page.Items) == 0 && page.Coverage == api.ProjectReleaseImpactComplete {
		_, _ = fmt.Fprintln(osStdout, "No environment configuration publications on this page.")
	}
	for _, item := range page.Items {
		_, _ = fmt.Fprintf(osStdout, "  Version %d · %s · Evidence %s\n", item.Version, item.PublishedAt.Format(time.RFC3339Nano), projectImpactEvidenceLabel(item.Coverage))
		printProjectReleaseConfigChanges(item.Changes, item.Coverage)
	}
	if page.NextBefore > 0 {
		_, _ = fmt.Fprintf(osStdout, "Older configuration publications --config-before %d\n", page.NextBefore)
	}
}

func printProjectReleaseConfigChanges(changes []api.ProjectReleaseEnvironmentConfigChange, coverage api.ProjectReleaseImpactEvidence) {
	if len(changes) == 0 && coverage == api.ProjectReleaseImpactComplete {
		_, _ = fmt.Fprintln(osStdout, "    No plain environment variable changes.")
	}
	for _, change := range changes {
		_, _ = fmt.Fprintf(osStdout, "    %s · %s\n", change.Key, change.Kind)
	}
}

func printProjectReleaseSealedVariableChanges(page *api.ProjectReleaseSealedVariableChangePage) {
	_, _ = fmt.Fprintf(osStdout, "Sealed variable changes · Evidence %s\n", projectImpactEvidenceLabel(page.Coverage))
	if page.Coverage == api.ProjectReleaseImpactPartial && page.RecordingStartedAt != nil {
		_, _ = fmt.Fprintf(osStdout, "History starts at %s.\n", page.RecordingStartedAt.Format(time.RFC3339Nano))
	}
	if page.Coverage == api.ProjectReleaseImpactComplete && len(page.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No sealed variable changes on this page.")
	}
	for _, change := range page.Items {
		_, _ = fmt.Fprintf(osStdout, "  %s · %s · %s\n", change.Key, change.Operation, change.RecordedAt.Format(time.RFC3339Nano))
	}
	if page.NextBefore != "" {
		_, _ = fmt.Fprintln(osStdout, "Older sealed variable changes --sealed-before "+page.NextBefore)
	}
}
