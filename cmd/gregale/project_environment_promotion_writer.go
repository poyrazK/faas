package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

func readPromotionPostgresWriterManifest(filename string) (*api.ProjectPromotionPostgresWriterEvidence, error) {
	content, err := readHostingSetupFile(filename, api.MaxPromotionPostgresWriterEvidenceBytes)
	if err != nil {
		return nil, err
	}
	var evidence api.ProjectPromotionPostgresWriterEvidence
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&evidence) != nil || decoder.Decode(new(any)) != io.EOF || !evidence.Valid() {
		return nil, errors.New("use a version 1 manifest containing app, pr, migration, base_sha and head_sha")
	}
	return &evidence, nil
}

func applyRequestedPromotionWriterGate(preview *api.ProjectEnvironmentPromotionPreviewResponse, evidence *api.ProjectPromotionPostgresWriterEvidence) bool {
	if evidence == nil {
		return true
	}
	gate := preview.PostgresWriter
	if gate == nil || gate.Evidence != *evidence || gate.Status == "" || gate.Code == "" || gate.NextStep == "" ||
		gate.Status == "passed" && (!gate.Matches(*evidence) || !writerGateMatchesPreview(preview, gate)) {
		gate = &api.ProjectPromotionPostgresWriterGate{Evidence: *evidence, Status: "insufficient_evidence",
			Code: "postgres_writer_preflight_unavailable", NextStep: "Use a server that reports writer compatibility for both selected deployments."}
		preview.PostgresWriter = gate
	}
	if gate.Status == "passed" {
		return true
	}
	preview.CanPromote = false
	preview.PromotionToken = ""
	preview.BlockingReasons = appendUniqueReason(preview.BlockingReasons, gate.NextStep)
	return false
}

func applyRequestedPromotionWriterPreflight(preview *api.ProjectEnvironmentPromotionPreviewResponse,
	evidence api.ProjectPromotionPostgresWriterEvidence, qualification api.ProjectEnvironmentQualificationResponse) {
	preview.PostgresWriter = nil
	preview.PromotionToken = ""
	verdict := preview.PostgresWriterPreflight
	if verdict == nil || verdict.QualificationID != qualification.ID || verdict.ManifestSHA256 != evidence.Fingerprint() ||
		verdict.ReviewedBaseSHA != evidence.BaseSHA || verdict.Code == "" || verdict.NextStep == "" {
		verdict = nil
	} else {
		switch verdict.Status {
		case "passed":
			if verdict.Code != "writer_cases_passed" || verdict.Retryable ||
				verdict.Source == nil || verdict.Destination == nil || verdict.Source.DeploymentID == "" ||
				verdict.Destination.DeploymentID == "" || verdict.Source.DeploymentID == verdict.Destination.DeploymentID ||
				verdict.Source.ReleaseSetID != qualification.ReleaseSetID || verdict.Source.CommitSHA != evidence.HeadSHA ||
				verdict.Destination.CommitSHA != evidence.BaseSHA ||
				!writerReleasePairMatchesPreview(preview, evidence.App, verdict.Source, verdict.Destination) {
				verdict = nil
			}
		case "blocked", "expired", "failed", "insufficient_evidence", "pending", "stale":
		default:
			verdict = nil
		}
	}
	if verdict == nil {
		verdict = &api.ProjectPromotionPostgresWriterPreflight{
			QualificationID: qualification.ID, ManifestSHA256: evidence.Fingerprint(), ReviewedBaseSHA: evidence.BaseSHA,
			Status: "insufficient_evidence", Code: "postgres_writer_preflight_unavailable",
			NextStep: "Use a server that reports a PostgreSQL writer verdict for this qualification and release pair.",
		}
		preview.PostgresWriterPreflight = verdict
	}
	if verdict.Status != "passed" {
		preview.CanPromote = false
		preview.BlockingReasons = appendUniqueReason(preview.BlockingReasons, verdict.NextStep)
	}
}

func writerGateMatchesPreview(preview *api.ProjectEnvironmentPromotionPreviewResponse, gate *api.ProjectPromotionPostgresWriterGate) bool {
	return writerReleasePairMatchesPreview(preview, gate.Evidence.App, gate.Source, gate.Destination)
}

func writerReleasePairMatchesPreview(preview *api.ProjectEnvironmentPromotionPreviewResponse, app string, source, destination *api.ProjectPromotionPostgresWriterRelease) bool {
	releaseID := func(release *api.ProjectReleaseSetResponse) string {
		if release == nil {
			return ""
		}
		return release.ID
	}
	if source.ReleaseSetID != releaseID(preview.FromReleaseSet) || destination.ReleaseSetID != releaseID(preview.ToReleaseSet) {
		return false
	}
	for _, change := range preview.Changes {
		if change.WorkloadSlug == app {
			return change.SourceDeploymentID == source.DeploymentID && change.TargetDeploymentID == destination.DeploymentID
		}
	}
	return false
}

func renderPromotionPostgresWriter(gate *api.ProjectPromotionPostgresWriterGate) {
	if gate == nil {
		return
	}
	_, _ = fmt.Fprintf(osStdout, "PostgreSQL staged writer check: %s (%s) · %q PR #%d · %q\n",
		gate.Status, gate.Code, gate.Evidence.App, gate.Evidence.PR, gate.Evidence.Migration)
	for _, release := range []struct {
		name string
		info *api.ProjectPromotionPostgresWriterRelease
	}{{"Source", gate.Source}, {"Destination", gate.Destination}} {
		if release.info == nil {
			continue
		}
		_, _ = fmt.Fprintf(osStdout, "  %s deployment %s · commit %s", release.name, release.info.DeploymentID, release.info.CommitSHA)
		if release.info.ReleaseSetID != "" {
			_, _ = fmt.Fprintf(osStdout, " · release set %s", release.info.ReleaseSetID)
		}
		_, _ = fmt.Fprintln(osStdout)
	}
	if api.ValidPromotionWriterCommit(gate.RehearsalBaseSHA) && api.ValidPromotionWriterCommit(gate.RehearsalHeadSHA) {
		_, _ = fmt.Fprintf(osStdout, "  Retained rehearsal base %s · head %s\n", gate.RehearsalBaseSHA, gate.RehearsalHeadSHA)
	}
	if gate.WriterRunID != "" {
		_, _ = fmt.Fprintf(osStdout, "  Writer run: %s\n", gate.WriterRunID)
	}
	for _, item := range gate.Cases {
		_, _ = fmt.Fprintf(osStdout, "  %q: %s (%s)", item.Name, item.Status, item.Code)
		if item.Check != "" {
			_, _ = fmt.Fprintf(osStdout, " · %s", item.Check)
		}
		_, _ = fmt.Fprintln(osStdout)
		if item.Status == "failed" && len(item.VerifyArgs) != 0 {
			command := []string{"gregale"}
			for _, word := range item.VerifyArgs {
				command = append(command, quoteCLIArg(word))
			}
			_, _ = fmt.Fprintln(osStdout, "    Rerun (POSIX shells): "+strings.Join(command, " "))
		}
	}
}
