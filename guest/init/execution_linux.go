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
	"time"

	"github.com/onebox-faas/faas/guest/executor"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionproto"
	"github.com/onebox-faas/faas/pkg/runenv"
	"golang.org/x/sys/unix"
)

const (
	// VsockExecutionPort is the guest-side listener reserved for one-shot
	// execution. It must mirror executionproto.VsockPort and fcvm's CONNECT
	// handshake; keep this local constant so guest-init stays independent of
	// the host VMM package.
	VsockExecutionPort            uint32 = executionproto.VsockPort
	VsockExecutionBindCID                = 0xffffffff
	ExecutionManifestPath                = "/etc/faas/execution.json"
	executionManifestRelativePath        = "etc/faas/execution.json"
	executionManifestKind                = "execution"
	executionManifestVersion             = 1
	// executionGrowTimeout bounds growing the Run's disk at boot.
	executionGrowTimeout = 10 * time.Second
)

type executionManifest struct {
	EnvironmentID string               `json:"environment_id,omitempty"`
	Profile       api.ExecutionProfile `json:"profile,omitempty"`
	Kind          string               `json:"kind"`
	Version       int                  `json:"version"`
}

// listenExecutionHook binds AF_VSOCK on VMADDR_CID_ANY and returns a regular
// net.Listener so the protocol path can be tested without a vsock device.
func listenExecutionHook() (net.Listener, error) {
	return listenGuestVsock(VsockExecutionPort)
}

// serveExecutionOnce accepts exactly one host connection and never reuses
// the listener. The caller owns listener lifetime and VM poweroff.
func serveExecutionOnce(ctx context.Context, ln net.Listener, handler executionproto.Handler) error {
	if ln == nil || handler == nil {
		return errors.New("execution listener is not configured")
	}
	return serveExecutionOnceWithBroker(ctx, ln, func(ctx context.Context, req executionproto.Request, stdout, stderr *executionproto.OutputWriter, _ executionproto.OutboundBroker) (executionproto.Result, error) {
		return handler(ctx, req, stdout, stderr)
	})
}

func serveExecutionOnceWithBroker(ctx context.Context, ln net.Listener, handler executionproto.HandlerWithBroker) error {
	if ln == nil || handler == nil {
		return errors.New("execution listener is not configured")
	}
	conn, err := ln.Accept()
	if err != nil {
		return fmt.Errorf("execution vsock accept: %w", err)
	}
	// Revoke the pristine fence before decoding any caller bytes.
	executionGuest.Store(false)
	defer func() { _ = conn.Close() }()
	return executionproto.ServeWithBroker(ctx, conn, handler)
}

var poweroffExecution = func() error {
	unix.Sync()
	return unix.Reboot(unix.LINUX_REBOOT_CMD_POWER_OFF)
}

// runExecutionGuest is intentionally total: even malformed requests,
// interpreter failures, and host disconnects lead to a VM poweroff. A
// disposable execution guest must not fall back into an app or idle state.
func runExecutionGuest(log *slog.Logger) error {
	if log == nil {
		log = slog.Default()
	}
	marker, err := os.ReadFile(ExecutionManifestPath)
	if err != nil {
		_ = poweroffExecution()
		return err
	}
	if err := validateExecutionManifest(marker); err != nil {
		_ = poweroffExecution()
		return err
	}
	var manifest executionManifest
	if err := json.Unmarshal(marker, &manifest); err != nil {
		_ = poweroffExecution()
		return err
	}
	// vmmd sized drive1 for the Run's admitted disk. Grow the filesystem to it
	// before anything can write, and before a template of this guest is
	// captured (ADR-171 amendment 15). A Run still works in the space it has.
	growCtx, cancel := context.WithTimeout(context.Background(), executionGrowTimeout)
	if _, err := growSandboxLayer(growCtx, log, 0); err != nil {
		log.Warn("execution disk not grown", "err", err)
		// A template capture refuses a guest that says this: its Runs would
		// all keep the small disk.
		guestStage("execution-disk-not-grown")
	}
	cancel()
	ln, err := listenExecutionHook()
	if err != nil {
		log.Warn("execution listener unavailable", "err", err)
		_ = poweroffExecution()
		return err
	}
	defer func() { _ = ln.Close() }()
	executionGuestMode.Store(true)
	executionGuest.Store(true)
	if err := listenResumeHook(log); err != nil {
		executionGuest.Store(false)
		_ = poweroffExecution()
		return fmt.Errorf("execution resume listener: %w", err)
	}
	runExecutor := executor.NewWithProfile(manifest.Profile).WithEnvironment(manifest.EnvironmentID).WithScratchRoot("/var/lib/faas/run-scratch")
	// ADR-990: Runs stream outbound calls through the loopback relay when
	// vmmd advertises it per request; the broker helper stays the fallback.
	if err := startOutboundRelay(log); err != nil {
		log.Warn("execution outbound relay unavailable", "err", err)
	} else {
		runExecutor.WithOutboundRelay(OutboundRelayEndpoint)
	}
	guestStage("execution-ready")
	// ADR-171 amendment 12: a data guest imports NumPy and pandas now rather
	// than inside its Run. A Run that arrives first waits for the import; a
	// template capture waits for the last stage, which also follows a failed
	// import, so the failure is reported before it.
	if imported := runExecutor.Warm(); imported != nil {
		go func() {
			if !<-imported {
				guestStage("execution-import-failed")
			}
			guestStage("execution-warm")
		}()
	}
	serveErr := serveExecutionOnceWithBroker(context.Background(), ln, executionPayloadHandler(runExecutor.HandleWithBroker))
	if serveErr != nil {
		log.Warn("execution guest exchange failed", "err", serveErr)
	}
	if powerErr := poweroffExecution(); powerErr != nil {
		if serveErr != nil {
			return errors.Join(serveErr, fmt.Errorf("execution guest poweroff: %w", powerErr))
		}
		return fmt.Errorf("execution guest poweroff: %w", powerErr)
	}
	return serveErr
}

func executionPayloadHandler(handle executionproto.HandlerWithBroker) executionproto.HandlerWithBroker {
	return func(ctx context.Context, req executionproto.Request, stdout, stderr *executionproto.OutputWriter, broker executionproto.OutboundBroker) (executionproto.Result, error) {
		executionGuest.Store(false)
		return handle(ctx, req, stdout, stderr, broker)
	}
}

// validateExecutionManifest is kept separate from decideMode for focused
// tests and to make the marker's strictness explicit. The marker is platform
// owned; a malformed marker fails closed rather than silently booting an app.
func validateExecutionManifest(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var marker executionManifest
	if err := decoder.Decode(&marker); err != nil {
		return err
	}
	if marker.Kind != executionManifestKind || marker.Version != executionManifestVersion {
		return fmt.Errorf("kind=%q version=%d", marker.Kind, marker.Version)
	}
	if marker.EnvironmentID != "" && (!runenv.ValidID(marker.EnvironmentID) || marker.Profile.Normalized() != api.ExecutionProfileStandard) {
		return errors.New("invalid execution environment marker")
	}
	if !marker.Profile.Valid() {
		return fmt.Errorf("unknown execution profile %q", marker.Profile)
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
