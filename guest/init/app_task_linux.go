//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apptaskproto"
	"github.com/onebox-faas/faas/pkg/jobresult"
	"github.com/onebox-faas/faas/pkg/rehearsalcommand"
	"golang.org/x/sys/unix"
)

const (
	VsockAppTaskPort            uint32 = apptaskproto.VsockPort
	VsockAppTaskBindCID                = 0xffffffff
	AppTaskManifestPath                = "/etc/faas/app-task.json"
	appTaskManifestRelativePath        = "etc/faas/app-task.json"
	appTaskManifestKind                = "app_task"
	appTaskManifestVersion             = 1
	appTaskTerminationGrace            = 2 * time.Second
	appTaskResultDeliveryGrace         = 5 * time.Second
)

type appTaskManifest struct {
	Kind    string `json:"kind"`
	Version int    `json:"version"`
}

func validateAppTaskManifest(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var marker appTaskManifest
	if err := decoder.Decode(&marker); err != nil {
		return err
	}
	if marker.Kind != appTaskManifestKind || marker.Version != appTaskManifestVersion {
		return fmt.Errorf("kind=%q version=%d", marker.Kind, marker.Version)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("trailing data")
		}
		return err
	}
	return nil
}

func listenAppTaskHook() (net.Listener, error) {
	return listenGuestVsock(VsockAppTaskPort)
}

func serveAppTaskOnce(ctx context.Context, ln net.Listener, handler apptaskproto.Handler, interactive apptaskproto.InteractiveHandler) error {
	if ln == nil || handler == nil {
		return errors.New("app task listener is not configured")
	}
	conn, err := ln.Accept()
	if err != nil {
		return fmt.Errorf("app task vsock accept: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if err := apptaskproto.ServeSession(ctx, conn, handler, interactive); err != nil {
		return err
	}
	return awaitAppTaskHostClose(ctx, conn)
}

// A successful vsock write only queues the terminal frame. Powering off here
// can discard it before the host reads it. The one-shot host closes its session
// after consuming the result; wait for that close before halting the guest.
// A missing or stalled host must still leave this disposable VM bounded.
// An interactive (ADR-1037) host may still have stdin frames in flight when the
// result is written, so trailing bytes are discarded rather than treated as a
// reason to halt before the host has read the result.
func awaitAppTaskHostClose(ctx context.Context, conn net.Conn) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	deliveryCtx, cancel := context.WithTimeout(ctx, appTaskResultDeliveryGrace)
	defer cancel()
	stop := context.AfterFunc(deliveryCtx, func() { _ = conn.Close() })
	defer stop()
	_, err := io.Copy(io.Discard, conn)
	if contextErr := deliveryCtx.Err(); contextErr != nil {
		return contextErr
	}
	return err
}

var poweroffAppTask = func() error {
	unix.Sync()
	return unix.Reboot(unix.LINUX_REBOOT_CMD_POWER_OFF)
}

func runAppTaskGuest(log *slog.Logger) error {
	if log == nil {
		log = slog.Default()
	}
	// One-off commands receive the same loopback platform bindings as the app
	// process. Both proxies fail soft, matching the ordinary app boot contract.
	if err := startWorkloadIdentityProxy(log); err != nil {
		log.Warn("app task workload identity proxy unavailable", "err", err)
	}
	if err := startEventPublishProxy(log); err != nil {
		log.Warn("app task event publish proxy unavailable", "err", err)
	}
	if err := startOutboundRelay(log); err != nil {
		log.Warn("app task outbound relay unavailable", "err", err)
	}
	ln, err := listenAppTaskHook()
	if err != nil {
		// Power-off halts before boot() can report the error, so log it here.
		log.Error("app task listener unavailable", "err", err)
		_ = poweroffAppTask()
		return err
	}
	defer func() { _ = ln.Close() }()
	serveErr := serveAppTaskOnce(context.Background(), ln, appTaskHandler(log), appTaskInteractiveHandler(log))
	if serveErr != nil {
		log.Warn("app task guest exchange failed", "err", serveErr)
	} else {
		log.Info("app task guest exchange complete")
	}
	if powerErr := poweroffAppTask(); powerErr != nil {
		if serveErr != nil {
			return errors.Join(serveErr, fmt.Errorf("app task guest poweroff: %w", powerErr))
		}
		return fmt.Errorf("app task guest poweroff: %w", powerErr)
	}
	return serveErr
}

func appTaskHandler(log *slog.Logger) apptaskproto.Handler {
	return func(ctx context.Context, req apptaskproto.Request, stdout, stderr *apptaskproto.OutputWriter) (apptaskproto.Result, error) {
		runtime, failure := loadAppTaskRuntime(log)
		if failure != nil {
			return *failure, nil
		}
		return executeAppTaskCommand(ctx, req, runtime.manifest, runtime.secrets, runtime.apiEnv, stdout, stderr)
	}
}

type appTaskRuntime struct {
	manifest api.AppManifest
	secrets  map[string]string
	apiEnv   map[string]string
}

// loadAppTaskRuntime reads the staged deployment manifest and the scoped
// secrets and environment. Failures are terminal protocol results.
func loadAppTaskRuntime(log *slog.Logger) (appTaskRuntime, *apptaskproto.Result) {
	fail := func(code, message string) (appTaskRuntime, *apptaskproto.Result) {
		result := appTaskInfraFailure(code, message, 126)
		return appTaskRuntime{}, &result
	}
	//nolint:forbidigo // platform-owned app manifest, staged in the immutable deployment image
	f, err := os.Open(api.AppManifestPath)
	if err != nil {
		return fail("manifest_unavailable", "app manifest could not be loaded")
	}
	manifest, manifestErr := api.ReadManifest(f)
	_ = f.Close()
	if manifestErr != nil {
		return fail("manifest_invalid", "app manifest is invalid")
	}
	secrets, err := loadSecrets(log)
	if err != nil {
		return fail("secrets_unavailable", "scoped secrets could not be loaded")
	}
	apiEnv, err := loadAPIEnv(log)
	if err != nil {
		return fail("environment_unavailable", "scoped environment could not be loaded")
	}
	return appTaskRuntime{manifest: manifest, secrets: secrets, apiEnv: apiEnv}, nil
}

func executeAppTaskCommand(ctx context.Context, req apptaskproto.Request, manifest api.AppManifest, secrets, apiEnv map[string]string, stdout, stderr io.Writer) (apptaskproto.Result, error) {
	if len(req.Command) > 0 && req.Command[0] == api.AppTaskMigrationDependenciesCommand {
		return executeMigrationDependencies(ctx, req, manifest, secrets, apiEnv, stdout)
	}
	if rehearsalcommand.IsCommand(req.Command) {
		return executeRehearsalCommand(ctx, req, manifest, secrets, apiEnv, stdout)
	}
	if isOutboundBindingProbeCommand(req) {
		return executeOutboundBindingProbeCommand(ctx, req, stdout)
	}
	if req.Version == apptaskproto.ObjectStorageReadVersion {
		return executeObjectStorageReadProbe(ctx, req, manifest, secrets, apiEnv, stdout)
	}
	if isObjectStorageBindingProbeCommand(req) {
		return executeObjectStorageBindingProbeCommand(ctx, req, manifest, secrets, apiEnv, stdout)
	}
	if isPostgresBindingProbeCommand(req) {
		return executePostgresBindingProbeCommand(ctx, req, manifest, secrets, apiEnv, stdout)
	}
	if len(req.Command) > 0 && req.Command[0] == api.AppTaskDataAPIWriteInspectionCommand {
		return executeDataAPIWriteInspection(ctx, req, manifest, secrets, apiEnv, stdout)
	}
	if isServiceBindingProbeCommand(req) {
		return executeServiceBindingProbeCommand(ctx, req, manifest, secrets, apiEnv, stdout)
	}
	if isServiceBindingSmokeCommand(req) {
		return executeServiceBindingSmokeCommand(ctx, req, manifest, secrets, apiEnv, stdout)
	}
	if isRedisCLICommand(req) {
		return executeRedisCLICommand(ctx, req, stdout)
	}
	cmd, credential, failure := prepareAppTaskCommand(req, manifest, secrets, apiEnv)
	if failure != nil {
		return *failure, nil
	}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Credential: credential}
	if err := cmd.Start(); err != nil {
		return appTaskStartFailure(err), nil
	}

	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	select {
	case waitErr := <-waitCh:
		result := appTaskResultFromWait(cmd, waitErr)
		manifestBytes, manifestErr := readGuestJobOutputManifest(jobresult.GuestPath)
		return appTaskResultWithOutputManifest(result, manifestBytes, manifestErr), nil
	case <-ctx.Done():
		_ = signalJobProcessGroup(cmd.Process.Pid, syscall.SIGTERM)
		timer := time.NewTimer(appTaskTerminationGrace)
		defer timer.Stop()
		select {
		case <-waitCh:
		case <-timer.C:
			_ = signalJobProcessGroup(cmd.Process.Pid, syscall.SIGKILL)
			<-waitCh
		}
		return apptaskproto.Result{}, ctx.Err()
	}
}

// prepareAppTaskCommand builds the unstarted process for a batch or
// interactive task: the deployment's environment, secrets, loopback bindings,
// working directory, and configured user.
func prepareAppTaskCommand(req apptaskproto.Request, manifest api.AppManifest, secrets, apiEnv map[string]string) (*exec.Cmd, *syscall.Credential, *apptaskproto.Result) {
	argv := append([]string(nil), req.Command...)
	credential, err := processCredential("", manifest.EffectiveUser())
	if err != nil {
		failure := appTaskInfraFailure("command_identity_invalid", "command identity could not be resolved", 126)
		return nil, nil, &failure
	}
	env := withDefaultPath(BuildEnvWithSecrets(os.Environ(), manifest, secrets, apiEnv))
	// Like the app process, a task needs a writable HOME: with HOME=/ every
	// release command logged mise's "failed create_dir_all:
	// /.local/state/mise/tracked-configs: Permission denied" (SB-10).
	env = StampDefaultHomeEnv(env, workloadHome(credential.Uid, credential.Gid))
	env = StampMiseCacheEnv(env)
	env = StampWorkloadIdentityEnv(env)
	env = StampEventPublishEnv(env)
	env = StampOutboundRelayEnv(env)
	env = StampEmailSubmissionEnv(env)
	env = StampRuntimeConfigEnv(env)
	env = stampAppTaskOutputManifestPath(env)
	if req.CommandShell {
		// Not a login shell: Debian's /etc/profile resets PATH for non-root
		// users, which drops /app/node_modules/.bin and the runtime shims the
		// deployment's environment put on PATH (a `prisma migrate deploy`
		// release exited 127). env above is already the app's environment,
		// and the app's own start command runs under `sh -c` too, so a task
		// now sees what the app sees. A contained rehearsal still pins the
		// `-lc` argv in its envelope (pkg/rehearsalcommand and the SQL
		// admission trigger match it); that path is unchanged.
		argv = []string{"/bin/sh", "-c", argv[0]}
	} else {
		argv[0] = resolveWorkloadCommandPath("/", argv[0], env)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = manifest.EffectiveWorkingDir()
	if err := ensureWorkingDir(cmd.Dir, credential.Uid, credential.Gid); err != nil {
		failure := appTaskInfraFailure("command_start_failed", "working directory could not be prepared", 126)
		return nil, nil, &failure
	}
	// Configs read from a variable are part of the app's filesystem, as
	// baked ones are, so a release command or job reads them too
	// (ADR-20261213183620).
	if err := writeEnvironmentConfigFiles(manifest.ConfigFiles, env, secrets, slog.Default()); err != nil {
		failure := appTaskInfraFailure("command_start_failed", "config files could not be written", 126)
		return nil, nil, &failure
	}
	cmd.Env = env
	return cmd, execProcessCredential(credential), nil
}

func appTaskStartFailure(err error) apptaskproto.Result {
	if errors.Is(err, os.ErrNotExist) {
		return appTaskInfraFailure("command_not_found", "command was not found", 127)
	}
	return appTaskInfraFailure("command_start_failed", "command could not be started", 126)
}

func stampAppTaskOutputManifestPath(env []string) []string {
	result := make([]string, 0, len(env)+1)
	for _, item := range env {
		if strings.HasPrefix(item, "GREGALE_OUTPUT_MANIFEST_PATH=") {
			continue
		}
		result = append(result, item)
	}
	return append(result, "GREGALE_OUTPUT_MANIFEST_PATH="+jobresult.GuestPath)
}

func appTaskResultWithOutputManifest(result apptaskproto.Result, raw []byte, manifestErr error) apptaskproto.Result {
	if manifestErr != nil {
		if result.Status == apptaskproto.StatusSucceeded {
			return appTaskInfraFailure("guest_protocol_error", "command result manifest is invalid", 65)
		}
		return result
	}
	if len(raw) == 0 {
		return result
	}
	manifest, err := jobresult.Validate(raw)
	if err != nil {
		if result.Status == apptaskproto.StatusSucceeded {
			return appTaskInfraFailure("guest_protocol_error", "command result manifest is invalid", 65)
		}
		return result
	}
	result.OutcomeCode = manifest.OutcomeCode
	return result
}

func appTaskResultFromWait(cmd *exec.Cmd, waitErr error) apptaskproto.Result {
	exitCode := 0
	if cmd != nil && cmd.ProcessState != nil {
		exitCode = cmd.ProcessState.ExitCode()
		if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			exitCode = 128 + int(status.Signal())
		}
	}
	if waitErr == nil && exitCode == 0 {
		return apptaskproto.Result{Status: apptaskproto.StatusSucceeded, ExitCode: &exitCode}
	}
	return apptaskproto.Result{
		Status: apptaskproto.StatusFailed, ExitCode: &exitCode,
		FailureCode: "command_failed", FailureMessage: "command exited unsuccessfully",
	}
}

func appTaskInfraFailure(code, message string, exitCode int) apptaskproto.Result {
	return apptaskproto.Result{
		Status: apptaskproto.StatusFailed, ExitCode: &exitCode,
		FailureCode: code, FailureMessage: message,
	}
}
