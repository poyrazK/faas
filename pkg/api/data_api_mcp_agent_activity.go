package api

// Activity of agents on the MCP data tools (ADR-20261205134954), read from the audit trail. CLI and MCP output, not an HTTP body.

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// DataAPIMCPAgentAuditPrefix is the kind prefix of every Data API MCP audit
// line: requests, refusals and settings changes.
const DataAPIMCPAgentAuditPrefix = "data_api.mcp_"

// DataAPIMCPAgentEvent is one audited MCP data request or refusal, as
// `data-api agents activity` and gregale_get_data_agent_activity show it.
type DataAPIMCPAgentEvent struct {
	At           string `json:"at"`
	Kind         string `json:"kind"`
	Agent        string `json:"agent,omitempty"`
	ConnectionID string `json:"connection_id,omitempty"`
	Operation    string `json:"operation,omitempty"`
	Target       string `json:"target,omitempty"`
	Status       int    `json:"status,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

// DataAPIMCPAgentActivity keeps the request and refusal events of one app,
// and of one agent when named, newest first, at most limit. Settings changes
// share the kind prefix and are left out; reads are never audited.
func DataAPIMCPAgentActivity(events []AuditEventResponse, slug, agent string, limit int) []DataAPIMCPAgentEvent {
	out := []DataAPIMCPAgentEvent{}
	for _, e := range events {
		var data struct {
			App          string `json:"app"`
			Agent        string `json:"agent"`
			ConnectionID string `json:"connection_id"`
			Operation    string `json:"operation"`
			Target       string `json:"target"`
			Relation     string `json:"relation"`
			Function     string `json:"function"`
			Bucket       string `json:"bucket"`
			File         string `json:"file"`
			Status       int    `json:"status"`
			Reason       string `json:"reason"`
		}
		if !dataAPIMCPRequestKind(e.Kind) || json.Unmarshal(e.Data, &data) != nil || data.App != slug || (agent != "" && data.Agent != agent) {
			continue
		}
		target := data.Target
		switch {
		case target != "":
		case data.Function != "":
			target = data.Function
		case data.Bucket != "":
			target = data.Bucket + "/" + data.File
		default:
			target = data.Relation
		}
		out = append(out, DataAPIMCPAgentEvent{At: e.At, Kind: e.Kind, Agent: data.Agent, ConnectionID: data.ConnectionID, Operation: data.Operation,
			Target: target, Status: data.Status, Reason: data.Reason})
		if len(out) == limit {
			break
		}
	}
	return out
}

// dataAPIMCPRequestKinds are the audited request kinds; settings changes
// share the prefix and are not activity.
var dataAPIMCPRequestKinds = []string{"write", "delete", "sign_file", "refused"}

func dataAPIMCPRequestKind(kind string) bool {
	rest, ok := strings.CutPrefix(kind, DataAPIMCPAgentAuditPrefix)
	return ok && slices.Contains(dataAPIMCPRequestKinds, rest)
}

// DataAPIMCPAgentActivity reads an app's newest MCP data requests and
// refusals, of one agent when named. It asks the audit trail for each
// request kind of this app alone, so settings changes and other apps cannot
// crowd its events out of the trail's page, and merges them newest first.
func (c *Client) DataAPIMCPAgentActivity(ctx context.Context, appID, slug, agent string, limit int) ([]DataAPIMCPAgentEvent, error) {
	var events []AuditEventResponse
	for _, kind := range dataAPIMCPRequestKinds {
		page, err := c.ListAuditEvents(ctx, "", DataAPIMCPAgentAuditPrefix+kind, appID, DataAPIMCPAgentActivityMax, false)
		if err != nil {
			return nil, err
		}
		events = append(events, page.Events...)
	}
	slices.SortStableFunc(events, func(a, b AuditEventResponse) int {
		at, _ := time.Parse(time.RFC3339Nano, a.At)
		bt, _ := time.Parse(time.RFC3339Nano, b.At)
		return bt.Compare(at)
	})
	return DataAPIMCPAgentActivity(events, slug, agent, limit), nil
}
