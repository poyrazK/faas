package vmmdgrpc

// A session's secrets (ADR-20261129120000 §1): after every boot, restore and
// fork, vmmd opens them through secretd, which answers only the node the
// session is placed on, and hands them to guest-init in session_secrets
// before it reports booted. vmmd keeps no copy.

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// sandboxSecretsTimeout bounds opening and delivering a session's secrets.
const sandboxSecretsTimeout = 15 * time.Second

// SandboxSecretsOpener opens a session's secrets; cmd/vmmd's secretd client
// implements it.
type SandboxSecretsOpener interface {
	OpenSandboxSecrets(ctx context.Context, sandboxID string) (map[string]string, error)
}

// WithSandboxSecrets lets sessions created with secrets boot. Without it
// such a session fails to start.
func (s *Server) WithSandboxSecrets(opener SandboxSecretsOpener) *Server {
	s.sandboxSecrets = opener
	return s
}

// errSandboxSecretsRefused is a guest-init that refused session_secrets: one
// from before them, which no retry on this node fixes.
var errSandboxSecretsRefused = errors.New("vmmdgrpc: the guest refused the session's secrets")

// deliverSandboxSecrets opens the session's secrets and sends them to its
// guest. A failure fails the start: the session must not run without them.
func (s *Server) deliverSandboxSecrets(ctx context.Context, wake fcvm.SandboxWakeRequest) *api.Problem {
	unavailable := func(detail string) *api.Problem {
		return api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity, "Sandbox secrets unavailable", detail)
	}
	sessions, ok := s.vmm.(sandboxSessions)
	if s.sandboxSecrets == nil || !ok {
		return unavailable("this node cannot deliver session secrets")
	}
	ctx, cancel := context.WithTimeout(ctx, sandboxSecretsTimeout)
	defer cancel()
	secrets, err := s.sandboxSecrets.OpenSandboxSecrets(ctx, wake.SandboxID)
	if err != nil {
		s.log.Warn("sandbox: open secrets failed", "sandbox_id", wake.SandboxID, "err", err)
		return unavailable("the session's secrets could not be opened")
	}
	defer clear(secrets)
	s.beginActivity(wake.Instance)
	defer s.endActivity(wake.Instance)
	if err := s.prepareGuest(ctx, wake.Instance); err != nil {
		return unavailable("the session's VM is not running")
	}
	conn, err := sessions.DialSandboxSession(ctx, wake.Instance, wake.SandboxID)
	if err != nil {
		return unavailable("the session's VM is unreachable")
	}
	defer func() { _ = conn.Close() }()
	var res sandboxproto.SessionEnvResult
	err = sandboxproto.Do(ctx, conn, sandboxproto.Request{Op: sandboxproto.OpSessionSecrets, Secrets: secrets},
		func(uint32, []byte) error { return nil }, &res)
	var refused *sandboxproto.GuestError
	if errors.As(err, &refused) {
		err = errors.Join(errSandboxSecretsRefused, err)
	}
	if err != nil {
		s.log.Warn("sandbox: deliver secrets failed", "sandbox_id", wake.SandboxID, "instance", wake.Instance, "err", err)
		return unavailable("the session's secrets could not be delivered to its VM")
	}
	if len(res.Names) != len(secrets) {
		return unavailable("the session's VM did not keep its secrets")
	}
	s.log.Info("sandbox: secrets delivered", "sandbox_id", wake.SandboxID, "names", len(res.Names))
	return nil
}
