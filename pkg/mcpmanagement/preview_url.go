package mcpmanagement

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/sync/errgroup"
)

func parsePullRequestURL(raw string) (string, int, error) {
	repo, number, err := api.ParseGitHubPullRequestURL(raw)
	if err != nil {
		return "", 0, invalid("invalid_argument", err.Error())
	}
	return repo, number, nil
}

type pullRequestPreview struct {
	production  *api.PreviewProductionHandoff
	parentID    string
	preview     api.PreviewResourceResponse
	environment *api.PreviewEnvironmentStatusResponse
}

func (m *management) previewByPullRequestURL(ctx context.Context, app, rawURL string, production bool) (any, error) {
	repo, number, err := parsePullRequestURL(rawURL)
	if err != nil {
		return nil, err
	}
	candidates := make(map[string]string)
	switch {
	case app != "" && (m.opts.AllowedApps != nil || m.opts.Org == ""):
		candidates[app] = m.opts.AllowedApps[app]
	case m.opts.AllowedApps != nil:
		candidates = m.opts.AllowedApps
	default:
		apps, err := listApps(ctx, m.client, m.opts.Org)
		if err != nil {
			return nil, err
		}
		for _, candidate := range apps {
			if (app == "" || app == candidate.Slug) && candidate.PreviewOfSlug == "" && candidate.ID != "" {
				candidates[candidate.Slug] = candidate.ID
			}
		}
	}

	parents := slices.Sorted(maps.Keys(candidates))
	matches := make([]pullRequestPreview, len(parents))
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(8)
	for i, parent := range parents {
		if groupCtx.Err() != nil {
			break
		}
		group.Go(func() error {
			match, err := m.findPullRequestPreview(groupCtx, parent, candidates[parent], repo, number, production)
			if err == nil {
				matches[i] = match
			}
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, invalid("preview_lookup_unavailable", "Gregale could not finish looking up this pull request. Try again or supply its parent app.")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var choices []string
	var selected pullRequestPreview
	for i, match := range matches {
		if match.environment != nil || match.production != nil {
			choices = append(choices, parents[i])
			selected = match
		}
	}
	missing := invalid("preview_environment_not_found", "No recorded Gregale preview for this GitHub pull request is available to this connection.")
	switch len(choices) {
	case 0:
		return nil, missing
	case 1:
		recheck := func(ctx context.Context) error {
			if !m.previewParentStillAllowed(ctx, choices[0], selected.parentID) {
				return missing
			}
			return nil
		}
		if selected.environment == nil {
			return archivedPreviewResult(selected.production, recheck), nil
		}
		value, err := m.recordedPreviewResult(ctx, selected.preview, selected.environment, true, selected.production)
		if err != nil {
			return nil, err
		}
		return &guardedRead{value: value, check: recheck}, nil
	default:
		for i, match := range matches {
			if (match.environment != nil || match.production != nil) && !m.previewParentStillAllowed(ctx, parents[i], match.parentID) {
				return nil, missing
			}
		}
		return nil, invalid("preview_parent_ambiguous", "Choose a parent app and call again with app and pull_request_url. Matching apps are "+strings.Join(choices, ", ")+".")
	}
}

func (m *management) previewParentStillAllowed(ctx context.Context, parent, id string) bool {
	current, err := m.consentedApp(ctx, parent, false)
	return err == nil && current.Slug == parent && current.ID == id
}

func (m *management) findPullRequestPreview(ctx context.Context, parent, expectedID, repo string, number int, includeProduction bool) (pullRequestPreview, error) {
	var match pullRequestPreview
	var liveHandoff *api.PreviewProductionHandoff
	slug, err := api.PRPreviewSlug(parent, number)
	if err != nil || m.opts.AllowedApps != nil && expectedID == "" {
		return match, nil //nolint:nilerr // Invalid or unconsented candidates are omitted from preview matches.
	}
	production, err := m.consentedApp(ctx, parent, false)
	if err != nil {
		return match, skipUnavailablePreview(err)
	}
	if production.Slug != parent || production.ID == "" || expectedID != "" && production.ID != expectedID {
		return match, nil
	}
	if includeProduction {
		handoff, err := m.previewProduction(ctx, production, slug, repo)
		if err != nil {
			return match, skipUnavailablePreview(err)
		}
		if handoff.PreviewRetired {
			return pullRequestPreview{parentID: production.ID, production: handoff}, nil
		}
		liveHandoff = handoff
	}
	preview, err := m.loadPreviewOf(ctx, parent, production.ID, slug)
	if err != nil {
		return match, skipUnavailablePreview(err)
	}
	if preview.App.PreviewPRNumber != number {
		return match, nil
	}
	environment, err := m.client.GetRecordedPreviewEnvironment(ctx, preview.App)
	if err != nil {
		return match, skipUnavailablePreview(err)
	}
	if environment == nil || !strings.EqualFold(environment.RepoFullName, repo) {
		return match, nil
	}
	if !api.ValidSourceConfigurationCommit(environment.CommitSHA) {
		return match, invalid("invalid_response", "Gregale returned a preview without a valid commit SHA")
	}
	return pullRequestPreview{parentID: production.ID, preview: preview, environment: environment, production: liveHandoff}, nil
}

func skipUnavailablePreview(err error) error {
	var upstream *api.APIError
	var input *inputError
	if errors.As(err, &upstream) && (upstream.Problem.Status == http.StatusNotFound || upstream.Problem.Status == http.StatusForbidden) ||
		errors.As(err, &input) && input.code == "app_access_denied" {
		return nil
	}
	return err
}
