package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectreadprobe"
)

func runObjectStorageReadProbe(ctx context.Context, client bindingInventoryProbeClient, slug string, spec objectreadprobe.Spec, pollInterval, waitTimeout time.Duration) int {
	inventory, err := client.GetAppBindingInventory(ctx, slug, "")
	if err != nil {
		return printErr("Could not load app bindings", err)
	}
	if !sameBindingDeployment(inventory.VerificationDeploymentID, inventory.RequestedDeploymentID) || inventory.VerificationScope == "" {
		return printErr("Invalid restored-object deployment", errors.New("an exact verification deployment and scope are required"))
	}
	interruptCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	waitCtx, cancel := context.WithTimeout(interruptCtx, waitTimeout)
	defer cancel()
	command := spec.Args()
	task, err := client.CreateAppTask(waitCtx, slug, api.CreateAppTaskRequest{
		SmokeDeploymentID: inventory.RequestedDeploymentID,
		Command:           command, TimeoutSeconds: bindingProbeTaskTimeoutSeconds, MaxOutputBytes: 4096,
	})
	if err != nil {
		return printErr("Could not start restored-object check", err)
	}
	id, appID := task.ID, task.AppID
	for {
		if appID == "" || validateSmokeTask(task, id, appID, inventory.RequestedDeploymentID, inventory.VerificationScope, command) != nil {
			cancelSmokeTask(waitCtx, client, slug, api.AppTaskResponse{ID: id})
			return printErr("Invalid restored-object task", errors.New("task does not match the selected deployment, scope, or object check"))
		}
		if task.Status.Terminal() {
			break
		}
		select {
		case <-waitCtx.Done():
			if interruptCtx.Err() != nil {
				cancelSmokeTask(waitCtx, client, slug, task)
				return 130
			}
			return printErr("Restored-object check is still running", waitCtx.Err())
		case <-time.After(pollInterval):
		}
		task, err = client.GetAppTask(waitCtx, slug, id)
		if err != nil {
			if interruptCtx.Err() != nil {
				cancelSmokeTask(waitCtx, client, slug, api.AppTaskResponse{ID: id})
				return 130
			}
			return printErr("Could not read restored-object check status", err)
		}
	}
	report := completeObjectStorageReadReport(task, spec)
	report.App, report.TaskID, report.DeploymentID = slug, task.ID, task.DeploymentID
	if jsonOutput {
		if err := writeJSON(report); err != nil {
			return jsonOut(err)
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "Restored-object check for %s (%s): %s\n", slug, task.DeploymentID, report.Code)
	}
	if report.Passed {
		return 0
	}
	return 1
}

func completeObjectStorageReadReport(task api.AppTaskResponse, spec objectreadprobe.Spec) api.ObjectStorageReadProbeReport {
	report := api.ObjectStorageReadProbeReport{Prefix: spec.Prefix, Code: "invalid_probe_report"}
	var guest api.ObjectStorageReadProbeReport
	if task.OutputTruncated || len(task.StdoutTail) > 4096 || json.Unmarshal([]byte(task.StdoutTail), &guest) != nil ||
		guest.Prefix != spec.Prefix || guest.Bytes < 0 || guest.Bytes > objectreadprobe.MaxBytes {
		return report
	}
	if task.Status == api.AppTaskStatusSucceeded && task.ExitCode != nil && *task.ExitCode == 0 && task.Failure == nil &&
		guest.Passed && guest.Code == "verified" && guest.SHA256 == spec.SHA256 {
		report.Passed, report.Code, report.Bytes, report.SHA256 = true, "verified", guest.Bytes, guest.SHA256
	}
	if task.Status == api.AppTaskStatusFailed && task.ExitCode != nil && *task.ExitCode != 0 && !guest.Passed && guest.SHA256 == "" {
		switch guest.Code {
		case "binding_unavailable", "wrong_bucket", "access_denied", "object_missing", "checksum_mismatch", "object_too_large", "connection_failed", "read_failed":
			report.Code = guest.Code
		}
	}
	return report
}
