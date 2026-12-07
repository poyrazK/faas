package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func cmdProductionReplay(ctx context.Context, client *api.Client, app, attempt, deployment, id, fixturePath string) int {
	launch := deployment != ""
	if !launch && fixturePath != "" {
		return printErr("Invalid production replay", errors.New("--fixture-file requires --recheck"))
	}
	if id != "" {
		parsed, err := uuid.Parse(id)
		if err != nil || parsed == uuid.Nil || parsed.String() != id {
			return printErr("Invalid production replay", errors.New("--replay-id requires a lowercase UUID"))
		}
	}
	if !launch {
		result, err := client.GetProductionReplay(ctx, app, attempt, id)
		if err != nil {
			return printErr("Could not read production replay", err)
		}
		return outputProductionReplay(result)
	}
	if !api.ValidDeploymentResponseCheckID(deployment) {
		return printErr("Invalid production replay target", errors.New("pass the deployment ID reported by diagnosis"))
	}
	fixture, err := readProductionReplayFixture(fixturePath)
	if err != nil {
		return printErr("Invalid replay fixture", err)
	}
	if id == "" {
		id = uuid.NewString()
	}
	_, _ = fmt.Fprintf(osStderr, "Read replay: gregale release diagnose --app %s --from-promotion %s --replay-id %s\n", app, attempt, id)
	result, err := client.StartProductionReplay(ctx, app, attempt, id, api.ProductionReplayRequest{DeploymentID: deployment, Fixture: fixture})
	if err != nil {
		return printErr("Could not start production replay", err)
	}
	wait, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for result.Status == "pending" {
		select {
		case <-wait.Done():
			return outputProductionReplay(result)
		case <-ticker.C:
			updated, err := client.GetProductionReplay(wait, app, attempt, id)
			if err != nil {
				if wait.Err() != nil {
					return outputProductionReplay(result)
				}
				return printErr("Could not read production replay", err)
			}
			result = updated
		}
	}
	return outputProductionReplay(result)
}

func readProductionReplayFixture(path string) ([]byte, error) {
	if path == "" {
		return []byte("{}"), nil
	}
	file, err := openCustomerFile(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, api.APISandboxSeedMaxBytes+1))
	if err != nil || len(raw) > api.APISandboxSeedMaxBytes {
		return nil, errors.New("use a JSON fixture file of up to 8192 bytes")
	}
	return raw, nil
}

func outputProductionReplay(result api.ProductionReplay) int {
	if jsonOutput {
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "Production replay %s · %s · %s %s · release %s\n", result.ID, result.Status, result.Method, result.Path, result.DeploymentID)
		if result.CheckedAt != nil {
			_, _ = fmt.Fprintf(osStdout, "  HTTP %d · %s · isolated deployment %s\n", result.HTTPStatus, result.CheckedAt.Format(time.RFC3339), result.IsolatedDeploymentID)
		}
		if result.Blocker != "" {
			_, _ = fmt.Fprintf(osStdout, "  Blocker %s\n", result.Blocker)
		}
	}
	if result.Status == "unavailable" {
		return 1
	}
	return 0
}
