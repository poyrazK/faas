package sandboxproto_test

import (
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxStackValidation(t *testing.T) {
	service := func() api.SandboxStackService {
		return api.SandboxStackService{SandboxServiceStartRequest: api.SandboxServiceStartRequest{Command: []string{"server"}}}
	}
	db, app := service(), service()
	db.Readiness = &api.SandboxCommandReadyRequest{Port: 5000}
	app.DependsOn = map[string]string{"db": "ready"}
	r := sandboxproto.Request{Op: sandboxproto.OpStackUp, TimeoutMillis: 10000, MaxOutputBytes: 4096, Stack: &api.SandboxStackRequest{Services: map[string]api.SandboxStackService{"app": app, "db": db}}}
	plan, err := r.StackPlan()
	if err != nil || r.Validate() != nil || !reflect.DeepEqual(plan.Order, []string{"db", "app"}) || plan.Services["db"].Ready.TimeoutMillis != 10000 || plan.Services["app"].MaxOutputBytes != 4096 {
		t.Fatal(plan, err)
	}
	for _, change := range []func(*api.SandboxStackService, *api.SandboxStackService){
		func(d, a *api.SandboxStackService) { d.DependsOn = map[string]string{"app": "running"} },
		func(d, a *api.SandboxStackService) { d.DependsOn = map[string]string{"db": "running"} },
		func(d, a *api.SandboxStackService) { a.DependsOn = map[string]string{"missing": "running"} },
		func(d, a *api.SandboxStackService) { a.DependsOn = map[string]string{"db": "maybe"} },
		func(d, a *api.SandboxStackService) { a.DependsOn = map[string]string{"db": "healthy"} },
		func(d, a *api.SandboxStackService) { d.Readiness = nil },
		func(d, a *api.SandboxStackService) {
			d.RestartPolicy = &api.SandboxServiceRestartPolicy{Mode: "always"}
			a.DependsOn = map[string]string{"db": "completed_successfully"}
		},
		func(d, a *api.SandboxStackService) { a.Command = nil },
		func(d, a *api.SandboxStackService) { a.TimeoutMillis = 10001 },
		func(d, a *api.SandboxStackService) { a.MaxOutputBytes = 4097 },
		func(d, a *api.SandboxStackService) { d.Env = map[string]string{"bad-name": "value"} },
	} {
		d, a := db, app
		change(&d, &a)
		r.Stack.Services["db"], r.Stack.Services["app"] = d, a
		if r.Validate() == nil {
			t.Errorf("accepted invalid stack %+v", r.Stack)
		}
	}
	if (sandboxproto.Request{Op: sandboxproto.OpStackStatus, Stack: r.Stack}).Validate() == nil {
		t.Fatal("stack on a read")
	}
}

func TestSandboxStackRecoveryValidation(t *testing.T) {
	retry := sandboxproto.Request{Op: sandboxproto.OpStackRetry, TimeoutMillis: 30000, MaxOutputBytes: 1024, StackRetry: &api.SandboxStackRetryRequest{Service: "api", WaitMillis: 200}}
	if err := retry.Validate(); err != nil || retry.StackWaitMillis() != 200 {
		t.Fatal(err)
	}
	wait := sandboxproto.Request{Op: sandboxproto.OpStackWait, WaitMillis: 60000}
	if err := wait.Validate(); err != nil || wait.StackWaitMillis() != 60000 {
		t.Fatal(err)
	}
	for _, r := range []sandboxproto.Request{
		{Op: sandboxproto.OpStackWait}, {Op: sandboxproto.OpStackWait, WaitMillis: 60001},
		{Op: sandboxproto.OpStackWait, WaitMillis: 1, WaitFor: "exit"},
		{Op: sandboxproto.OpStackWait, WaitMillis: 1, Argv: []string{"echo"}},
		{Op: sandboxproto.OpStackRetry, StackRetry: retry.StackRetry},
		{Op: sandboxproto.OpStackRetry, TimeoutMillis: 1000, MaxOutputBytes: 512},
		{Op: sandboxproto.OpStackRetry, TimeoutMillis: 1000, MaxOutputBytes: 512, StackRetry: &api.SandboxStackRetryRequest{Failed: true, Service: "api"}},
		{Op: sandboxproto.OpStackDown, StackRetry: retry.StackRetry},
		{Op: sandboxproto.OpStackStatus, WaitMillis: 20},
	} {
		if r.Validate() == nil {
			t.Fatalf("accepted %+v", r)
		}
	}
}
