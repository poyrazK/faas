package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

func cmdProductionReplayComparison(ctx context.Context, client *api.Client, app, attempt, baseline, candidate, id, fixturePath string) int {
	if id != "" {
		parsed, err := uuid.Parse(id)
		if err != nil || parsed == uuid.Nil || parsed.String() != id {
			return printErr("Invalid replay comparison", errors.New("--comparison-id requires a lowercase UUID"))
		}
	}
	if baseline == "" && candidate == "" && fixturePath == "" {
		result, err := client.GetProductionReplayComparison(ctx, app, attempt, id)
		if err != nil {
			return printErr("Could not read replay comparison", err)
		}
		return outputProductionReplayComparison(result)
	}
	if !api.ValidDeploymentResponseCheckID(baseline) || !api.ValidDeploymentResponseCheckID(candidate) {
		return printErr("Invalid replay comparison", errors.New("use --compare-with and --recheck with the two deployment IDs reported by diagnosis"))
	}
	fixture, err := readProductionReplayFixture(fixturePath)
	if err != nil {
		return printErr("Invalid replay fixture", err)
	}
	if id == "" {
		id = uuid.NewString()
	}
	_, _ = fmt.Fprintf(osStderr, "Read comparison: gregale release diagnose --app %s --from-promotion %s --comparison-id %s\n", app, attempt, id)
	result, err := client.StartProductionReplayComparison(ctx, app, attempt, id, api.ProductionReplayComparisonRequest{
		BaselineDeploymentID:    baseline,
		ProductionReplayRequest: api.ProductionReplayRequest{DeploymentID: candidate, Fixture: fixture},
	})
	if err != nil {
		return printErr("Could not start replay comparison", err)
	}
	wait, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for result.Status == "pending" {
		select {
		case <-wait.Done():
			return outputProductionReplayComparison(result)
		case <-ticker.C:
			updated, err := client.GetProductionReplayComparison(wait, app, attempt, id)
			if err != nil {
				if wait.Err() != nil {
					return outputProductionReplayComparison(result)
				}
				return printErr("Could not read replay comparison", err)
			}
			result = updated
		}
	}
	return outputProductionReplayComparison(result)
}

func outputProductionReplayComparison(result api.ProductionReplayComparison) int {
	repairCommand := ""
	if result.ReproducesRegression() {
		repair := previewrepro.ProductionRepair{App: result.App, ComparisonID: result.ID}
		repairCommand = configuredPreviewRepairCommand(repair.Handoff().StartRepairCommand)
	}
	if jsonOutput {
		out := struct {
			api.ProductionReplayComparison
			StartRepairCommand string `json:"start_repair_command,omitempty"`
		}{result, repairCommand}
		if code := jsonOut(writeJSON(out)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "Production replay comparison %s · %s · %s %s\n",
			result.ID, result.Status, result.Candidate.Method, result.Candidate.Path)
		for i, side := range [2]api.ProductionReplay{result.Baseline, result.Candidate} {
			_, _ = fmt.Fprintf(osStdout, "  %s %s", [2]string{"Last passing", "Candidate"}[i], side.DeploymentID)
			switch side.Status {
			case "replayed":
				_, _ = fmt.Fprintf(osStdout, " · HTTP %d · isolated deployment %s\n", side.HTTPStatus, side.IsolatedDeploymentID)
			case "unavailable":
				_, _ = fmt.Fprintf(osStdout, " · %s\n", side.Blocker)
			default:
				_, _ = fmt.Fprintf(osStdout, " · %s\n", side.Status)
			}
		}
		_, _ = fmt.Fprintf(osStdout, "  Release diff  %s\n", result.ReleaseDiffCommand)
		if repairCommand != "" {
			_, _ = fmt.Fprintf(osStdout, "  Start repair  %s\n", repairCommand)
		}
	}
	if result.Status == "unavailable" {
		return 1
	}
	return 0
}
