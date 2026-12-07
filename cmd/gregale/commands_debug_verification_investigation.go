package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const debugVerificationInvestigationSchema = "gregale.debug.verification-investigation/v1"
const debugVerificationInvestigationPrefix = "investigation-"
const debugVerificationFailureCollectionTimeout = 5 * time.Second

func (d *debugIncidentDirectory) collectFailedVerificationEvidence(ctx context.Context, client *api.Client, bundle []byte, bundlePath, reportName string) *debugVerificationEvidenceCollection {
	receipt := &debugVerificationEvidenceCollection{Status: "unavailable"}
	failed := func(err error) *debugVerificationEvidenceCollection {
		_, _ = fmt.Fprintf(osStderr, "Could not save verification evidence. %s\n", mcpSafeTerminalText(err.Error()))
		return receipt
	}
	report, err := d.readReport(reportName)
	if err != nil {
		return failed(err)
	}
	diff := report.failedReplacementDiff("gregale")
	if diff == nil {
		return failed(errors.New("the saved report has no exact failed replacement comparison"))
	}
	incident, err := decodeDebugBundleReview(bytes.NewReader(bundle), bundlePath)
	if err != nil {
		return failed(err)
	}
	if _, err := debugHandoffAssociation(incident, report); err != nil {
		return failed(err)
	}
	ctx, cancel := context.WithTimeout(ctx, debugVerificationFailureCollectionTimeout)
	defer cancel()
	result, err := investigateDebugVerification(ctx, client, incident, report, diff, nil)
	if err != nil {
		return failed(err)
	}
	item := result.Verifications[0]
	receipt.RequestStatus, receipt.ReleaseDiffStatus = item.Request.Status, item.ReleaseDiff.Status
	path, err := d.saveVerificationInvestigation(item)
	if err != nil {
		return failed(err)
	}
	receipt.Status, receipt.SavedArtifact = result.Status, path
	return receipt
}

type debugVerificationInvestigation struct {
	SchemaVersion      string                                    `json:"schema_version"`
	VerificationSHA256 string                                    `json:"verification_sha256"`
	CollectedAt        time.Time                                 `json:"collected_at"`
	Request            debugVerificationInvestigationRequest     `json:"request"`
	ReleaseDiff        debugVerificationInvestigationReleaseDiff `json:"release_diff"`
	artifact           debugVerificationArtifact
}

type debugVerificationInvestigationRequest struct {
	debugVerificationEvidenceProvenance
	RequestID string                          `json:"request_id,omitempty"`
	Status    string                          `json:"status"`
	Retryable bool                            `json:"retryable,omitempty"`
	Summary   *debugSavedInvestigationRequest `json:"summary,omitempty"`
}

type debugVerificationInvestigationReleaseDiff struct {
	debugVerificationEvidenceProvenance
	DeploymentID        string           `json:"deployment_id"`
	AgainstDeploymentID string           `json:"against_deployment_id"`
	Status              string           `json:"status"`
	Retryable           bool             `json:"retryable,omitempty"`
	Summary             *api.ReleaseDiff `json:"summary,omitempty"`
}

type debugVerificationEvidenceProvenance struct {
	Source     string    `json:"source,omitempty"`
	ObservedAt time.Time `json:"observed_at,omitzero"`
}

func (p debugVerificationEvidenceProvenance) observedAt(at time.Time) time.Time {
	if p.Source == "saved" {
		return p.ObservedAt
	}
	return at
}

func (p debugVerificationEvidenceProvenance) valid() bool {
	switch p.Source {
	case "", "live":
		return p.ObservedAt.IsZero()
	case "saved":
		return !p.ObservedAt.IsZero()
	default:
		return false
	}
}

type debugVerificationInvestigationHistory struct {
	CollectedAt           time.Time
	LatestRequest         debugVerificationInvestigationRequest
	RequestAt             time.Time
	SavedRequest          debugVerificationInvestigationRequest
	RequestSavedAt        time.Time
	LatestDiff            debugVerificationInvestigationReleaseDiff
	DiffAt                time.Time
	SavedDiff             debugVerificationInvestigationReleaseDiff
	DiffSavedAt           time.Time
	LatestRequestArtifact debugVerificationArtifact
	SavedRequestArtifact  debugVerificationArtifact
	LatestDiffArtifact    debugVerificationArtifact
	SavedDiffArtifact     debugVerificationArtifact
}

func summarizeDebugVerificationInvestigations(items []debugVerificationInvestigation) debugVerificationInvestigationHistory {
	var history debugVerificationInvestigationHistory
	for _, item := range items {
		if item.CollectedAt.After(history.CollectedAt) {
			history.CollectedAt = item.CollectedAt
		}
		requestAt := item.Request.observedAt(item.CollectedAt)
		if !requestAt.Before(history.RequestAt) {
			history.LatestRequest, history.RequestAt = item.Request, requestAt
			history.LatestRequestArtifact = item.artifact
		}
		if item.Request.Status == "available" && requestAt.After(history.RequestSavedAt) {
			history.SavedRequest, history.RequestSavedAt = item.Request, requestAt
			history.SavedRequestArtifact = item.artifact
		}
		diffAt := item.ReleaseDiff.observedAt(item.CollectedAt)
		if !diffAt.Before(history.DiffAt) {
			history.LatestDiff, history.DiffAt = item.ReleaseDiff, diffAt
			history.LatestDiffArtifact = item.artifact
		}
		if item.ReleaseDiff.Status == "available" && diffAt.After(history.DiffSavedAt) {
			history.SavedDiff, history.DiffSavedAt = item.ReleaseDiff, diffAt
			history.SavedDiffArtifact = item.artifact
		}
	}
	return history
}

func (h debugVerificationInvestigationHistory) retryRequest() bool {
	return h.LatestRequest.Retryable && h.RequestSavedAt.IsZero()
}

func (h debugVerificationInvestigationHistory) retryDiff() bool {
	return h.LatestDiff.Retryable && h.DiffSavedAt.IsZero()
}

func (h debugVerificationInvestigationHistory) previousRequest() debugVerificationInvestigationRequest {
	request, at := h.LatestRequest, h.RequestAt
	if !h.RequestSavedAt.IsZero() {
		request, at = h.SavedRequest, h.RequestSavedAt
	}
	request.debugVerificationEvidenceProvenance = debugVerificationEvidenceProvenance{Source: "saved", ObservedAt: at}
	return request
}

func (h debugVerificationInvestigationHistory) previousDiff() debugVerificationInvestigationReleaseDiff {
	diff, at := h.LatestDiff, h.DiffAt
	if !h.DiffSavedAt.IsZero() {
		diff, at = h.SavedDiff, h.DiffSavedAt
	}
	diff.debugVerificationEvidenceProvenance = debugVerificationEvidenceProvenance{Source: "saved", ObservedAt: at}
	return diff
}

func investigateDebugVerification(ctx context.Context, client *api.Client, incident debugBundleReview, report debugVerificationReport, diff *debugVerificationReleaseDiff, retry *debugVerificationInvestigationHistory) (debugInvestigateResult, error) {
	item := debugVerificationInvestigation{
		SchemaVersion: debugVerificationInvestigationSchema, VerificationSHA256: report.artifactFingerprint,
		Request:     debugVerificationInvestigationRequest{Status: "not_recorded"},
		ReleaseDiff: debugVerificationInvestigationReleaseDiff{DeploymentID: diff.DeploymentID, AgainstDeploymentID: diff.AgainstDeploymentID, Status: "unavailable"},
	}
	request := report.failedRequestAction("gregale")
	if request != nil {
		item.Request.RequestID, item.Request.Status = request.RequestID, "unavailable"
	}
	result := debugInvestigateResult{Status: "unavailable"}
	readDiff := !capabilityHiddenForRunContext(ctx, cliPathCapability("deployment diff"), false)
	readRequest := request != nil && !capabilityHiddenForRunContext(ctx, cliPathCapability("debug requests inspect"), false)
	if retry != nil {
		readRequest = readRequest && retry.retryRequest()
		readDiff = readDiff && retry.retryDiff()
		item.Request, item.ReleaseDiff = retry.previousRequest(), retry.previousDiff()
	}
	if readDiff || readRequest {
		if err := confirmDebugInvestigationApp(ctx, client, incident); err != nil {
			return result, err
		}
	}
	var reads sync.WaitGroup
	if readRequest {
		reads.Go(func() {
			item.Request, result.Request = investigateVerificationRequest(ctx, client, incident, report, request.RequestID, diff.DeploymentID)
			item.Request.Source = "live"
		})
	}
	if readDiff {
		reads.Go(func() {
			item.ReleaseDiff = debugVerificationInvestigationReleaseDiff{
				debugVerificationEvidenceProvenance: debugVerificationEvidenceProvenance{Source: "live"},
				DeploymentID:                        diff.DeploymentID, AgainstDeploymentID: diff.AgainstDeploymentID, Status: "unavailable",
			}
			found, err := investigateSavedDebugReleases(ctx, client, incident, diff.DeploymentID, diff.AgainstDeploymentID)
			if err != nil {
				item.ReleaseDiff.Retryable = api.TransientReadError(err)
			} else if found.ReleaseDiff != nil {
				result.ReleaseDiff = found.ReleaseDiff
				item.ReleaseDiff.Status = "available"
				item.ReleaseDiff.Summary = summarizeVerificationReleaseDiff(*found.ReleaseDiff)
			}
		})
	}
	reads.Wait()
	item.CollectedAt = time.Now().UTC()
	result.Verifications = []debugVerificationInvestigation{item}
	switch {
	case item.Request.Status == "available" && item.ReleaseDiff.Status == "available":
		result.Status = "available"
	case item.Request.Status == "available" || item.ReleaseDiff.Status == "available":
		result.Status = "partial"
	}
	return result, nil
}

func investigateVerificationRequest(ctx context.Context, client *api.Client, incident debugBundleReview, report debugVerificationReport, id, deployment string) (debugVerificationInvestigationRequest, *debugRequestInspectOutput) {
	result := debugVerificationInvestigationRequest{RequestID: id, Status: "unavailable"}
	evidence, err := client.GetAppDebugRequestEvidence(ctx, incident.App, id)
	if debugInvestigationRequestExpired(err) {
		result.Status = "evidence_expired"
		return result, nil
	}
	if err != nil {
		result.Retryable = api.TransientReadError(err)
		return result, nil
	}
	request := evidence.Request
	if request.ID != id && request.RequestID != id {
		return result, nil
	}
	if request.EvidenceStatus == "request_id_only" {
		result.Status = "evidence_expired"
		return result, nil
	}
	if request.DeploymentID != deployment ||
		(report.Route != nil && (request.Method != report.Route.Method || request.Route != report.Route.Method+" "+report.Route.Path)) {
		return result, nil
	}
	if err := confirmDebugInvestigationRelease(ctx, client, incident.captureScope, deployment); err != nil {
		result.Retryable = api.TransientReadError(err)
		return result, nil
	}
	received, _ := time.Parse(time.RFC3339Nano, request.ReceivedAt)
	result.Status = "available"
	result.Summary = &debugSavedInvestigationRequest{
		RequestID: id, HTTPStatus: request.Status, LatencyMS: &request.LatencyMS, ReceivedAt: received,
		SpansTruncated: evidence.SpansTruncated,
	}
	if request.Guest != nil {
		result.Summary.GuestMS = &request.Guest.DurationMS
	}
	output := buildDebugRequestInspectOutput(incident.App, evidence, debugRequestInspectSelection{Mode: "request_id", RequestID: id})
	return result, &output
}

func summarizeVerificationReleaseDiff(diff api.ReleaseDiff) *api.ReleaseDiff {
	code := diff.Code
	code.CompareURL = ""
	return &api.ReleaseDiff{
		App: diff.App, Summary: diff.Summary, Code: code, Config: diff.Config, Dependencies: diff.Dependencies,
		From: &api.ReleaseDiffSide{DeploymentID: diff.From.DeploymentID, Revision: diff.From.Revision},
		To:   api.ReleaseDiffSide{DeploymentID: diff.To.DeploymentID, Revision: diff.To.Revision},
	}
}

func (d *debugIncidentDirectory) saveVerificationInvestigation(evidence debugVerificationInvestigation) (string, error) {
	data, err := json.Marshal(evidence)
	if err != nil {
		return "", err
	}
	name := debugIncidentArtifactName(debugVerificationInvestigationPrefix + evidence.VerificationSHA256 + "-")
	if len(data)+1 > debugIncidentArtifactLimit(name) {
		return "", errors.New("the investigation summary exceeds the incident artifact size limit")
	}
	if err := d.writeArtifact(name, append(data, '\n')); err != nil {
		return "", err
	}
	return filepath.Join(d.path, name), nil
}

func readDebugVerificationInvestigations(names []string, read func(string) ([]byte, error)) (map[string][]debugVerificationInvestigation, error) {
	evidence := make(map[string][]debugVerificationInvestigation)
	for _, name := range names {
		if strings.HasPrefix(name, debugSavedRecoveryDiffPrefix) || strings.HasPrefix(name, debugIncidentNotePrefix) {
			continue
		}
		data, err := read(name)
		if err != nil {
			return nil, err
		}
		item, err := decodeDebugVerificationInvestigation(name, data, debugVerificationIncidentDigest(data))
		if err != nil {
			return nil, err
		}
		evidence[item.VerificationSHA256] = append(evidence[item.VerificationSHA256], item)
	}
	return evidence, nil
}

func decodeDebugVerificationInvestigation(name string, data []byte, fingerprint string) (debugVerificationInvestigation, error) {
	var item debugVerificationInvestigation
	if err := json.Unmarshal(data, &item); err != nil {
		return item, fmt.Errorf("read %q: %w", name, err)
	}
	digest, err := hex.DecodeString(item.VerificationSHA256)
	if err != nil || len(digest) != 32 || !strings.HasPrefix(name, debugVerificationInvestigationPrefix+item.VerificationSHA256+"-") ||
		item.SchemaVersion != debugVerificationInvestigationSchema || item.CollectedAt.IsZero() {
		return item, fmt.Errorf("invalid saved verification investigation %q", name)
	}
	item.artifact = debugVerificationArtifact{Artifact: name, SHA256: fingerprint}
	return item, nil
}

func (d *debugIncidentDirectory) verificationInvestigations(report debugVerificationReport) ([]debugVerificationInvestigation, error) {
	names, err := d.artifactNames(debugVerificationInvestigationPrefix + report.artifactFingerprint + "-")
	if err != nil {
		return nil, err
	}
	evidence, err := readDebugVerificationInvestigations(names, d.readEvidence)
	if err != nil {
		return nil, err
	}
	items := evidence[report.artifactFingerprint]
	for _, item := range items {
		if !item.matches(report) {
			return nil, errors.New("the saved evidence does not match the verification targets")
		}
	}
	return items, nil
}

func (item debugVerificationInvestigation) matches(report debugVerificationReport) bool {
	diff := report.failedReplacementDiff("gregale")
	if diff == nil || item.VerificationSHA256 != report.artifactFingerprint ||
		!item.Request.valid() || !item.ReleaseDiff.valid() ||
		(item.Request.Retryable && item.Request.Status != "unavailable") ||
		(item.ReleaseDiff.Retryable && item.ReleaseDiff.Status != "unavailable") ||
		item.ReleaseDiff.DeploymentID != diff.DeploymentID || item.ReleaseDiff.AgainstDeploymentID != diff.AgainstDeploymentID {
		return false
	}
	release := item.ReleaseDiff
	switch release.Status {
	case "available":
		if s := release.Summary; s == nil || s.App != report.App || s.To.DeploymentID != diff.DeploymentID ||
			s.From == nil || s.From.DeploymentID != diff.AgainstDeploymentID {
			return false
		}
	case "unavailable":
		if release.Summary != nil {
			return false
		}
	default:
		return false
	}
	request := report.failedRequestAction("gregale")
	if request == nil {
		return item.Request.Status == "not_recorded" && item.Request.RequestID == "" && item.Request.Summary == nil
	}
	if item.Request.RequestID != request.RequestID {
		return false
	}
	switch item.Request.Status {
	case "available":
		return item.Request.Summary != nil && item.Request.Summary.RequestID == request.RequestID
	case "evidence_expired", "unavailable":
		return item.Request.Summary == nil
	default:
		return false
	}
}

func (item debugVerificationInvestigation) lines() []string {
	return append(item.requestLines(), item.releaseDiffLines()...)
}

func (item debugVerificationInvestigation) requestLines() []string {
	request := item.Request
	switch request.Status {
	case "available":
		lines := debugSavedInvestigationEvidence{Request: request.Summary}.lines()
		if request.Source == "saved" {
			lines = append([]string{"Reused request evidence from " + request.ObservedAt.Format(time.RFC3339)}, lines...)
		}
		return lines
	case "evidence_expired":
		return []string{fmt.Sprintf("Request %s has expired.", request.RequestID)}
	case "unavailable":
		return []string{fmt.Sprintf("Request %s is unavailable.", request.RequestID)}
	default:
		return []string{"The verification recorded no exact request."}
	}
}

func (item debugVerificationInvestigation) releaseDiffLines() []string {
	if diff := item.ReleaseDiff.Summary; diff != nil {
		lines := releaseDiffLines(*diff)
		if item.ReleaseDiff.Source == "saved" {
			lines = append([]string{"Reused release diff from " + item.ReleaseDiff.ObservedAt.Format(time.RFC3339)}, lines...)
		}
		return lines
	}
	return []string{fmt.Sprintf("Release diff %s → %s is unavailable.", item.ReleaseDiff.AgainstDeploymentID, item.ReleaseDiff.DeploymentID)}
}
