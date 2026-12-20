package sandboxproto

import (
	"errors"
	"fmt"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

// StackPlan holds canonical service requests. Comparing plans ignores map
// order and whether defaults were explicitly supplied.
type StackPlan struct {
	Order        []string
	Services     map[string]Request
	Dependencies map[string]map[string]string
}

func (r Request) hasStackCommand() bool {
	return len(r.Argv) != 0 || len(r.Env) != 0 || r.RunAs != "" || r.Background || r.TTY || r.Workdir != "" || r.Handle != "" || r.ReseedOnFork
}

// Waiting is a property of this call, never part of the saved plan.
func (r Request) StackWaitMillis() int64 {
	switch r.Op {
	case OpStackUp:
		return r.Stack.WaitMillis
	case OpStackRetry:
		return r.StackRetry.WaitMillis
	case OpStackWait:
		return r.WaitMillis
	}
	return 0
}

func (r Request) StackPlan() (*StackPlan, error) {
	if r.Stack == nil || r.Op != OpStackUp || r.hasStackCommand() {
		return nil, errors.New("stack_up requires a stack definition and execution ceilings")
	}
	if err := firstError(positive("timeout_ms", r.TimeoutMillis, MaxTimeoutMillis), positive("max_output_bytes", r.MaxOutputBytes, MaxOutputBytes)); err != nil {
		return nil, err
	}
	order, prob := r.Stack.Order()
	if prob != nil {
		return nil, errors.New(prob.Detail)
	}
	plan := &StackPlan{Order: order, Services: make(map[string]Request), Dependencies: make(map[string]map[string]string)}
	for _, name := range order {
		d := r.Stack.Services[name]
		if d.TimeoutMillis > r.TimeoutMillis || d.MaxOutputBytes > r.MaxOutputBytes {
			return nil, fmt.Errorf("stack service %s exceeds execution ceilings", name)
		}
		if d.TimeoutMillis == 0 {
			d.TimeoutMillis = r.TimeoutMillis
		}
		if d.MaxOutputBytes == 0 {
			d.MaxOutputBytes = r.MaxOutputBytes
		}
		if len(d.Env) == 0 {
			d.Env = nil
		}
		cmd := Request{Op: OpServiceStart, ServiceName: name, Background: true, Argv: d.Command, Env: d.Env, Workdir: d.Workdir,
			TimeoutMillis: d.TimeoutMillis, MaxOutputBytes: d.MaxOutputBytes, Limits: d.Limits}
		if d.Readiness != nil {
			check := d.Readiness.WithDefaults()
			if d.Readiness.TimeoutMillis == 0 {
				check.TimeoutMillis = min(check.TimeoutMillis, cmd.TimeoutMillis)
			}
			cmd.Ready = &check
		}
		cmd.RestartOnEdit = slices.Sorted(slices.Values(d.RestartOnEdit))
		cmd.HealthCheck, cmd.RestartPolicy, prob = api.NormalizeSandboxServicePolicies(cmd.Ready, d.HealthCheck, d.RestartPolicy, cmd.RestartOnEdit...)
		if prob != nil {
			return nil, errors.New(prob.Detail)
		}
		if err := cmd.Validate(); err != nil {
			return nil, fmt.Errorf("stack service %s: %w", name, err)
		}
		plan.Services[name] = cmd
		if len(d.DependsOn) > 0 {
			plan.Dependencies[name] = d.DependsOn
		}
	}
	return plan, nil
}
