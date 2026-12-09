package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"reflect"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/deploymentrebuild"
	"github.com/onebox-faas/faas/pkg/safetext"
)

type rebuildWatchResult struct {
	deploymentrebuild.Watch
	WatchStatus string `json:"watch_status"`
}

func watchDeploymentRebuild(client *Client, originalID, rebuildID string, timeout time.Duration, last *deploymentrebuild.Watch) int {
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, timeout)
	defer cancel()
	command := "gregale release rebuild " + originalID + " --rebuild " + rebuildID + " --watch"
	if !jsonOutput {
		PrintProgress(osStdout, "Watching rebuild %s", rebuildID)
	}
	for ctx.Err() == nil {
		current, err := deploymentrebuild.Read(ctx, client, "", originalID, rebuildID, client.BaseURL(), last)
		switch {
		case err == nil:
			if !jsonOutput && (last == nil || !reflect.DeepEqual(*last, current)) {
				printRebuildObservation(current)
			}
			last = &current
			var repairStatus string
			if current.Repair != nil && current.Repair.Production != nil {
				repairStatus = current.Repair.Production.Status
			}
			if current.Observation.Terminal && repairStatus != "verification_pending" {
				if jsonOutput && jsonOut(writeJSON(rebuildWatchResult{Watch: current, WatchStatus: "complete"})) != 0 {
					return 1
				}
				if current.Observation.Phase == "verified" || repairStatus == "verified" {
					return 0
				}
				return 1
			}
		case ctx.Err() != nil:
			continue
		case !api.TransientReadError(err):
			if !jsonOutput {
				PrintProgress(os.Stderr, "Reopen with %s", command)
			}
			return printErr("Could not read the saved rebuild", err)
		}
		timer := time.NewTimer(deploymentrebuild.PollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	status, code := "timed_out", 1
	if errors.Is(signalCtx.Err(), context.Canceled) {
		status, code = "interrupted", 130
	}
	if jsonOutput {
		if last == nil {
			last = &deploymentrebuild.Watch{DeploymentRebuild: api.DeploymentRebuild{
				ID: rebuildID, DeploymentRebuildSource: api.DeploymentRebuildSource{OriginalDeploymentID: originalID},
			}}
		}
		if jsonOut(writeJSON(rebuildWatchResult{Watch: *last, WatchStatus: status})) != 0 {
			return 1
		}
	} else {
		PrintProgress(os.Stderr, "Watch %s. Resume with %s", strings.ReplaceAll(status, "_", " "), command)
	}
	return code
}

func printRebuildObservation(w deploymentrebuild.Watch) {
	s := w.Observation
	phase := strings.ReplaceAll(s.Phase, "_", " ")
	if w.DeploymentID == "" {
		PrintProgress(osStdout, "Rebuild %s · %s", w.ID, phase)
		return
	}
	PrintProgress(osStdout, "Deployment %s · build %s · %s", w.DeploymentID, w.BuildID, phase)
	if s.Stage != "" || w.BuildStatus != "" {
		PrintProgress(osStdout, "%s · build %s", strings.ReplaceAll(s.Stage, "_", " "), w.BuildStatus)
	}
	if w.BuildCacheStatus != "" {
		PrintProgress(osStdout, "Builder cache · %s", w.BuildCacheStatus)
	}
	if s.FailedStep != "" {
		PrintProgress(osStdout, "Failed build step · %s", s.FailedStep)
	} else if s.Step != "" {
		PrintProgress(osStdout, "Latest build step · %s", s.Step)
	}
	if s.HTTPCheck != nil {
		PrintProgress(osStdout, "Staged GET %s · HTTP %d · %s", s.HTTPCheck.Path, s.HTTPCheck.HTTPStatus, s.HTTPCheck.DeploymentID)
	}
	if s.Blocker != nil {
		PrintProgress(osStdout, "%s · %s · %s", strings.ReplaceAll(s.Blocker.Kind, "_", " "), safetext.Clean(s.Blocker.Name), s.Blocker.Status)
	}
	if s.Message != "" {
		PrintProgress(osStdout, "%s", safetext.Clean(s.Message))
	}
	if s.ReleaseURL != "" {
		PrintProgress(osStdout, "Release · %s", s.ReleaseURL)
	}
	if w.RepairSubmission != nil {
		printHostedRepairSubmission(*w.RepairSubmission)
	}
	if w.Repair != nil {
		printRebuildRepair(*w.Repair)
	}
	if p := w.Promotion; p != nil {
		if r := p.Rollback; r != nil {
			printRebuildRollback(w.App, *r)
			printRebuildDiagnosis(w.App, *p)
			return
		}
		if p.Status == deploymentrebuild.PromotionReady {
			PrintProgress(osStdout, "Promotion review · %s serving 100%% → %s at 100%%", p.PredecessorDeploymentID, p.DeploymentID)
		} else {
			PrintProgress(osStdout, "Production verification · %s · %d%% traffic · attempt %s", p.Status, p.TrafficPercent, p.AttemptID)
			if proof := p.Verification; proof != nil && proof.HTTPStatus != 0 {
				PrintProgress(osStdout, "Production GET %s · HTTP %d · %s", proof.ProductionVerificationPath(), proof.HTTPStatus, proof.ObservedDeploymentID)
			} else if f := p.Failure; f != nil {
				PrintProgress(osStdout, "Original production GET %s · HTTP %d · %s", f.Path, f.HTTPStatus, p.DeploymentID)
			}
		}
		if command := p.Command(w.App); command != "" {
			PrintProgress(osStdout, "%s", command)
		}
		printRebuildDiagnosis(w.App, *p)
	}
}

func printRebuildDiagnosis(app string, promotion deploymentrebuild.Promotion) {
	if command := promotion.DiagnosisCommand(app); command != "" {
		PrintProgress(osStdout, "Investigate failed check · %s", command)
	}
}

func printRebuildRollback(app string, r deploymentrebuild.Rollback) {
	PrintProgress(osStdout, "Production GET %s · HTTP %d · %s", r.Path, r.HTTPStatus, r.FailedID)
	if r.OperationID == "" {
		PrintProgress(osStdout, "Review rollback to %s", r.TargetID)
	} else {
		PrintProgress(osStdout, "Rollback %s · routing %s · %s now at %d%% production traffic", r.OperationID, r.Status, r.TargetID, r.TrafficPercent)
		if proof := r.Verification; proof != nil {
			if proof.HTTPStatus != 0 {
				PrintProgress(osStdout, "Restored GET %s · %s · HTTP %d · %s", r.Path, proof.Status, proof.HTTPStatus, proof.ObservedDeploymentID)
			} else {
				PrintProgress(osStdout, "Restored response verification · %s", proof.Status)
			}
		}
	}
	PrintProgress(osStdout, "%s", r.Command(app))
}
