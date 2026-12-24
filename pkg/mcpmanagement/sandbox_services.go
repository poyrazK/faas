package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	listSandboxServicesTool   = "gregale_list_sandbox_services"
	getSandboxServiceTool     = "gregale_get_sandbox_service"
	startSandboxServiceTool   = "gregale_start_sandbox_service"
	stopSandboxServiceTool    = "gregale_stop_sandbox_service"
	restartSandboxServiceTool = "gregale_restart_sandbox_service"
	deleteSandboxServiceTool  = "gregale_delete_sandbox_service"
)

type sandboxServiceArgs struct {
	SandboxID string `json:"sandbox_id" jsonschema:"Sandbox session ID"`
	Name      string `json:"name" jsonschema:"Service name within that session"`
}

type startSandboxServiceArgs struct {
	SandboxID      string                           `json:"sandbox_id" jsonschema:"Sandbox session ID"`
	Name           string                           `json:"name" jsonschema:"1 to 63 lowercase letters, digits or inner hyphens"`
	Shell          string                           `json:"shell,omitempty" jsonschema:"Shell line, give either shell or command"`
	Command        []string                         `json:"command,omitempty" jsonschema:"Program and argument vector"`
	Workdir        string                           `json:"workdir,omitempty" jsonschema:"Working directory in the sandbox"`
	Env            map[string]string                `json:"env,omitempty" jsonschema:"Environment overrides retained until removal"`
	TimeoutSeconds int                              `json:"timeout_seconds,omitempty" jsonschema:"Command lifetime in seconds, defaults to the plan limit"`
	Readiness      *api.SandboxCommandReadyRequest  `json:"readiness,omitempty" jsonschema:"Optional loopback startup probe"`
	HealthCheck    *api.SandboxServiceHealthCheck   `json:"health_check,omitempty" jsonschema:"Optional ongoing checks of the readiness target. An empty object enables the defaults."`
	Limits         *api.SandboxCommandLimits        `json:"limits,omitempty" jsonschema:"Optional caps for the service and its children on every start. Remaining children stop on exit."`
	RestartPolicy  *api.SandboxServiceRestartPolicy `json:"restart_policy,omitempty" jsonschema:"Optional bounded automatic restarts within the original service timeout. Defaults to on_edit with edit paths, otherwise never."`
	RestartOnEdit  []string                         `json:"restart_on_edit,omitempty" jsonschema:"Up to eight literal workspace-relative file or directory paths. Apply and undo restart matching services. Defaults to on_edit when supplied without a policy."`
}

func (m *management) listSandboxServices(ctx context.Context, a sandboxArgs) (any, error) {
	token, err := m.sessionToken(ctx, a.SandboxID)
	if err != nil {
		return nil, err
	}
	out, err := m.edgeClient().ListSandboxServices(ctx, a.SandboxID, token)
	return out, m.sandboxDataError(a.SandboxID, err)
}

type serviceCall func(*api.Client, context.Context, string, string, string) (api.SandboxService, error)

func (m *management) serviceAction(call serviceCall) func(context.Context, sandboxServiceArgs) (any, error) {
	return func(ctx context.Context, a sandboxServiceArgs) (any, error) {
		if !api.ValidSandboxServiceName(a.Name) {
			return nil, invalid("invalid_argument", "invalid sandbox service name")
		}
		token, err := m.sessionToken(ctx, a.SandboxID)
		if err != nil {
			return nil, err
		}
		out, err := call(m.edgeClient(), ctx, a.SandboxID, token, a.Name)
		return out, m.sandboxDataError(a.SandboxID, err)
	}
}

func (m *management) startSandboxService(ctx context.Context, a startSandboxServiceArgs) (any, error) {
	if !api.ValidSandboxServiceName(a.Name) {
		return nil, invalid("invalid_argument", "invalid sandbox service name")
	}
	if err := validateSandboxProgram(a.Shell, a.Command); err != nil {
		return nil, err
	}
	if a.TimeoutSeconds < 0 || a.TimeoutSeconds > sandboxBackgroundMax {
		return nil, invalid("invalid_argument", "invalid service timeout")
	}
	if prob := a.Limits.Validate(""); prob != nil {
		return nil, invalid("invalid_argument", prob.Detail)
	}
	health, policy, prob := api.NormalizeSandboxServicePolicies(a.Readiness, a.HealthCheck, a.RestartPolicy, a.RestartOnEdit...)
	if prob != nil {
		return nil, invalid("invalid_argument", prob.Detail)
	}
	req := api.SandboxServiceStartRequest{Command: a.Command, Workdir: a.Workdir, Env: a.Env, Readiness: a.Readiness, Limits: a.Limits, TimeoutMillis: int64(a.TimeoutSeconds) * 1000}
	req.HealthCheck, req.RestartPolicy = health, policy
	req.RestartOnEdit = a.RestartOnEdit
	if a.Shell != "" {
		req.Command = []string{"/bin/sh", "-c", a.Shell}
	}
	if a.Readiness != nil {
		if prob := a.Readiness.ValidateProbe(); prob != nil {
			return nil, invalid("invalid_argument", prob.Detail)
		}
		if req.TimeoutMillis != 0 && a.Readiness.TimeoutMillis > req.TimeoutMillis {
			return nil, invalid("invalid_argument", "readiness timeout exceeds command lifetime")
		}
	}
	token, err := m.sessionToken(ctx, a.SandboxID)
	if err != nil {
		return nil, err
	}
	out, err := m.edgeClient().StartSandboxService(ctx, a.SandboxID, token, a.Name, req)
	return out, m.sandboxDataError(a.SandboxID, err)
}
