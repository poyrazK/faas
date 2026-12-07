package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const debugSavedRecoveryDiffPrefix = debugVerificationInvestigationPrefix + "recovery-diff-"
const debugSavedRecoveryDiffSchema = "gregale.debug.recovery-release-diff/v1"
const debugRecoveryDiffEvidenceKind = "recovery_release_diff"

type debugRecoveryDiffPins struct {
	CurrentSHA256  string `json:"current_sha256"`
	PreviousSHA256 string `json:"previous_sha256"`
}

func (pins debugRecoveryDiffPins) filenamePrefix() string {
	return debugSavedRecoveryDiffPrefix + pins.CurrentSHA256 + "-" + pins.PreviousSHA256 + "-"
}

type debugSavedRecoveryDiff struct {
	debugRecoveryDiffPins
	SchemaVersion string          `json:"schema_version"`
	CollectedAt   time.Time       `json:"collected_at"`
	ReleaseDiff   api.ReleaseDiff `json:"release_diff"`
	artifact      debugVerificationArtifact
}

func (saved debugSavedRecoveryDiff) source() debugVerificationEvidenceSource {
	return debugVerificationEvidenceSource{
		debugVerificationArtifact: saved.artifact, Kind: debugRecoveryDiffEvidenceKind, JSONPointer: "/release_diff",
	}
}

func validateDebugRecoveryDiffPair(before, after debugVerificationComparisonSide) (debugHandoffRecoveryReleaseDiff, error) {
	if before.Verdict != "still_failing" || after.Verdict != "recovered" || after.CheckedAt.Before(before.CheckedAt) {
		return debugHandoffRecoveryReleaseDiff{}, errors.New("choose a recovered check and an earlier failed check")
	}
	if reason, summary := debugVerificationComparisonLimit(before, after); reason != "" {
		return debugHandoffRecoveryReleaseDiff{}, errors.New(summary)
	}
	diff := recoveryServingReleaseDiff(before, after)
	if diff.Reason != "" {
		return debugHandoffRecoveryReleaseDiff{}, errors.New(diff.Summary)
	}
	return diff, nil
}

func readSavedDebugRecoveryDiffs(names []string, read func(string) ([]byte, error), checks map[string]debugVerificationComparisonSide) (map[debugRecoveryDiffPins]debugSavedRecoveryDiff, error) {
	saved := make(map[debugRecoveryDiffPins]debugSavedRecoveryDiff)
	for _, name := range names {
		if !strings.HasPrefix(name, debugSavedRecoveryDiffPrefix) {
			continue
		}
		data, err := read(name)
		if err != nil {
			return nil, err
		}
		var item debugSavedRecoveryDiff
		if err := json.Unmarshal(data, &item); err != nil {
			return nil, fmt.Errorf("read saved recovery diff %q: %w", name, err)
		}
		pins := item.debugRecoveryDiffPins
		before, haveBefore := checks[pins.PreviousSHA256]
		after, haveAfter := checks[pins.CurrentSHA256]
		if item.SchemaVersion != debugSavedRecoveryDiffSchema || item.CollectedAt.IsZero() ||
			!strings.HasPrefix(name, pins.filenamePrefix()) || !haveBefore || !haveAfter {
			return nil, fmt.Errorf("saved recovery diff %q is missing its original verification pair or has invalid metadata", name)
		}
		pair, err := validateDebugRecoveryDiffPair(before, after)
		diff := item.ReleaseDiff
		if err != nil || diff.App != after.App || diff.From == nil ||
			diff.From.DeploymentID != pair.PreviousDeploymentID || diff.To.DeploymentID != pair.CurrentDeploymentID {
			return nil, fmt.Errorf("saved recovery diff %q does not match the measured serving releases", name)
		}
		item.ReleaseDiff = *summarizeVerificationReleaseDiff(diff)
		item.artifact = debugVerificationArtifact{Artifact: name, SHA256: debugVerificationIncidentDigest(data)}
		if existing := saved[pins]; !item.CollectedAt.Before(existing.CollectedAt) {
			saved[pins] = item
		}
	}
	return saved, nil
}

func collectDebugRecoveryDiff(dir *debugIncidentDirectory, captures []debugIncidentCapture, pins debugRecoveryDiffPins) int {
	names, err := dir.reportNames()
	if err != nil {
		return printErr("Could not read verification history", err)
	}
	matches := readDebugPinnedVerifications(captures, names, dir.readArtifact, pins.CurrentSHA256, pins.PreviousSHA256)
	current, previous := matches[pins.CurrentSHA256], matches[pins.PreviousSHA256]
	if err := current.selectionError("current verification", pins.CurrentSHA256); err != nil {
		return printErr("Could not open the recovery pair", err)
	}
	if err := previous.selectionError("previous verification", pins.PreviousSHA256); err != nil {
		return printErr("Could not open the recovery pair", err)
	}
	before, after := summarizeDebugVerificationReport(previous.report), summarizeDebugVerificationReport(current.report)
	releases, err := validateDebugRecoveryDiffPair(before, after)
	if err != nil {
		return printErr("Could not compare the recovery releases", err)
	}
	names, err = dir.artifactNames(pins.filenamePrefix())
	if err != nil {
		return printErr("Could not list saved recovery diffs", err)
	}
	saved, err := readSavedDebugRecoveryDiffs(names, dir.readEvidence, map[string]debugVerificationComparisonSide{
		pins.PreviousSHA256: before, pins.CurrentSHA256: after,
	})
	if err != nil {
		return printErr("Could not read the saved recovery diff", err)
	}
	receipt := debugInvestigateReceipt{
		SchemaVersion: debugInvestigateSchema, IncidentDir: dir.path, App: after.App, Scope: after.Scope,
		VerificationSHA256: pins.CurrentSHA256, AgainstSHA256: pins.PreviousSHA256,
	}
	if existing, found := saved[pins]; found {
		receipt.Result = debugInvestigateResult{Status: "saved_only", ReleaseDiff: &existing.ReleaseDiff}
		receipt.SavedArtifact = filepath.Join(dir.path, existing.artifact.Artifact)
		return renderDebugInvestigate(receipt)
	}
	if capabilityHiddenForRun(cliPathCapability("deployment diff"), false) {
		return unknownCommand("deployment diff")
	}
	client, code := openDebugInvestigationClient()
	if client == nil {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), api.DefaultClientTimeout)
	defer cancel()
	if err := confirmDebugInvestigationApp(ctx, client, current.capture); err != nil {
		return printErr("Could not confirm the saved app", err)
	}
	result, err := investigateSavedDebugReleases(ctx, client, current.capture, releases.CurrentDeploymentID, releases.PreviousDeploymentID)
	if err != nil {
		return printErr("Could not read the recovery release diff", err)
	}
	item := debugSavedRecoveryDiff{
		debugRecoveryDiffPins: pins, SchemaVersion: debugSavedRecoveryDiffSchema, CollectedAt: time.Now().UTC(),
		ReleaseDiff: *summarizeVerificationReleaseDiff(*result.ReleaseDiff),
	}
	data, err := json.Marshal(item)
	if err != nil {
		return printErr("Could not encode the recovery release diff", err)
	}
	name := debugIncidentArtifactName(pins.filenamePrefix())
	if len(data)+1 > debugIncidentArtifactLimit(name) {
		return printErr("Could not save the recovery release diff", errors.New("the saved diff exceeds the incident artifact size limit"))
	}
	if err := dir.writeArtifact(name, append(data, '\n')); err != nil {
		return printErr("Could not save the recovery release diff", err)
	}
	receipt.Result = debugInvestigateResult{Status: "available", ReleaseDiff: &item.ReleaseDiff}
	receipt.SavedArtifact = filepath.Join(dir.path, name)
	return renderDebugInvestigate(receipt)
}

func normalizeDebugIncidentSHA256(value, flag string) (string, error) {
	if digest, err := hex.DecodeString(value); err != nil || len(digest) != 32 {
		return "", fmt.Errorf("%s requires a 64-character hexadecimal fingerprint", flag)
	}
	return strings.ToLower(value), nil
}
