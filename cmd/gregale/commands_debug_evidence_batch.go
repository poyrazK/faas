package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const debugEvidenceBatchSchema = "gregale.debug.evidence-summary/v1"

type debugEvidenceBatch struct {
	SchemaVersion string                     `json:"schema_version"`
	Verification  debugVerificationArtifact  `json:"verification"`
	CheckedAt     time.Time                  `json:"checked_at"`
	Results       []debugEvidenceBatchResult `json:"results"`
}

type debugEvidenceBatchResult struct {
	Group   string                          `json:"group"`
	Kind    string                          `json:"kind"`
	Summary string                          `json:"summary"`
	Source  debugVerificationEvidenceSource `json:"source"`
	Value   json.RawMessage                 `json:"value,omitempty"`
	Error   string                          `json:"error,omitempty"`
}

func cmdDebugEvidenceSummary(directory, archivePath, fingerprint string) int {
	var result debugEvidenceBatch
	var err error
	if directory != "" {
		result, err = readDirectoryDebugEvidenceSummary(directory, fingerprint)
	} else {
		result, err = readArchivedDebugEvidenceSummary(archivePath, fingerprint)
	}
	if err != nil {
		return printErr("Could not open evidence summary", err)
	}
	if code := jsonOut(writeJSON(result)); code != 0 {
		return code
	}
	for _, entry := range result.Results {
		if entry.Error != "" {
			return 1
		}
	}
	return 0
}

func readDirectoryDebugEvidenceSummary(path, fingerprint string) (debugEvidenceBatch, error) {
	dir, err := openDebugIncidentDirectory(path, false)
	if err != nil {
		return debugEvidenceBatch{}, err
	}
	defer func() { _ = dir.root.Close() }()
	captures, _, err := dir.captureHistory()
	if err != nil {
		return debugEvidenceBatch{}, err
	}
	investigations, err := dir.artifactNames(debugVerificationInvestigationPrefix)
	if err != nil {
		return debugEvidenceBatch{}, err
	}
	reports, err := dir.reportNames()
	if err != nil {
		return debugEvidenceBatch{}, err
	}
	return collectDebugEvidenceSummary(captures, reports, investigations, fingerprint, dir.readArtifact)
}

func readArchivedDebugEvidenceSummary(path, fingerprint string) (debugEvidenceBatch, error) {
	archive, err := readDebugIncidentArchive(path)
	if err != nil {
		return debugEvidenceBatch{}, err
	}
	index, err := archive.indexFiles()
	if err != nil {
		return debugEvidenceBatch{}, err
	}
	captures, _, err := index.captureHistory()
	if err != nil {
		return debugEvidenceBatch{}, err
	}
	reports := index.reportNames
	if fingerprint != "" {
		reports = nil
		for _, name := range index.reportNames {
			if index.files[name].SHA256 == fingerprint {
				reports = append(reports, name)
			}
		}
	}
	return collectDebugEvidenceSummary(captures, reports, index.investigationNames, fingerprint, index.readArtifact)
}

func collectDebugEvidenceSummary(captures []debugIncidentCapture, reports, investigations []string, fingerprint string, read debugIncidentArtifactReader) (debugEvidenceBatch, error) {
	var latest debugVerificationReport
	var verification debugIncidentArtifact
	var failures []debugEvidenceBatchResult
	var pinnedErr error
	for _, name := range reports {
		file, err := loadDebugIncidentArtifact(name, read)
		if fingerprint != "" && file.SHA256 != fingerprint {
			continue
		}
		if err != nil {
			if fingerprint != "" {
				pinnedErr = fmt.Errorf("pinned verification is unavailable: %w", err)
				continue
			}
			failures = append(failures, unavailableDebugEvidenceArtifact(file, "verification_report", err))
			continue
		}
		report, err := decodeDebugVerificationReportData(file.data, file.SHA256)
		if err != nil {
			if fingerprint != "" {
				pinnedErr = fmt.Errorf("pinned verification is unreadable: %w", err)
				continue
			}
			failures = append(failures, unavailableDebugEvidenceArtifact(file, "verification_report", err))
			continue
		}
		if report.failedReplacementDiff("gregale") == nil ||
			(latest.RecoveryVerification != nil && report.CheckedAt.Before(latest.CheckedAt)) {
			continue
		}
		for _, capture := range captures {
			if _, err := debugHandoffAssociation(capture.review, report); err == nil {
				report.artifactName = name
				latest, verification = report, file
				break
			}
		}
		if fingerprint != "" && latest.RecoveryVerification != nil {
			break
		}
	}
	if latest.RecoveryVerification == nil {
		if pinnedErr != nil {
			return debugEvidenceBatch{}, pinnedErr
		}
		if fingerprint != "" {
			return debugEvidenceBatch{}, fmt.Errorf("no readable failed replacement verification with SHA-256 %s in this incident", fingerprint)
		}
		return debugEvidenceBatch{}, errors.New("the incident has no readable failed replacement verification")
	}
	artifacts := map[string]debugIncidentArtifact{verification.Artifact: verification}
	var items []debugVerificationInvestigation
	prefix := debugVerificationInvestigationPrefix + verification.SHA256 + "-"
	for _, name := range investigations {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		file, err := loadDebugIncidentArtifact(name, read)
		if err != nil {
			failures = append(failures, unavailableDebugEvidenceArtifact(file, "investigation", err))
			continue
		}
		item, err := decodeDebugVerificationInvestigation(name, file.data, file.SHA256)
		if err != nil {
			failures = append(failures, unavailableDebugEvidenceArtifact(file, "investigation", err))
			continue
		}
		if !item.matches(latest) {
			failures = append(failures, unavailableDebugEvidenceArtifact(file, "investigation",
				errors.New("the evidence does not match the verification targets")))
			continue
		}
		artifacts[name] = file
		items = append(items, item)
	}
	summary := summarizeFailedReplacementEvidence(latest, summarizeDebugVerificationInvestigations(items), latest.failedRequestAction("gregale") != nil)
	entries := resolveDebugEvidenceSummary(summary, artifacts)
	return debugEvidenceBatch{
		SchemaVersion: debugEvidenceBatchSchema, Verification: verification.debugVerificationArtifact,
		CheckedAt: latest.CheckedAt, Results: append(entries, failures...),
	}, nil
}

func unavailableDebugEvidenceArtifact(file debugIncidentArtifact, kind string, err error) debugEvidenceBatchResult {
	return debugEvidenceBatchResult{
		Group: "artifact", Kind: "artifact_unavailable", Summary: "Saved evidence could not be opened.",
		Source: debugVerificationEvidenceSource{debugVerificationArtifact: file.debugVerificationArtifact, Kind: kind},
		Error:  err.Error(),
	}
}

func resolveDebugEvidenceSummary(summary *debugVerificationEvidenceSummary, artifacts map[string]debugIncidentArtifact) []debugEvidenceBatchResult {
	var results []debugEvidenceBatchResult
	type document struct {
		value any
		err   error
	}
	decoded := make(map[string]document, len(artifacts))
	resolve := func(source debugVerificationEvidenceSource) (json.RawMessage, error) {
		file, exists := artifacts[source.Artifact]
		if !exists {
			return nil, fmt.Errorf("artifact %q is unavailable", source.Artifact)
		}
		if !strings.EqualFold(file.SHA256, source.SHA256) {
			return nil, fmt.Errorf("fingerprint mismatch for %q", source.Artifact)
		}
		doc, ok := decoded[source.Artifact]
		if !ok {
			doc.value, doc.err = decodeDebugEvidenceDocument(file.data)
			decoded[source.Artifact] = doc
		}
		if doc.err != nil {
			return nil, doc.err
		}
		tokens, err := debugEvidencePointerTokens(source.JSONPointer)
		if err != nil {
			return nil, err
		}
		value, err := selectDebugEvidenceDocument(doc.value, source, tokens)
		if err != nil {
			return nil, err
		}
		return json.Marshal(value)
	}
	appendEntries := func(group string, entries []debugVerificationEvidenceFinding) {
		for _, entry := range entries {
			item := debugEvidenceBatchResult{Group: group, Kind: entry.Kind, Summary: entry.Summary, Source: entry.Source}
			switch entry.Kind {
			case "request_evidence_not_collected", "release_diff_not_collected":
				item.Error = entry.Summary
			default:
				value, err := resolve(entry.Source)
				if err != nil {
					item.Error = err.Error()
				} else {
					item.Value = value
				}
			}
			results = append(results, item)
		}
	}
	appendEntries("finding", summary.Findings)
	appendEntries("gap", summary.Gaps)
	return results
}
