package sandboxproto_test

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxCommandLimits(t *testing.T) {
	r := sandboxproto.Request{Op: sandboxproto.OpExec, Argv: []string{"true"}, TimeoutMillis: 1, MaxOutputBytes: 1}
	for _, limits := range []*api.SandboxCommandLimits{nil, {CPUMillicores: 10}, {MemoryMB: 1}, {PIDs: 1}, {CPUMillicores: 8000, MemoryMB: 16384, PIDs: 65536}} {
		r.Limits = limits
		if err := r.Validate(); err != nil {
			t.Errorf("%+v: %v", limits, err)
		}
	}
	for _, limits := range []api.SandboxCommandLimits{{}, {CPUMillicores: 9}, {CPUMillicores: 8001}, {MemoryMB: -1}, {MemoryMB: 16385}, {PIDs: -1}, {PIDs: 65537}} {
		r.Limits = &limits
		if !errors.Is(r.Validate(), sandboxproto.ErrInvalidRequest) {
			t.Errorf("accepted %+v", limits)
		}
	}
	r.RunAs, r.Limits = sandboxproto.RunAsRoot, &api.SandboxCommandLimits{PIDs: 10}
	if r.Validate() == nil {
		t.Fatal("accepted limited root command")
	}
	r = sandboxproto.Request{Op: sandboxproto.OpExecList, Limits: r.Limits}
	if r.Validate() == nil {
		t.Fatal("accepted limits on list")
	}
}
