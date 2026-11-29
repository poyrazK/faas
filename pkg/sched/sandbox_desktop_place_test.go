package sched_test

// adr: 20261124075005 §3a — the platform desktop drive is node-local like a
// base: a desktop session goes only to the nodes that stage it
// (SandboxBaseNodes), and with none it is refused as invalid.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

func TestSandboxDesktopOnlyOnStagingNodes(t *testing.T) {
	drive := storagekey.SandboxDesktopImage("sha256:" + strings.Repeat("cd", 32))
	desktop := func() sched.SandboxAdmission {
		a := sandboxAdmission()
		a.ImageKey, a.StartCmd, a.ReadyCmd, a.ReadyTimeout = drive, "gregale-desktop start --resolution 1280x800", "gregale-desktop wait", 45*time.Second
		return a
	}

	runner, router := sandboxBaseRunner(t, nil)
	var invalid *sched.AgentRunInvalidError
	if err := runner.RunSandbox(context.Background(), desktop(), nil, sched.SandboxHooks{}, make(chan sched.SandboxControl)); !errors.As(err, &invalid) ||
		router.spec.Instance != "" {
		t.Fatalf("a desktop with no staging node = %v, booted %+v", err, router.spec)
	}

	runner, router = sandboxBaseRunner(t, nil, "agents-2")
	if err := runner.RunSandbox(context.Background(), desktop(), nil, sched.SandboxHooks{}, make(chan sched.SandboxControl)); err == nil ||
		router.spec.Instance != "" {
		t.Fatalf("a desktop on a pool node that does not stage it = %v, booted %+v", err, router.spec)
	}

	runner, router = sandboxBaseRunner(t, nil, "agents-1")
	control := make(chan sched.SandboxControl, 1)
	err := runner.RunSandbox(context.Background(), desktop(), nil, sched.SandboxHooks{Booted: func(context.Context, sched.SandboxBooted) error {
		control <- sched.SandboxClose
		return nil
	}}, control)
	if err != nil || router.spec.ImageKey != drive {
		t.Fatalf("a desktop on its staging node = %v, booted %+v", err, router.spec)
	}
}
