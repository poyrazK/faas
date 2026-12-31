package mcpmanagement

// Deleting a sandbox tool or one of its versions (ADR-20261218142233,
// amendment "deleting tools over MCP"). A delete breaks its callers and
// cannot be undone, so the first call only says what it would break and
// answers a confirm value; the delete needs that value, and is refused once
// what it would break has changed.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type deleteSandboxToolArgs struct {
	Name        string `json:"name" jsonschema:"One of this account's own tools"`
	Version     int    `json:"version,omitempty" jsonschema:"Delete only this version. Give version or all_versions, not both"`
	AllVersions bool   `json:"all_versions,omitempty" jsonschema:"true deletes the tool: all its versions and its grants"`
	Confirm     string `json:"confirm,omitempty" jsonschema:"Omit to delete nothing and see what would stop working. To delete, after the user agreed, give the confirm value that answer had"`
}

// sandboxToolDeletePlan is what a delete would break.
type sandboxToolDeletePlan struct {
	Name        string                     `json:"name"`
	AllVersions bool                       `json:"all_versions"`
	Versions    []sandboxToolDeleteVersion `json:"versions"`
	// DefaultVersion is what the owner's calls that name no version run
	// now, and DefaultVersionAfter what they would run; 0 means such calls
	// fail.
	DefaultVersion      int `json:"default_version"`
	DefaultVersionAfter int `json:"default_version_after"`
	// Grantees may call the tool today, whichever versions a grant covers.
	Grantees []sandboxToolDeleteGrantee `json:"grantees"`
	// ActiveCalls are the tool's queued and running calls, of any version.
	ActiveCalls int64 `json:"active_calls"`

	toolID string
}

type sandboxToolDeleteVersion struct {
	Version int    `json:"version"`
	State   string `json:"state"`
}

type sandboxToolDeleteGrantee struct {
	Grantee    string `json:"grantee"`
	MinVersion int    `json:"min_version"`
	MaxVersion int    `json:"max_version,omitempty"`

	grantID string
}

// confirm names what the user agreed to: the tool, the versions that go,
// who loses access and what is left to call. Calls and version states move
// on their own and are left out.
func (p sandboxToolDeletePlan) confirm() (string, error) {
	versions := make([]int, 0, len(p.Versions))
	for _, v := range p.Versions {
		versions = append(versions, v.Version)
	}
	grants := make([]string, 0, len(p.Grantees))
	for _, g := range p.Grantees {
		grants = append(grants, g.grantID)
	}
	raw, err := json.Marshal([]any{p.toolID, p.AllVersions, versions, p.DefaultVersionAfter, grants})
	if err != nil {
		return "", fmt.Errorf("encode delete plan: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8]), nil
}

func (m *management) deleteSandboxTool(ctx context.Context, a deleteSandboxToolArgs) (any, error) {
	if err := validateOwnSandboxTool(a.Name); err != nil {
		return nil, err
	}
	if a.Version < 0 || (a.Version > 0) == a.AllVersions {
		return nil, invalid("invalid_argument", "give either version (a number from 1) or all_versions=true to delete the whole tool")
	}
	plan, err := m.sandboxToolDeletePlan(ctx, a)
	if err != nil {
		return nil, err
	}
	confirm, err := plan.confirm()
	if err != nil {
		return nil, err
	}
	if a.Confirm == "" {
		return map[string]any{"deleted": false, "plan": plan, "confirm": confirm, "next": "Nothing was deleted. Show the user what would stop working; " +
			"it cannot be undone. After they agree, repeat this call with this confirm value."}, nil
	}
	if a.Confirm != confirm {
		return nil, invalid("delete_not_confirmed", "nothing was deleted: confirm does not match what this delete would break now. "+
			"Call without confirm, show the user the new answer and use its confirm value")
	}
	out := map[string]any{"deleted": true, "name": a.Name}
	if a.AllVersions {
		err = m.client.DeleteSandboxTool(ctx, a.Name)
	} else {
		out["version"] = a.Version
		err = m.client.DeleteSandboxToolVersion(ctx, a.Name, a.Version)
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
	plan := sandboxToolDeletePlan{Name: tool.Name, AllVersions: a.AllVersions, toolID: tool.ID,
		Versions: []sandboxToolDeleteVersion{}, Grantees: []sandboxToolDeleteGrantee{}}
	for _, v := range tool.Versions {
		goes := a.AllVersions || v.N == a.Version
		if goes {
			plan.Versions = append(plan.Versions, sandboxToolDeleteVersion{Version: v.N, State: v.State})
		}
		if v.State == api.SandboxToolReady {
			plan.DefaultVersion = max(plan.DefaultVersion, v.N)
			if !goes {
				plan.DefaultVersionAfter = max(plan.DefaultVersionAfter, v.N)
			}
		}
	}
	if !a.AllVersions && len(plan.Versions) == 0 {
		// The version's own read answers with apid's not-found problem.
		v, err := m.client.GetSandboxToolVersion(ctx, a.Name, a.Version)
		if err != nil {
			return plan, err
		}
		plan.Versions = append(plan.Versions, sandboxToolDeleteVersion{Version: v.N, State: v.State})
	}
	grants, err := m.client.ListSandboxToolGrants(ctx, a.Name)
	if err != nil && !sandboxToolGrantsOff(err) {
		return plan, err
	}
	now := time.Now()
	for _, g := range grants.Grants {
		// The list keeps an expired grant until it is revoked.
		if g.ExpiresAt.After(now) {
			plan.Grantees = append(plan.Grantees, sandboxToolDeleteGrantee{Grantee: g.Grantee.Label, MinVersion: g.MinVersion,
				MaxVersion: g.MaxVersion, grantID: g.ID})
		}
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
