package vmmdgrpc

// Typed secrets (ADR-20261124075005 amendment 27 §2, ADR-20261202083459
// amendment 2): a desktop_type_secret or a browser's type_secret action
// names one of the session's typed credentials. vmmd opens it from the
// session's sealed credentials for this action only, turns a TOTP seed into
// the current code, and hands the guest the value on standard input, never
// in argv, the action row or its result.

import (
	"context"
	"errors"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
)

// sandboxTypedCredentialOpener opens one typed credential of a session;
// *fcvm.Manager implements it.
type sandboxTypedCredentialOpener interface {
	SandboxTypedCredential(req fcvm.SandboxWakeRequest, name string, now time.Time) (value string, sites []string, code bool, err error)
}

// sandboxTaskInputRunner runs a guest command with standard input;
// *fcvm.Manager implements it.
type sandboxTaskInputRunner interface {
	RunSandboxTaskInput(ctx context.Context, instance, sandboxID string, argv []string, input []byte, timeout time.Duration,
		maxOutput int64) (fcvm.SandboxTaskResult, error)
}

// errTypeSecretUnsupported is a node that cannot type secrets.
var errTypeSecretUnsupported = errors.New("this node cannot type secrets")

// runTypeSecret runs a type_secret action's command with the credential's
// sites added and its value on standard input.
func (s *Server) runTypeSecret(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, a *vmmdpb.RunSandboxAction,
	argv []string, timeout time.Duration, maxOutput int64) (fcvm.SandboxTaskResult, error) {
	opener, ok := s.vmm.(sandboxTypedCredentialOpener)
	in, inOK := runner.(sandboxTaskInputRunner)
	if !ok || !inOK {
		return fcvm.SandboxTaskResult{}, errTypeSecretUnsupported
	}
	value, sites, code, err := opener.SandboxTypedCredential(wake, a.GetText(), time.Now())
	if err != nil {
		return fcvm.SandboxTaskResult{}, err
	}
	input := []byte(value)
	defer clear(input)
	full := append([]string(nil), argv...)
	for _, site := range sites {
		full = append(full, "--site", site)
	}
	if code && a.GetKind() == api.SandboxBrowserActionTypeSecret {
		// The browser takes what was typed out of its answers, a one-time
		// code only until it expired.
		full = append(full, "--code")
	}
	return in.RunSandboxTaskInput(ctx, wake.Instance, wake.SandboxID, full, input, timeout, maxOutput)
}
