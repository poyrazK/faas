// adr: 20261215203446
package agentmcp

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	ListOAuth   = "gregale_list_mcp_oauth_connections"
	ListActions = "gregale_list_mcp_action_tools"
	Propose     = "gregale_request_mcp_action"
	Status      = "gregale_get_mcp_action"
	ReviewPath  = "/dashboard/agent-mcp"
)

// Thread is populated by the authenticated RAP dispatcher, never by the model.
type Thread struct {
	Account, Endpoint, ThreadID string
	IssuedAt, ExpiresAt         time.Time
}
type Request struct {
	Operation, ID                   string
	CallID                          *string
	Connection, Name, Action, After string
	Arguments                       json.RawMessage
	Notify                          bool `json:",omitempty"`
}
type Invoke func(context.Context, Thread, Request) (any, error)

type Subscription struct {
	Receipt  any
	Register func(context.Context, pgx.Tx) error
}

// Notice excludes arguments, credentials and provider results.
type Notice struct {
	ID     string `json:"action_id"`
	Status string `json:"status"`
	Digest string `json:"request_sha256"`
}
type Send func(context.Context, Thread, string, Notice) error
