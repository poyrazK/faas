package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

type debugVerificationEvidenceSummary struct {
	Findings []debugVerificationEvidenceFinding `json:"findings"`
	Gaps     []debugVerificationEvidenceFinding `json:"gaps,omitempty"`
}

type debugVerificationEvidenceFinding struct {
	Kind    string                          `json:"kind"`
	Summary string                          `json:"summary"`
	Source  debugVerificationEvidenceSource `json:"source"`
	Command string                          `json:"command,omitempty"`
}

func (summary *debugVerificationEvidenceSummary) setCommands(selector, path string) {
	if summary == nil || selector == "" {
		return
	}
	for _, entries := range [][]debugVerificationEvidenceFinding{summary.Findings, summary.Gaps} {
		for i := range entries {
			entries[i].Command = entries[i].Source.reopenCommand(selector, path)
		}
	}
}

type debugVerificationArtifact struct {
	Artifact string `json:"artifact"`
	SHA256   string `json:"sha256"`
}

type debugVerificationEvidenceSource struct {
	debugVerificationArtifact
	Kind        string `json:"kind"`
	JSONPointer string `json:"json_pointer"`
}

func (source debugVerificationEvidenceSource) reopenCommand(selector, path string) string {
	if selector == "" || !validDebugIncidentArtifactName(source.Artifact) {
		return ""
	}
	data, _ := json.Marshal(source)
	return "gregale debug evidence " + selector + " " + recoveryArgument(path) + " --source " + recoveryArgument(string(data))
}

func (source debugVerificationEvidenceSource) location() string {
	if source.JSONPointer == "" {
		return source.Artifact
	}
	return source.Artifact + "#" + source.JSONPointer
}

func summarizeFailedReplacementEvidence(report debugVerificationReport, history debugVerificationInvestigationHistory, hasRequest bool) *debugVerificationEvidenceSummary {
	verification := debugVerificationEvidenceSource{
		debugVerificationArtifact: debugVerificationArtifact{Artifact: report.artifactName, SHA256: report.artifactFingerprint},
		Kind:                      "verification_report", JSONPointer: "/summary",
	}
	summary := &debugVerificationEvidenceSummary{
		Findings: []debugVerificationEvidenceFinding{{Kind: "failed_verification", Summary: report.Summary, Source: verification}},
	}
	verification.JSONPointer = ""
	addGap := func(kind, message string, source debugVerificationEvidenceSource) {
		summary.Gaps = append(summary.Gaps, debugVerificationEvidenceFinding{Kind: kind, Summary: message, Source: source})
	}
	if request := history.SavedRequest.Summary; request != nil {
		observation := fmt.Sprintf("Evidence was saved for request %s.", request.RequestID)
		if request.HTTPStatus >= 100 && request.HTTPStatus <= 599 {
			observation = fmt.Sprintf("Request %s returned HTTP %d.", request.RequestID, request.HTTPStatus)
		} else {
			addGap("request_status_unavailable", "The saved request has no recorded HTTP status.",
				investigationEvidenceSource(history.SavedRequestArtifact, "/request/summary"))
		}
		summary.Findings = append(summary.Findings, debugVerificationEvidenceFinding{
			Kind: "retained_request", Summary: observation, Source: investigationEvidenceSource(history.SavedRequestArtifact, "/request/summary"),
		})
	}
	switch {
	case history.LatestRequest.Status == "evidence_expired":
		addGap("request_evidence_expired", "The most recent request lookup found that live evidence had expired.",
			investigationEvidenceSource(history.LatestRequestArtifact, "/request/status"))
	case history.SavedRequest.Summary != nil:
	case history.LatestRequest.Status == "unavailable":
		addGap("request_evidence_unavailable", "The saved attempt could not read the request evidence.",
			investigationEvidenceSource(history.LatestRequestArtifact, "/request/status"))
	case hasRequest:
		addGap("request_evidence_not_collected", "No saved evidence is available for the recorded request.", verification)
	default:
		addGap("request_not_recorded", "The verification recorded no exact request.", verification)
	}
	if diff := history.SavedDiff.Summary; diff != nil {
		observation, pointer := describeSavedReleaseDiff(diff)
		summary.Findings = append(summary.Findings, debugVerificationEvidenceFinding{
			Kind: "release_diff", Summary: observation, Source: investigationEvidenceSource(history.SavedDiffArtifact, pointer),
		})
		if !diff.Config.Known {
			addGap("config_history_unavailable", "The saved diff has no retained configuration key history.",
				investigationEvidenceSource(history.SavedDiffArtifact, "/release_diff/summary/config"))
		}
		if !diff.Dependencies.Known {
			addGap("package_history_unavailable", "The saved diff has no retained package history.",
				investigationEvidenceSource(history.SavedDiffArtifact, "/release_diff/summary/dependencies"))
		} else if diff.Dependencies.Truncated {
			addGap("package_history_truncated", "The saved diff contains a truncated package list.",
				investigationEvidenceSource(history.SavedDiffArtifact, "/release_diff/summary/dependencies"))
		}
	} else if history.LatestDiff.Status == "unavailable" {
		addGap("release_diff_unavailable", "The saved attempt could not read the release diff.",
			investigationEvidenceSource(history.LatestDiffArtifact, "/release_diff/status"))
	} else {
		addGap("release_diff_not_collected", "No saved release diff is available.", verification)
	}
	return summary
}

func investigationEvidenceSource(artifact debugVerificationArtifact, pointer string) debugVerificationEvidenceSource {
	return debugVerificationEvidenceSource{debugVerificationArtifact: artifact, Kind: "investigation", JSONPointer: pointer}
}

func describeSavedReleaseDiff(diff *api.ReleaseDiff) (string, string) {
	if changed := diff.Dependencies.Changed; diff.Dependencies.Known && len(changed) == 1 {
		pkg := changed[0]
		if pkg.Name != "" && pkg.From != "" && pkg.To != "" && pkg.From != pkg.To {
			return fmt.Sprintf("The release diff records %s changing from %s to %s.", pkg.Name, pkg.From, pkg.To),
				"/release_diff/summary/dependencies/changed/0"
		}
	}
	if summary := strings.TrimRight(strings.TrimSpace(diff.Summary), "."); summary != "" {
		return "The release diff reports " + summary + ".", "/release_diff/summary/summary"
	}
	return "A release diff is saved for the exact rollout pair.", "/release_diff/summary"
}
