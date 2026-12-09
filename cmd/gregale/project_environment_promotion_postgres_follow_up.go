package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/internal/promotionstatus"
	"github.com/onebox-faas/faas/pkg/api"
)

type projectEnvironmentPromotionGateFollowUp struct {
	promotionstatus.GateSummary
	FollowUp *projectEnvironmentPromotionRead `json:"follow_up,omitempty"`
}

type projectEnvironmentPromotionRead struct {
	CommandArgs []string `json:"command_args"`
}

type projectEnvironmentPromotionPostgres struct {
	BackupCheckFollowUp *api.ProjectEnvironmentBackupFollowUp    `json:"backup_check_follow_up,omitempty"`
	PostgresSchema      *projectEnvironmentPromotionGateFollowUp `json:"postgres_schema,omitempty"`
	PostgresWriter      *projectEnvironmentPromotionGateFollowUp `json:"postgres_writer,omitempty"`
	PostgresNextGate    string                                   `json:"postgres_next_gate,omitempty"`
}

func (p projectEnvironmentPromotionPostgres) next() *projectEnvironmentPromotionGateFollowUp {
	switch p.PostgresNextGate {
	case promotionstatus.SchemaGate:
		return p.PostgresSchema
	case promotionstatus.WriterGate:
		return p.PostgresWriter
	default:
		return nil
	}
}

func promotionPostgresFollowUp(status api.ProjectEnvironmentPromotionStatusResponse) projectEnvironmentPromotionPostgres {
	summary := promotionstatus.SummarizePostgres(status, time.Now().UTC())
	result := projectEnvironmentPromotionPostgres{
		BackupCheckFollowUp: promotionstatus.BackupCheckFollowUp(status, promotionFollowUpArgs()),
		PostgresSchema:      promotionGateFollowUp(status, summary.Schema),
		PostgresWriter:      promotionGateFollowUp(status, summary.Writer),
		PostgresNextGate:    summary.NextGate,
	}
	writer := result.PostgresWriter
	if writer != nil && writer.NextAction == promotionstatus.ReviewNewPlan &&
		api.ValidProjectSlug(status.ProjectSlug) && api.ValidProjectEnvironmentSlug(status.ToEnvironment) &&
		api.ValidProjectEnvironmentSlug(status.FromEnvironment) && status.FromEnvironment != status.ToEnvironment {
		selected := status.WriterReceipt.Admission.Verdict.Evidence.Selection()
		writer.FollowUp = &projectEnvironmentPromotionRead{CommandArgs: promotionFollowUpArgs(
			"environment", "writer", "evidence", status.ProjectSlug,
			"--from", status.FromEnvironment, "--to", status.ToEnvironment, "--app", selected.App,
			"--pr", strconv.FormatInt(selected.PR, 10), "--migration="+selected.Migration, "--check",
		)}
	}
	return result
}

func promotionGateFollowUp(status api.ProjectEnvironmentPromotionStatusResponse, summary *promotionstatus.GateSummary) *projectEnvironmentPromotionGateFollowUp {
	if summary == nil {
		return nil
	}
	result := &projectEnvironmentPromotionGateFollowUp{GateSummary: *summary}
	if summary.NextAction == promotionstatus.PollPromotion &&
		api.ValidProjectSlug(status.ProjectSlug) && api.ValidProjectEnvironmentSlug(status.ToEnvironment) &&
		strings.TrimSpace(status.PromotionID) != "" && !strings.HasPrefix(status.PromotionID, "-") {
		result.FollowUp = &projectEnvironmentPromotionRead{CommandArgs: projectEnvironmentPromotionStatusArgs(status)}
	}
	return result
}

func projectEnvironmentPromotionStatusArgs(status api.ProjectEnvironmentPromotionStatusResponse) []string {
	return promotionFollowUpArgs("environment", "status", status.ProjectSlug, status.PromotionID, "--to", status.ToEnvironment)
}

func promotionFollowUpArgs(args ...string) []string {
	command := []string{"gregale"}
	if profileOverride != "" {
		command = append(command, "--profile", profileOverride)
	}
	if projectOrganization != "" {
		command = append(command, "--org", projectOrganization)
	}
	return append(command, args...)
}

func promotionFollowUpCommandLine(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = quoteCLIArg(arg)
	}
	return strings.Join(quoted, " ")
}

func renderPromotionGateFollowUp(out io.Writer, gate *projectEnvironmentPromotionGateFollowUp) {
	if gate == nil {
		return
	}
	_, _ = fmt.Fprintln(out, "  "+gate.NextStep)
	if gate.FollowUp != nil {
		_, _ = fmt.Fprintln(out, "    "+promotionFollowUpCommandLine(gate.FollowUp.CommandArgs))
	}
}
