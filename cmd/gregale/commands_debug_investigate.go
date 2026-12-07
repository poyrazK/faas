package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const debugInvestigateSchema = "gregale.debug.incident-investigation/v1"
const debugInvestigateVerificationSHAHelp = "select the verification with this exact SHA-256 (requires --incident-dir)"
const debugInvestigateAgainstSHAHelp = "save a recovery diff against this failed check (requires --verification-sha256 and --save)"
const debugInvestigateSaveHelp = "save evidence alongside the selected verification"

type debugInvestigateReceipt struct {
	SchemaVersion      string                      `json:"schema_version"`
	IncidentDir        string                      `json:"incident_dir"`
	App                string                      `json:"app"`
	Scope              string                      `json:"scope,omitempty"`
	Finding            string                      `json:"finding,omitempty"`
	Investigation      *debugIncidentInvestigation `json:"investigation,omitempty"`
	Result             debugInvestigateResult      `json:"result"`
	SavedArtifact      string                      `json:"saved_artifact,omitempty"`
	VerificationSHA256 string                      `json:"verification_sha256,omitempty"`
	AgainstSHA256      string                      `json:"against_sha256,omitempty"`
}

type debugInvestigateResult struct {
	Status        string                           `json:"status"`
	Message       string                           `json:"message,omitempty"`
	Request       *debugRequestInspectOutput       `json:"request,omitempty"`
	ReleaseDiff   *api.ReleaseDiff                 `json:"release_diff,omitempty"`
	SavedEvidence *debugSavedInvestigationEvidence `json:"saved_evidence,omitempty"`
	Verifications []debugVerificationInvestigation `json:"verification_evidence,omitempty"`
}

func cmdDebugInvestigate(args []string) int {
	fs := newFlagSet("debug investigate", flag.ContinueOnError)
	selector := addDebugIncidentSelector(fs)
	verificationSHA := fs.String("verification-sha256", "", debugInvestigateVerificationSHAHelp)
	againstSHA := fs.String("against-sha256", "", debugInvestigateAgainstSHAHelp)
	offline := fs.Bool("offline", false, "show saved evidence without making API calls")
	save := fs.Bool("save", false, debugInvestigateSaveHelp)
	retryMissing := fs.Bool("retry-missing", false, "retry and save only missing evidence with a retryable read")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if err := selector.validate(fs); err != nil {
		return printErr("Invalid investigate options", err)
	}
	var pinned, recoveryPair bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "verification-sha256":
			pinned = true
		case "against-sha256":
			recoveryPair = true
		}
	})
	if recoveryPair && (!pinned || !*save || *retryMissing) {
		return printErr("Invalid investigate options", errors.New("use --against-sha256 with --verification-sha256 and --save"))
	}
	if pinned {
		if selector.directory == "" {
			return printErr("Invalid investigate options", errors.New("--verification-sha256 requires --incident-dir DIR"))
		}
		sha, err := normalizeDebugIncidentSHA256(*verificationSHA, "--verification-sha256")
		if err != nil {
			return printErr("Invalid verification fingerprint", err)
		}
		*verificationSHA = sha
	}
	if recoveryPair {
		sha, err := normalizeDebugIncidentSHA256(*againstSHA, "--against-sha256")
		if err != nil {
			return printErr("Invalid verification fingerprint", err)
		}
		*againstSHA = sha
	}
	if *save && *offline {
		return printErr("Invalid investigate options", errors.New("--save requires live evidence collection. Omit --offline"))
	}
	if *retryMissing && *offline {
		return printErr("Invalid investigate options", errors.New("--retry-missing requires live evidence collection. Omit --offline"))
	}
	selected, err := selector.selectDirectory()
	if err != nil {
		return printErr("Could not select an incident directory", err)
	}
	dir, err := openDebugIncidentDirectory(selected.IncidentDir, false)
	if err != nil {
		return printErr("Could not open incident directory", err)
	}
	defer func() { _ = dir.root.Close() }()
	captures, incident, err := dir.captureHistory()
	if err != nil {
		return printErr("Could not read capture history", err)
	}
	if selector.latest && (incident.App != selected.App || incident.Scope != selected.Scope) {
		return printErr("Could not select the latest incident", errors.New("the saved app or environment changed during selection"))
	}
	if recoveryPair {
		return collectDebugRecoveryDiff(dir, captures, debugRecoveryDiffPins{CurrentSHA256: *verificationSHA, PreviousSHA256: *againstSHA})
	}
	var verification debugVerificationReport
	if pinned {
		names, err := dir.reportNames()
		if err != nil {
			return printErr("Could not read verification history", err)
		}
		match := readDebugPinnedVerifications(captures, names, dir.readArtifact, *verificationSHA)[*verificationSHA]
		if err := match.selectionError("verification", *verificationSHA); err != nil {
			return printErr("Could not open pinned verification", err)
		}
		verification, incident = match.report, match.capture
	} else if incident.Verification.Ready {
		verification, err = dir.latestReport(incident.incidentDigest)
		if err != nil && !errors.Is(err, errNoIncidentVerificationReports) {
			return printErr("Could not read verification history", err)
		}
		if verification.RecoveryVerification != nil {
			if _, err := debugHandoffAssociation(incident, verification); err != nil {
				return printErr("Could not match the saved verification", err)
			}
		}
	}
	diff := verification.failedReplacementDiff("gregale")
	if pinned && diff == nil {
		return printErr("No failed replacement to investigate", errors.New("the pinned verification is not a failed replacement with an exact release pair"))
	}
	lead := incident.investigation
	receipt := debugInvestigateReceipt{
		SchemaVersion: debugInvestigateSchema, IncidentDir: dir.path, App: incident.App, Scope: incident.Scope,
		Finding: incident.Finding, Investigation: lead, VerificationSHA256: *verificationSHA,
	}
	if diff != nil {
		receipt.Investigation = nil
	}
	var retry *debugVerificationInvestigationHistory
	if *retryMissing {
		if diff == nil {
			return printErr("No failed replacement to investigate", errors.New("--retry-missing requires a failed replacement verification with an exact release pair"))
		}
		items, err := dir.verificationInvestigations(verification)
		if err != nil {
			return printErr("Could not read saved verification evidence", err)
		}
		history := summarizeDebugVerificationInvestigations(items)
		if !history.retryRequest() && !history.retryDiff() {
			receipt.Result = debugInvestigateResult{
				Status: "saved_only", Message: "There are no missing evidence reads marked retryable.", Verifications: items,
			}
			if len(items) == 0 {
				receipt.Result.Message = "This verification has no saved read results. Collect evidence with --save."
			}
			return renderDebugInvestigate(receipt)
		}
		retry = &history
	}
	if *offline {
		if diff != nil {
			items, err := dir.verificationInvestigations(verification)
			if err != nil {
				return printErr("Could not read saved verification evidence", err)
			}
			receipt.Result = debugInvestigateResult{
				Status: "saved_only", Message: "This verification has no saved investigation evidence.", Verifications: items,
			}
			if len(items) != 0 {
				receipt.Result.Message = ""
			}
			return renderDebugInvestigate(receipt)
		}
		saved := incident.savedEvidence
		message := "Showing evidence from the saved capture."
		if saved == nil {
			saved = &debugSavedInvestigationEvidence{CapturedAt: incident.CapturedAt}
			if incident.Route != nil && incident.Route.Valid() {
				saved.Route = *incident.Route
			}
			message = "The saved capture has no additional details for this investigation."
		}
		receipt.Result = debugInvestigateResult{Status: "saved_only", Message: message, SavedEvidence: saved}
		return renderDebugInvestigate(receipt)
	}
	if *save && diff == nil {
		return printErr("No failed replacement to investigate", errors.New("--save requires a failed replacement verification with an exact release pair"))
	}
	var liveCommand string
	switch {
	case diff != nil:
	case lead != nil && lead.RequestID != "":
		liveCommand = "debug requests inspect"
	case lead != nil && lead.DeploymentID != "":
		liveCommand = "deployment diff"
	default:
		receipt.Result = debugInvestigateResult{Status: "no_action", Message: "This capture has no saved request or release comparison to open."}
		return renderDebugInvestigate(receipt)
	}
	if incident.captureScope.AppID == "" || incident.Scope == "" ||
		(diff == nil && lead.RequestID != "" && (incident.Route == nil || !incident.Route.Valid() || len(incident.ServingReleases) == 0)) {
		receipt.Result = debugInvestigateResult{Status: "no_action", Message: "The capture lacks the saved scope needed to open live evidence."}
		return renderDebugInvestigate(receipt)
	}
	if liveCommand != "" && capabilityHiddenForRun(cliPathCapability(liveCommand), false) {
		return unknownCommand(liveCommand)
	}
	client, code := openDebugInvestigationClient()
	if client == nil {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), api.DefaultClientTimeout)
	defer cancel()
	if diff != nil {
		result, err := investigateDebugVerification(ctx, client, incident, verification, diff, retry)
		if err != nil {
			return printErr("Could not confirm the saved app", err)
		}
		receipt.Result = result
		item := result.Verifications[0]
		if (retry == nil && *save) || (retry != nil && (item.Request.Source == "live" || item.ReleaseDiff.Source == "live")) {
			receipt.SavedArtifact, err = dir.saveVerificationInvestigation(item)
			if err != nil {
				return printErr("Could not save verification evidence", err)
			}
		}
		return renderDebugInvestigate(receipt)
	}
	if err := confirmDebugInvestigationApp(ctx, client, incident); err != nil {
		return printErr("Could not confirm the saved app", err)
	}
	if lead.RequestID != "" {
		receipt.Result, err = investigateSavedDebugRequest(ctx, client, incident, lead.RequestID)
	} else {
		receipt.Result, err = investigateSavedDebugReleases(ctx, client, incident, lead.DeploymentID, lead.Against)
	}
	if err != nil {
		return printErr("Could not open saved investigation evidence", err)
	}
	return renderDebugInvestigate(receipt)
}

func openDebugInvestigationClient() (*api.Client, int) {
	if err := validateSelectedProfile(); err != nil {
		return nil, printErr("Invalid connection profile", err)
	}
	if code, stop := connectionPreflight("debug"); stop {
		return nil, code
	}
	client, err := authedClient()
	if err != nil {
		return nil, printErr("Not logged in", err)
	}
	return client, 0
}

func confirmDebugInvestigationApp(ctx context.Context, client *api.Client, incident debugBundleReview) error {
	app, err := client.GetApp(ctx, incident.App)
	if err != nil {
		return err
	}
	if app.Slug != incident.App || app.ID != incident.captureScope.AppID ||
		(incident.captureScope.ProjectID != "" && app.ProjectID != incident.captureScope.ProjectID) {
		return errors.New("the app or project identity has changed")
	}
	return nil
}

func debugInvestigationRequestExpired(err error) bool {
	var failure *api.APIError
	// A different 404 can mean the debugger API is disabled on this server.
	return errors.As(err, &failure) && failure.Problem.Status == http.StatusNotFound &&
		failure.Problem.Code == api.CodeNotFound && failure.Problem.Detail == "request telemetry not found"
}

func investigateSavedDebugRequest(ctx context.Context, client *api.Client, incident debugBundleReview, id string) (debugInvestigateResult, error) {
	evidence, err := client.GetAppDebugRequestEvidence(ctx, incident.App, id)
	expired := debugInvestigateResult{
		Status: "evidence_expired", Message: "Live evidence for the saved request is no longer retained.",
		SavedEvidence: incident.savedEvidence,
	}
	if err != nil {
		if debugInvestigationRequestExpired(err) {
			return expired, nil
		}
		return debugInvestigateResult{}, err
	}
	request := evidence.Request
	if request.EvidenceStatus == "request_id_only" && (request.ID == id || request.RequestID == id) {
		return expired, nil
	}
	route := *incident.Route
	if request.ID != id || request.Method != route.Method || request.Route != route.Method+" "+route.Path ||
		!slices.Contains(incident.ServingReleases, request.DeploymentID) {
		return debugInvestigateResult{}, errors.New("the retained request does not match the saved request, route, and serving release")
	}
	if err := confirmDebugInvestigationRelease(ctx, client, incident.captureScope, request.DeploymentID); err != nil {
		return debugInvestigateResult{}, err
	}
	result := buildDebugRequestInspectOutput(incident.App, evidence, debugRequestInspectSelection{Mode: "request_id", RequestID: id})
	return debugInvestigateResult{Status: "available", Request: &result}, nil
}

func investigateSavedDebugReleases(ctx context.Context, client *api.Client, incident debugBundleReview, current, baseline string) (debugInvestigateResult, error) {
	for _, id := range []string{current, baseline} {
		if err := confirmDebugInvestigationRelease(ctx, client, incident.captureScope, id); err != nil {
			return debugInvestigateResult{}, err
		}
	}
	diff, err := client.GetReleaseDiff(ctx, current, baseline)
	if err != nil {
		return debugInvestigateResult{}, err
	}
	if diff.App != incident.App || diff.To.DeploymentID != current || diff.From == nil || diff.From.DeploymentID != baseline {
		return debugInvestigateResult{}, errors.New("the release comparison does not match the saved app and release pair")
	}
	return debugInvestigateResult{Status: "available", ReleaseDiff: &diff}, nil
}

func confirmDebugInvestigationRelease(ctx context.Context, client *api.Client, scope debugCaptureScope, id string) error {
	deployment, err := client.GetDeployment(ctx, id)
	if err != nil {
		return err
	}
	if deployment.ID != id || deployment.AppID != scope.AppID || scopeOrDefault(deployment.Scope) != scope.Scope {
		return errors.New("the deployment does not match the saved app and environment")
	}
	return nil
}

func renderDebugInvestigate(receipt debugInvestigateReceipt) int {
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	var out strings.Builder
	_, _ = fmt.Fprintf(&out, "Incident directory %q\n%s (%s)\n", receipt.IncidentDir, receipt.App, receipt.Scope)
	if receipt.VerificationSHA256 != "" {
		_, _ = fmt.Fprintf(&out, "Verification SHA-256  %s\n", receipt.VerificationSHA256)
	}
	if receipt.AgainstSHA256 != "" {
		_, _ = fmt.Fprintf(&out, "Compared against SHA-256  %s\n", receipt.AgainstSHA256)
	}
	if lead := receipt.Investigation; lead != nil {
		_, _ = fmt.Fprintf(&out, "Where to look first  %s\n  %s\n\n", lead.Label, lead.Summary)
	} else if receipt.Finding != "" {
		_, _ = fmt.Fprintln(&out, receipt.Finding)
	}
	switch {
	case len(receipt.Result.Verifications) != 0:
		if receipt.Result.Message != "" {
			_, _ = fmt.Fprintln(&out, receipt.Result.Message)
		}
		for _, item := range receipt.Result.Verifications {
			_, _ = fmt.Fprintf(&out, "\nVerification evidence collected %s\n", item.CollectedAt.Format(time.RFC3339))
			if request := receipt.Result.Request; request != nil {
				renderDebugRequestInspect(&out, receipt.App, request.Evidence, request.Selection)
			} else {
				_, _ = fmt.Fprintln(&out, strings.Join(item.requestLines(), "\n"))
			}
			if diff := receipt.Result.ReleaseDiff; diff != nil {
				_, _ = fmt.Fprintln(&out, strings.Join(releaseDiffLines(*diff), "\n"))
			} else {
				_, _ = fmt.Fprintln(&out, strings.Join(item.releaseDiffLines(), "\n"))
			}
		}
	case receipt.Result.Request != nil:
		request := receipt.Result.Request
		renderDebugRequestInspect(&out, receipt.App, request.Evidence, request.Selection)
	case receipt.Result.ReleaseDiff != nil:
		_, _ = fmt.Fprintln(&out, strings.Join(releaseDiffLines(*receipt.Result.ReleaseDiff), "\n"))
	default:
		_, _ = fmt.Fprintln(&out, receipt.Result.Message)
		if saved := receipt.Result.SavedEvidence; saved != nil {
			saved.render(&out)
		}
	}
	if receipt.SavedArtifact != "" {
		if receipt.Result.Status == "saved_only" {
			_, _ = fmt.Fprintf(&out, "\nRead saved verification evidence from %q.\n", receipt.SavedArtifact)
		} else {
			_, _ = fmt.Fprintf(&out, "\nSaved verification evidence to %q.\n", receipt.SavedArtifact)
		}
	}
	if _, err := fmt.Fprint(osStdout, mcpSafeTerminalText(out.String())); err != nil {
		return printErr("Could not write the investigation result", err)
	}
	return 0
}
