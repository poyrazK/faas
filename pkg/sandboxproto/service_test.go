package sandboxproto_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxServiceRestartPolicy(t *testing.T) {
	r := sandboxproto.Request{Op: sandboxproto.OpServiceStart, ServiceName: "worker", Background: true, Argv: []string{"run"}, TimeoutMillis: 10000, MaxOutputBytes: 1024}
	for _, p := range []api.SandboxServiceRestartPolicy{
		{}, {Mode: "sometimes"}, {Mode: "never", RestartOnOOM: true}, {Mode: "always", MaxRestarts: -1}, {Mode: "always", MaxRestarts: 11},
		{Mode: "on_failure", WindowMillis: 9999}, {Mode: "always", WindowMillis: 3600001}, {Mode: "always", BackoffMillis: 249},
		{Mode: "always", BackoffMillis: 60001}, {Mode: "on_failure", BackoffMillis: 500, MaxBackoffMillis: 400}, {Mode: "always", MaxBackoffMillis: 300001},
	} {
		r.RestartPolicy = &p
		if r.Validate() == nil {
			t.Errorf("accepted %+v", p)
		}
	}
	for _, mode := range []string{"never", "on_failure", "always"} {
		r.RestartPolicy = &api.SandboxServiceRestartPolicy{Mode: mode}
		if err := r.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	r.Op, r.ServiceName = sandboxproto.OpExec, ""
	if r.Validate() == nil {
		t.Fatal("accepted restart policy on ordinary command")
	}
}

func TestSandboxServiceHealthPolicy(t *testing.T) {
	r := sandboxproto.Request{Op: sandboxproto.OpServiceStart, ServiceName: "api", Background: true, Argv: []string{"run"}, TimeoutMillis: 60000, MaxOutputBytes: 1024}
	ready := &api.SandboxCommandReadyRequest{Port: 3000, TimeoutMillis: 1000}
	r.HealthCheck = &api.SandboxServiceHealthCheck{}
	if r.Validate() == nil {
		t.Fatal("accepted monitoring without a target")
	}
	r.Ready = ready
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	r.RestartPolicy = &api.SandboxServiceRestartPolicy{Mode: "on_failure", RestartOnUnhealthy: true}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, h := range []*api.SandboxServiceHealthCheck{
		nil, {IntervalMillis: 4999}, {IntervalMillis: 300001}, {TimeoutMillis: 99}, {TimeoutMillis: 10001},
		{IntervalMillis: 5000, TimeoutMillis: 5001}, {FailureThreshold: -1}, {FailureThreshold: 11},
	} {
		r.HealthCheck = h
		if r.Validate() == nil {
			t.Errorf("accepted %+v", h)
		}
	}
	r = sandboxproto.Request{Op: sandboxproto.OpServiceList, HealthCheck: &api.SandboxServiceHealthCheck{}}
	if r.Validate() == nil {
		t.Fatal("accepted monitoring on a list request")
	}
}

func TestSandboxEventsProtocol(t *testing.T) {
	r := sandboxproto.Request{Op: sandboxproto.OpEvents, Events: &api.SandboxEventQuery{After: 9, Limit: 1, WaitMillis: 30000, Type: api.EventCommandExited}}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []sandboxproto.Request{
		{Op: sandboxproto.OpExecList, Events: r.Events},
		{Op: sandboxproto.OpEvents},
		{Op: sandboxproto.OpEvents, Events: &api.SandboxEventQuery{WaitMillis: 30001}},
		{Op: sandboxproto.OpEvents, Events: &api.SandboxEventQuery{Type: "unknown"}},
	} {
		if bad.Validate() == nil {
			t.Fatal(bad)
		}
	}
}

func TestSandboxServiceProtocol(t *testing.T) {
	start := sandboxproto.Request{Op: sandboxproto.OpServiceStart, ServiceName: "api-2", Background: true, Argv: []string{"server"}, TimeoutMillis: 10000, MaxOutputBytes: 2048, Ready: &api.SandboxCommandReadyRequest{Port: 3000, TimeoutMillis: 1000}}
	if err := start.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*sandboxproto.Request){
		func(r *sandboxproto.Request) { r.Op = sandboxproto.OpExec; r.Ready = nil },
		func(r *sandboxproto.Request) { r.ServiceName = "../bad" },
		func(r *sandboxproto.Request) { r.Argv = nil },
		func(r *sandboxproto.Request) { r.TimeoutMillis = 100 },
		func(r *sandboxproto.Request) { r.Ready = &api.SandboxCommandReadyRequest{Port: 0, TimeoutMillis: 50} },
		func(r *sandboxproto.Request) { r.Background = false },
		func(r *sandboxproto.Request) { r.TTY = true },
		func(r *sandboxproto.Request) { r.Op = sandboxproto.OpServiceRestart },
		func(r *sandboxproto.Request) { r.Env = map[string]string{"bad name": "x"} },
	} {
		r := start
		change(&r)
		if r.Validate() == nil {
			t.Errorf("allowed %+v", r)
		}
	}
}
