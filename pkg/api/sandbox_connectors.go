package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"
)

// Codes of sandbox connectors (ADR-20261226073706).
const (
	// CodeSandboxConnectorsDisabled: connectors are not switched on for this
	// installation.
	CodeSandboxConnectorsDisabled = "sandbox_connectors_disabled"
	// CodeSandboxConnectorRefused: a connector's tunnel or a connection
	// through one was refused.
	CodeSandboxConnectorRefused = "sandbox_connector_refused"
	// CodeSandboxConnectorNotFound: the account has no connector of the name.
	CodeSandboxConnectorNotFound = "sandbox_connector_not_found"
	// CodeSandboxConnectorExists: the account has a connector of the name.
	CodeSandboxConnectorExists = "sandbox_connector_exists"
)

// States of a connector in answers.
const (
	SandboxConnectorConnected    = "connected"
	SandboxConnectorDisconnected = "disconnected"
	// SandboxConnectorUnknown: the relay did not answer.
	SandboxConnectorUnknown = "unknown"
)

// SandboxConnector is a connector of the account.
type SandboxConnector struct {
	Name      string    `json:"name"`
	State     string    `json:"state"`
	CreatedAt time.Time `json:"created_at"`
	// Services are what its running processes serve now; Processes is how many
	// run, ConnectedSince when the oldest connected.
	Services       []string   `json:"services,omitempty"`
	Processes      int        `json:"processes,omitempty"`
	ConnectedSince *time.Time `json:"connected_since,omitempty"`
	// Token is in the answer to a create only.
	Token string `json:"token,omitempty"`
}

// SandboxConnectorList is GET /v1/sandbox-connectors.
type SandboxConnectorList struct {
	Connectors []SandboxConnector `json:"connectors"`
}

// CreateSandboxConnectorRequest is POST /v1/sandbox-connectors.
type CreateSandboxConnectorRequest struct {
	Name string `json:"name"`
}

// SandboxConnectorHost is the name a session reaches a service by.
func SandboxConnectorHost(service, connector string) string {
	return service + "." + connector + "." + SandboxConnectorLabel + ".internal"
}

// normalizeSandboxConnectors validates private.connectors and fills in hosts.
func normalizeSandboxConnectors(in []SandboxPrivateConnector) ([]SandboxPrivateConnector, *Problem) {
	var out []SandboxPrivateConnector
	total := 0
	for i, c := range in {
		if !ValidSandboxPrivateName(c.Connector) {
			return nil, ErrValidation(fmt.Sprintf("private.connectors[%d].connector %q is not a connector name", i, c.Connector))
		}
		if slices.ContainsFunc(out, func(o SandboxPrivateConnector) bool { return o.Connector == c.Connector }) {
			return nil, ErrValidation(fmt.Sprintf("private.connectors names %s twice; list all its services once", c.Connector))
		}
		if len(c.Services) == 0 {
			return nil, ErrValidation(fmt.Sprintf("private.connectors[%d].services is empty; name the services the session may reach", i))
		}
		grant := SandboxPrivateConnector{Connector: c.Connector}
		for _, s := range c.Services {
			if !ValidSandboxPrivateName(s) {
				return nil, ErrValidation(fmt.Sprintf("private.connectors[%d] service %q is not 1 to 63 lowercase letters, digits and inner hyphens", i, s))
			}
			if slices.Contains(grant.Services, s) {
				return nil, ErrValidation(fmt.Sprintf("private.connectors[%d] names the service %s twice", i, s))
			}
			grant.Services = append(grant.Services, s)
			grant.Hosts = append(grant.Hosts, SandboxConnectorHost(s, c.Connector))
		}
		if total += len(grant.Services); total > SandboxPrivateServicesMax {
			return nil, ErrValidation(fmt.Sprintf("private.connectors names more than %d services in all", SandboxPrivateServicesMax))
		}
		out = append(out, grant)
	}
	return out, nil
}

// CreateSandboxConnector registers a connector and returns its token, which is
// shown this once.
func (c *Client) CreateSandboxConnector(ctx context.Context, req CreateSandboxConnectorRequest) (SandboxConnector, error) {
	var out SandboxConnector
	return out, c.do(ctx, http.MethodPost, "/v1/sandbox-connectors", req, &out)
}

// ListSandboxConnectors lists the account's connectors and whether each runs.
func (c *Client) ListSandboxConnectors(ctx context.Context) (SandboxConnectorList, error) {
	var out SandboxConnectorList
	return out, c.do(ctx, http.MethodGet, "/v1/sandbox-connectors", nil, &out)
}

// DeleteSandboxConnector deletes a connector: its token stops working and its
// open connections close.
func (c *Client) DeleteSandboxConnector(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, "/v1/sandbox-connectors/"+url.PathEscape(name), nil, nil)
}
