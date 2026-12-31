package mcpmanagement

// Deleting a sandbox tool or one of its versions (ADR-20261218142233,
// amendment "deleting tools over MCP"). A delete breaks its callers and
// cannot be undone, so the first call only says what it would break.

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

type deleteSandboxToolArgs struct {
	Name string `json:"name" jsonschema:"One of this account's own tools"`
	// Version is a pointer so that an explicit 0 is refused, not read as
	// the whole tool.
	Version *int `json:"version,omitempty" jsonschema:"Delete only this version; omit to delete the tool, all its versions and its grants"`
	Confirm bool `json:"confirm,omitempty" jsonschema:"false deletes nothing and returns what would stop working; true deletes, after the user agreed"`
}

// sandboxToolDeletePlan is what a delete would break.
type sandboxToolDeletePlan struct {
	Name      string `json:"name"`
	Versions  []int  `json:"versions"`
	WholeTool bool   `json:"whole_tool"`
	// DefaultVersion is what calls that name no version run now, and
	// DefaultVersionAfter what they would run; 0 means such calls fail.
	DefaultVersion      int `json:"default_version"`
	DefaultVersionAfter int `json:"default_version_after"`
	// Grantees may call the tool today, whichever versions a grant covers.
	Grantees []sandboxToolDeleteGrantee `json:"grantees"`
	// ActiveCalls are the tool's queued and running calls, of any version.
	ActiveCalls int64 `json:"active_calls"`
}

type sandboxToolDeleteGrantee struct {
	Grantee    string `json:"grantee"`
	MinVersion int    `json:"min_version"`
	MaxVersion int    `json:"max_version,omitempty"`
}

func (m *management) deleteSandboxTool(ctx context.Context, a deleteSandboxToolArgs) (any, error) {
	if err := validateOwnSandboxTool(a.Name); err != nil {
		return nil, err
	}
	if a.Version != nil && *a.Version < 1 {
		return nil, invalid("invalid_argument", "version must be a number from 1; omit it to delete the whole tool")
	}
	if !a.Confirm {
		plan, err := m.sandboxToolDeletePlan(ctx, a)
		if err != nil {
			return nil, err
		}
		return map[string]any{"deleted": false, "plan": plan, "next": "Nothing was deleted. Show the user what would stop working; " +
			"it cannot be undone. After they agree, repeat this call with confirm=true."}, nil
	}
	out := map[string]any{"deleted": true, "name": a.Name}
	var err error
	if a.Version != nil {
		out["version"] = *a.Version
		err = m.client.DeleteSandboxToolVersion(ctx, a.Name, *a.Version)
	} else {
		err = m.client.DeleteSandboxTool(ctx, a.Name)
	}
	if err != nil {
		return nil, err
	}
	m.sandboxToolList.stale()
	return out, nil
}

func (m *management) sandboxToolDeletePlan(ctx context.Context, a deleteSandboxToolArgs) (sandboxToolDeletePlan, error) {
	tool, err := m.client.GetSandboxTool(ctx, a.Name)
	if err != nil {
		return sandboxToolDeletePlan{}, err
	}
	plan := sandboxToolDeletePlan{Name: tool.Name, WholeTool: a.Version == nil, Versions: []int{}, Grantees: []sandboxToolDeleteGrantee{}}
	for _, v := range tool.Versions {
		goes := a.Version == nil || v.N == *a.Version
		if goes {
			plan.Versions = append(plan.Versions, v.N)
		}
		if v.State == api.SandboxToolReady {
			plan.DefaultVersion = max(plan.DefaultVersion, v.N)
			if !goes {
				plan.DefaultVersionAfter = max(plan.DefaultVersionAfter, v.N)
			}
		}
	}
	if a.Version != nil && len(plan.Versions) == 0 {
		// The version's own read answers with apid's not-found problem.
		if _, err := m.client.GetSandboxToolVersion(ctx, a.Name, *a.Version); err != nil {
			return plan, err
		}
		plan.Versions = append(plan.Versions, *a.Version)
	}
	grants, err := m.client.ListSandboxToolGrants(ctx, a.Name)
	if err != nil && !sandboxToolGrantsOff(err) {
		return plan, err
	}
	for _, g := range grants.Grants {
		plan.Grantees = append(plan.Grantees, sandboxToolDeleteGrantee{Grantee: g.Grantee.Label, MinVersion: g.MinVersion, MaxVersion: g.MaxVersion})
	}
	calls, err := m.client.ListSandboxToolCalls(ctx, a.Name, api.ListSandboxToolCallsQuery{Limit: 1})
	if err != nil {
		return plan, err
	}
	if calls.Totals != nil {
		plan.ActiveCalls = calls.Totals.Active
	}
	return plan, nil
}
