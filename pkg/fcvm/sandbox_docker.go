package fcvm

// adr: 20261207161113 §3 — a session that asked for Docker starts its
// engine after the boot or restore, before it is ready.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// SandboxDockerError is a session whose Docker Engine did not start:
// vmmd ends the boot with sandbox_docker_unavailable and Detail, which is
// what the guest said (or why it could not be asked).
type SandboxDockerError struct {
	Instance string
	Detail   string
}

func (e *SandboxDockerError) Error() string {
	return fmt.Sprintf("fcvm: sandbox %s docker start: %s", e.Instance, e.Detail)
}

// sandboxDockerStartSlack is the time docker_start may take beyond the
// daemon's own ready timeout, so a slow failure reaches the host with the
// guest's reason (dockerd's log) instead of a bare timeout: the dial, the
// storage and cgroup prepare, guest-init stopping a dockerd that did not
// come up (dockerdStopGrace, 5 s, then SIGKILL), draining its output (2 s),
// the log tail and the answer.
const sandboxDockerStartSlack = 30 * time.Second

// sandboxDockerStartBudget is the most a docker_start, at boot or asked,
// may take.
func sandboxDockerStartBudget() time.Duration {
	return time.Duration(api.SandboxDockerReadyTimeoutSec)*time.Second + sandboxDockerStartSlack
}

// startSandboxDocker asks guest-init to start the session's Docker Engine
// and waits until dockerd answers.
func startSandboxDocker(ctx context.Context, dialer SandboxDialer, instance string, mirror bool) (string, error) {
	timeout := time.Duration(api.SandboxDockerReadyTimeoutSec) * time.Second
	startCtx, cancel := context.WithTimeout(ctx, sandboxDockerStartBudget())
	defer cancel()
	conn, err := dialer.DialSandbox(startCtx, instance)
	if err != nil {
		return "", fmt.Errorf("fcvm: sandbox %s docker start: %w", instance, err)
	}
	defer func() { _ = conn.Close() }()
	var res sandboxproto.DockerStartResult
	err = sandboxproto.Do(startCtx, conn, sandboxproto.Request{Op: sandboxproto.OpDockerStart, TimeoutMillis: timeout.Milliseconds(), RegistryMirror: mirror},
		func(uint32, []byte) error { return nil }, &res)
	var guest *sandboxproto.GuestError
	switch {
	case err == nil:
		return res.Version, nil
	case errors.As(err, &guest) && guest.Code == sandboxproto.CodeInvalidRequest:
		// A guest-init from before docker_start refuses the op as unknown.
		return "", &SandboxDockerError{Instance: instance, Detail: "this node's sandbox guest cannot start Docker yet"}
	case errors.As(err, &guest):
		return "", &SandboxDockerError{Instance: instance, Detail: guest.Message}
	case startCtx.Err() != nil && ctx.Err() == nil:
		return "", &SandboxDockerError{Instance: instance, Detail: fmt.Sprintf("the guest did not answer docker_start within %s (dockerd's own limit is %s)", sandboxDockerStartBudget(), timeout)}
	}
	return "", fmt.Errorf("fcvm: sandbox %s docker start: %w", instance, err)
}
