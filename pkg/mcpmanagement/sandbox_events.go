package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

const listSandboxEventsTool = "gregale_list_sandbox_events"

type sandboxEventsArgs struct {
	SandboxID  string `json:"sandbox_id" jsonschema:"Sandbox session ID"`
	After      int64  `json:"after,omitempty" jsonschema:"Exclusive cursor from next_after, default 0"`
	Service    string `json:"service,omitempty" jsonschema:"Only events for this named service"`
	Handle     string `json:"handle,omitempty" jsonschema:"Only events for this command handle"`
	Type       string `json:"type,omitempty" jsonschema:"command.started, command.exited, command.oom_killed, service.ready, service.unready, service.unhealthy, service.recovered, service.restarting, service.restart_blocked or service.blocked"`
	Limit      int    `json:"limit,omitempty" jsonschema:"Maximum events to return, 1 to 64 (default 64)"`
	WaitMillis int64  `json:"wait_ms,omitempty" jsonschema:"Wait up to 30000 milliseconds, default 0"`
}

func (m *management) listSandboxEvents(ctx context.Context, a sandboxEventsArgs) (any, error) {
	q := api.SandboxEventQuery{After: a.After, Service: a.Service, Handle: a.Handle, Type: a.Type, Limit: a.Limit, WaitMillis: a.WaitMillis}
	if prob := q.Validate(); prob != nil {
		return nil, invalid("invalid_argument", prob.Detail)
	}
	token, err := m.sessionToken(ctx, a.SandboxID)
	if err != nil {
		return nil, err
	}
	out, err := m.edgeClient().ListSandboxEvents(ctx, a.SandboxID, token, q)
	return out, m.sandboxDataError(a.SandboxID, err)
}
