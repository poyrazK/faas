package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"

	"github.com/google/uuid"
)

// ProductionReplayRepair binds an isolated comparison to its candidate source.
// The synthetic fixture is returned only when requested by the repair client.
type ProductionReplayRepair struct {
	Comparison ProductionReplayComparison `json:"comparison"`
	AppID      string                     `json:"app_id"`
	Repository string                     `json:"repository"`
	CommitSHA  string                     `json:"commit_sha"`
	SourceRoot string                     `json:"source_root"`
	Fixture    json.RawMessage            `json:"fixture,omitempty"`
}

func ValidProductionReplayComparisonID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed != uuid.Nil && parsed.String() == id
}

func (c *Client) GetProductionReplayRepair(ctx context.Context, app, comparison string, includeFixture bool) (ProductionReplayRepair, error) {
	var out ProductionReplayRepair
	path := "/v1/apps/" + url.PathEscape(app) + "/replay-comparisons/" + url.PathEscape(comparison) + "/repair"
	if includeFixture {
		path += "?include_fixture=true"
	}
	err := c.doWithoutIdempotencyKey(ctx, http.MethodGet, path, nil, &out)
	return out, err
}
