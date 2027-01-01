package main

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/whycopy"
)

// Human-only projection: retain no log excerpts, input, or deployment payload.
type inspectFailureOverview struct {
	DeploymentID string
	Candidate    bool
	Cause        string
	Recovery     string
	// Error is the failure's own text when Cause is only the catalog's copy
	// for its code: it holds the status or exit code that copy cannot know.
	Error string
	// CrashedSince is set when the release's process crashed: its output is
	// in the runtime logs from this time, not in the deployment log.
	CrashedSince string
}

func inspectPersistedFailure(deployment, candidate *api.DeploymentResponse) *inspectFailureOverview {
	failed := deployment
	isCandidate := false
	if candidate != nil {
		failed, isCandidate = candidate, true
	}
	if failed == nil || failed.Status != "failed" {
		return nil
	}
	cause := firstInspectFailureText(failed.ErrorWhy, failed.Error, failed.ErrorHint)
	recovery := firstInspectFailureText(failed.ErrorFix, failed.ErrorHint)
	if cause == "" && recovery == "" {
		return nil
	}
	if cause == recovery {
		recovery = ""
	}
	overview := &inspectFailureOverview{DeploymentID: failed.ID, Candidate: isCandidate, Cause: cause, Recovery: recovery}
	if whycopy.IsGeneral(failed.ErrorCode, failed.ErrorWhy) {
		overview.Error = firstInspectFailureText(failed.Error)
	}
	if failed.ErrorCode == api.CodeAppStartupCrash {
		overview.CrashedSince = "30m"
		if created, err := time.Parse(time.RFC3339Nano, failed.CreatedAt); err == nil {
			overview.CrashedSince = created.UTC().Truncate(time.Second).Format(time.RFC3339)
		}
	}
	return overview
}

func firstInspectFailureText(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return compactInspectFailureText(value)
		}
	}
	return ""
}

func compactInspectFailureText(value string) string {
	// oneLine caps a table cell at 120 characters, which cut a deploy error
	// just before the port it named (prod hunt r185).
	value = strings.Join(strings.Fields(redactErrorText(value)), " ")
	// Strip terminal control characters from persisted free-form explanations.
	value = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || r >= 128 && r <= 159 {
			return -1
		}
		return r
	}, value)
	runes := []rune(value)
	if len(runes) > 400 {
		return string(runes[:400]) + "…"
	}
	return value
}

func renderInspectFailureOverview(w io.Writer, failure *inspectFailureOverview) {
	if failure == nil {
		return
	}
	label := "Failed deployment"
	if failure.Candidate {
		label = "Failed candidate (serving release remains active)"
	}
	_, _ = fmt.Fprintf(w, "  %s: %s\n", label, compactInspectFailureText(failure.DeploymentID))
	if failure.Cause != "" {
		_, _ = fmt.Fprintf(w, "  Persisted cause: %s\n", failure.Cause)
	}
	if failure.Error != "" {
		_, _ = fmt.Fprintf(w, "  Error: %s\n", failure.Error)
	}
	if failure.Recovery != "" {
		_, _ = fmt.Fprintf(w, "  Recovery: %s\n", failure.Recovery)
	}
}
