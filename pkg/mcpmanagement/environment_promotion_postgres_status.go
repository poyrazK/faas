package mcpmanagement

import (
	"context"
	"slices"
	"time"

	"github.com/onebox-faas/faas/internal/promotionstatus"
	"github.com/onebox-faas/faas/pkg/api"
)

type environmentPromotionGateStatus struct {
	promotionstatus.GateSummary
	FollowUp *environmentPromotionGateRead `json:"follow_up,omitempty"`
}

type environmentPromotionGateRead struct {
	Tool      string `json:"tool"`
	Arguments any    `json:"arguments"`
}

func promotionWriterWorkloadConsented(receipt *api.ProjectPromotionPostgresWriterReceipt, source, target api.ProjectResponse) bool {
	app := receipt.Admission.Verdict.Evidence.App
	if receipt.Dispatch != nil && receipt.Dispatch.Verdict.Evidence.App != app {
		return false
	}
	matchesApp := func(w api.ProjectWorkloadResponse) bool { return w.Slug == app }
	return slices.ContainsFunc(source.Workloads, matchesApp) && slices.ContainsFunc(target.Workloads, matchesApp)
}

func (m *management) environmentPromotionWithPostgresStatus(ctx context.Context, args environmentPromotionArgs, status api.ProjectEnvironmentPromotionStatusResponse) any {
	summary := promotionstatus.SummarizePostgres(status, time.Now().UTC())
	command := []string{"gregale"}
	if org := m.client.ProjectOrganization(); org != "" {
		command = append(command, "--org", org)
	}
	backup := m.environmentBackupVisibleFollowUp(ctx, promotionstatus.BackupCheckFollowUp(status, command))
	if summary.Writer == nil && summary.Schema == nil && backup == nil {
		return status
	}
	poll := &environmentPromotionGateRead{Tool: environmentPromotionStatusTool, Arguments: args}
	schema := environmentPromotionGateWithPoll(summary.Schema, poll)
	writer := environmentPromotionGateWithPoll(summary.Writer, poll)
	if writer != nil && writer.NextAction == promotionstatus.ReviewNewPlan {
		if m.toolNames[postgresWriterEvidenceTool] && m.toolListedForContext(ctx, postgresWriterEvidenceTool) {
			selected := status.WriterReceipt.Admission.Verdict.Evidence
			writer.FollowUp = &environmentPromotionGateRead{Tool: postgresWriterEvidenceTool, Arguments: postgresWriterEvidenceArgs{
				Project: args.Project, FromEnvironment: status.FromEnvironment, ToEnvironment: args.Environment,
				App: selected.App, PR: selected.PR, Migration: selected.Migration,
			}}
		}
	}
	return struct {
		api.ProjectEnvironmentPromotionStatusResponse
		BackupCheckFollowUp *api.ProjectEnvironmentBackupFollowUp `json:"backup_check_follow_up,omitempty"`
		PostgresSchema      *environmentPromotionGateStatus       `json:"postgres_schema,omitempty"`
		PostgresWriter      *environmentPromotionGateStatus       `json:"postgres_writer,omitempty"`
		PostgresNextGate    string                                `json:"postgres_next_gate,omitempty"`
	}{status, backup, schema, writer, summary.NextGate}
}

func environmentPromotionGateWithPoll(summary *promotionstatus.GateSummary, poll *environmentPromotionGateRead) *environmentPromotionGateStatus {
	if summary == nil {
		return nil
	}
	result := &environmentPromotionGateStatus{GateSummary: *summary}
	if summary.NextAction == promotionstatus.PollPromotion {
		result.FollowUp = poll
	}
	return result
}
