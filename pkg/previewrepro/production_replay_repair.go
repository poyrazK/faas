package previewrepro

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/onebox-faas/faas/pkg/api"
)

// ForReplayComparison uses isolated evidence to seed local repair. The
// checkout identity carries the comparison and fixture pin instead of a
// production failure receipt.
func ForReplayComparison(ctx context.Context, client *api.Client, app api.AppResponse, id string, includeFixture bool) (ProductionRepair, json.RawMessage, error) {
	if !supportsProductionRepair(app) || !api.ValidProductionReplayComparisonID(id) {
		return ProductionRepair{}, nil, productionRepairUnavailable("Select a replay comparison for a supported HTTP app.")
	}
	seed, err := client.GetProductionReplayRepair(ctx, app.Slug, id, includeFixture)
	if err != nil {
		return ProductionRepair{}, nil, err
	}
	comparison := seed.Comparison
	if seed.AppID != app.ID || comparison.App != app.Slug || comparison.ID != id ||
		!comparison.ReproducesRegression() || !api.ValidDeploymentResponseCheckID(comparison.Candidate.DeploymentID) ||
		!api.ValidSourceConfigurationCommit(seed.CommitSHA) || !api.ValidAgentRepository(seed.Repository) ||
		!api.ValidPreviewReproductionRoot(seed.SourceRoot) {
		return ProductionRepair{}, nil, productionRepairUnavailable("The comparison did not resolve to an exact GitHub-backed failing release.")
	}
	if includeFixture {
		digest := sha256.Sum256(seed.Fixture)
		if len(seed.Fixture) == 0 || len(seed.Fixture) > api.APISandboxSeedMaxBytes ||
			!json.Valid(seed.Fixture) || hex.EncodeToString(digest[:]) != comparison.FixtureSHA256 {
			return ProductionRepair{}, nil, productionRepairUnavailable("The returned test fixture does not match the comparison.")
		}
	}
	return ProductionRepair{
		App: app.Slug, AppID: app.ID, ComparisonID: id, FixtureSHA256: comparison.FixtureSHA256,
		DeploymentID: comparison.Candidate.DeploymentID, Repository: seed.Repository, CommitSHA: seed.CommitSHA,
		SourceRoot: seed.SourceRoot, Method: comparison.Candidate.Method, Path: comparison.Candidate.Path,
		RecordedHTTPStatus: comparison.Candidate.HTTPStatus,
	}, seed.Fixture, nil
}
