package mcplisting

// ADR-20261129075023: behavior checks stored with a sold MCP server's
// listing, which the deploy gate runs against every production candidate.

import (
	"bytes"
	"encoding/json"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcphosting"
	"github.com/onebox-faas/faas/pkg/state"
)

// ApplyBehaviorChecks sets the listing's behavior checks: the request's, or
// on a republish that sends none the stored ones (prev, nil on a first
// publish), unless the request drops them. Kept checks are validated again,
// since the contract they run against may have changed.
func ApplyBehaviorChecks(req api.PutMCPListingRequest, l state.MCPListing, prev *state.MCPListing) (state.MCPListing, *api.Problem) {
	l.BehaviorChecks, l.BehaviorChecksSHA256 = nil, ""
	raw, kept := []byte(req.BehaviorChecks), false
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		raw = nil // null is unset, like an absent field: only drop_behavior_checks removes them
	}
	if len(raw) > 0 && req.DropBehaviorChecks {
		return state.MCPListing{}, invalid("behavior_checks and drop_behavior_checks are exclusive")
	}
	if len(raw) == 0 && !req.DropBehaviorChecks && prev != nil && len(prev.BehaviorChecks) > 0 {
		raw, kept = prev.BehaviorChecks, true
	}
	if len(raw) == 0 {
		return l, nil
	}
	refuse := func(detail string) (state.MCPListing, *api.Problem) {
		if kept {
			detail = "the stored behavior checks no longer fit this listing: " + detail + "; send new behavior_checks or drop_behavior_checks"
		}
		return state.MCPListing{}, invalid(detail)
	}
	if len(l.Contract) == 0 {
		return refuse("behavior checks need the listing's tool contract")
	}
	suite, canonical, sum, err := mcphosting.LoadBehaviorChecks(raw)
	if err != nil {
		return refuse("behavior_checks: " + err.Error())
	}
	contract, err := mcphosting.ReadContract(bytes.NewReader(l.Contract))
	if err != nil {
		return refuse("the tool contract does not read: " + err.Error())
	}
	if err := mcphosting.CheckBehaviorAgainstContract(suite, contract); err != nil {
		return refuse(err.Error())
	}
	l.BehaviorChecks, l.BehaviorChecksSHA256 = json.RawMessage(canonical), sum
	return l, nil
}
