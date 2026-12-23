// Package agentmcp binds a hosted MCP connection to an immutable Run task.
// The task source is part of its identity. Keep v1 byte-stable after release.
package agentmcp

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/runtask"
)

//go:embed read_v1.mjs
var sourceV1 string

const Prefix = "mcp-"

// Definition generates a publishable task. The model cannot select a URL,
// integration, transport, credential or unreviewed tool.
func Definition(name string, version int, endpoint, integration, path string, tools []string) (api.PublishExecutionTaskRequest, error) {
	var task api.PublishExecutionTaskRequest
	if !runtask.ValidRef(name, version) || !runtask.ValidRef(Prefix+name, version) {
		return task, errors.New("invalid MCP connection name or version")
	}
	for _, raw := range []string{endpoint, integration} {
		id, err := uuid.Parse(raw)
		if err != nil || id == uuid.Nil || id.String() != raw {
			return task, errors.New("endpoint and integration must be canonical UUIDs")
		}
	}
	if !api.ValidMCPProbeEndpointPath(path) {
		return task, errors.New("expected a literal MCP endpoint path such as /mcp")
	}
	tools = slices.Clone(tools)
	slices.Sort(tools)
	if len(tools) == 0 || len(tools) > api.AgentMCPToolsMax {
		return task, errors.New("provide a bounded, nonempty list of reviewed read-only tools")
	}
	for i, name := range tools {
		if !api.ValidMCPBillingName(name) || i > 0 && tools[i-1] == name {
			return task, errors.New("invalid or duplicate MCP tool name")
		}
	}
	config, err := json.Marshal(map[string]any{"integration": integration, "path": path, "tools": tools,
		"protocol": api.MCPProtocolVersion, "pages": api.AgentMCPCatalogPages, "requestBytes": api.MCPProbeMaxRequestBytes,
		"cursorBytes": api.AgentMCPCursorMaxBytes})
	if err != nil {
		return task, err
	}
	schema, err := json.Marshal(map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"operation"},
		"$comment": "gregale-mcp-v1 " + path,
		"properties": map[string]any{
			"operation": map[string]any{"type": "string", "enum": []string{"list", "call"}},
			"name":      map[string]any{"type": "string", "enum": tools},
			"arguments": map[string]any{"type": "object"},
		},
	})
	if err != nil {
		return task, err
	}
	task.Name, task.Version = Prefix+name, version
	task.AgentEndpointIDs = []string{endpoint}
	task.Definition = api.CreateExecutionRequest{
		Runtime: api.ExecutionRuntimeNode24, IntegrationIDs: []string{integration},
		InputSchema: schema, Source: "const config = " + string(config) + ";\n" + sourceV1,
		Limits: &api.ExecutionLimitRequest{TimeoutMS: api.ExecutionTimeoutMaxMS[1]},
	}
	return task, nil
}

// Match recognizes only a generated definition delegated to this endpoint.
// A name prefix, catalog annotation or server-provided hint alone grants nothing.
func Match(meta api.ExecutionTaskVersionResponse, endpoint string) ([]string, bool) {
	name, ok := strings.CutPrefix(meta.Name, Prefix)
	if !ok || len(meta.IntegrationIDs) != 1 || !slices.Equal(meta.AgentEndpointIDs, []string{endpoint}) {
		return nil, false
	}
	var schema struct {
		Comment    string `json:"$comment"`
		Properties struct{ Name struct{ Enum []string } }
	}
	if json.Unmarshal(meta.InputSchema, &schema) != nil {
		return nil, false
	}
	path, ok := strings.CutPrefix(schema.Comment, "gregale-mcp-v1 ")
	if !ok {
		return nil, false
	}
	tools := schema.Properties.Name.Enum
	task, err := Definition(name, meta.Version, endpoint, meta.IntegrationIDs[0], path, tools)
	if err != nil {
		return nil, false
	}
	// Reconstruct the published form with its frozen limits, independent of
	// today's account plan. The Run service checks current limits on admission.
	l := meta.Limits
	task.Definition.Limits = &api.ExecutionLimitRequest{Class: l.Class.Normalized(), TimeoutMS: l.TimeoutMS,
		MemoryMB: l.MemoryMB, CPUMillicores: l.CPUMillicores, EphemeralDiskMB: l.EphemeralDiskMB,
		MaxOutputBytes: l.MaxOutputBytes, MaxArtifactBytes: l.MaxArtifactBytes}
	task.Definition.Network = &api.ExecutionNetworkPolicy{Mode: api.ExecutionNetworkNone}
	task.Definition.Profile = api.ExecutionProfileStandard
	task.Definition.ArtifactStorage = api.ExecutionArtifactInline
	canonical, err := runtask.Canonical(task)
	sum := sha256.Sum256(canonical)
	return tools, err == nil && hex.EncodeToString(sum[:]) == meta.Digest
}
