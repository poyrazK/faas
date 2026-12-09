//go:build linux

package main

import (
	"context"
	"encoding/json"
	"io"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apptaskproto"
	"github.com/onebox-faas/faas/pkg/bindingprobe"
	"github.com/onebox-faas/faas/pkg/objectreadprobe"
)

func isObjectStorageBindingProbeCommand(req apptaskproto.Request) bool {
	return len(req.Command) > 0 && (req.Command[0] == api.AppTaskObjectStorageBindingProbeCommand || req.Command[0] == api.AppTaskObjectStorageWriteProbeCommand)
}

func executeObjectStorageReadProbe(ctx context.Context, req apptaskproto.Request, manifest api.AppManifest, secrets, apiEnv map[string]string, stdout io.Writer) (apptaskproto.Result, error) {
	spec, ok := objectreadprobe.Parse(req.Command, req.CommandShell)
	if !ok || !api.ValidObjectStorageBindingPrefix(spec.Prefix) {
		return appTaskInfraFailure("invalid_request", "invalid object-storage read probe request", 1), nil
	}
	env := BuildEnvWithSecrets(os.Environ(), manifest, secrets, apiEnv)
	report := bindingprobe.ObjectStorageRead(ctx, spec, func(key string) string { return appTaskEnvValue(env, key) })
	if err := json.NewEncoder(stdout).Encode(report); err != nil {
		return apptaskproto.Result{}, err
	}
	if report.Passed {
		exitCode := 0
		return apptaskproto.Result{Status: apptaskproto.StatusSucceeded, ExitCode: &exitCode}, nil
	}
	return appTaskInfraFailure(report.Code, "object-storage read probe failed", 1), nil
}

func executeObjectStorageBindingProbeCommand(ctx context.Context, req apptaskproto.Request, manifest api.AppManifest, secrets, apiEnv map[string]string, stdout io.Writer) (apptaskproto.Result, error) {
	write := api.IsObjectStorageWriteProbeCommand(req.Command, req.CommandShell)
	if !write && (req.CommandShell || len(req.Command) != 2 || req.Command[0] != api.AppTaskObjectStorageBindingProbeCommand) {
		return appTaskInfraFailure("object_storage_binding_probe_failed", "invalid platform object-storage binding probe request", 1), nil
	}
	env := BuildEnvWithSecrets(os.Environ(), manifest, secrets, apiEnv)
	getenv := func(key string) string { return appTaskEnvValue(env, key) }
	var report api.ObjectStorageBindingProbeReport
	if write {
		report = bindingprobe.ObjectStorageWrite(ctx, req.Command[1], req.Command[2], getenv)
	} else {
		report = bindingprobe.ObjectStorage(ctx, req.Command[1], getenv)
	}
	if err := json.NewEncoder(stdout).Encode(report); err != nil {
		return apptaskproto.Result{}, err
	}
	exitCode := 0
	if report.Passed() {
		return apptaskproto.Result{Status: apptaskproto.StatusSucceeded, ExitCode: &exitCode}, nil
	}
	exitCode = 1
	return apptaskproto.Result{Status: apptaskproto.StatusFailed, ExitCode: &exitCode,
		FailureCode: "object_storage_binding_probe_failed", FailureMessage: report.Error}, nil
}
