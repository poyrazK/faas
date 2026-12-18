package api

import (
	"context"
	"errors"
	"time"
)

// ListDeploymentsAll walks the deployment cursor on
// GET /v1/deployments until the server returns an empty cursor,
// returning every deployment in created_at DESC order. Useful for
// dashboards that want to render "every deploy ever" without forcing
// the customer to wire a loop.
//
// The server caps each page at 200 rows (handled by ListDeployments);
// this method requests max page size when walking.
//
// Cancelling ctx stops the walk at the next page boundary — the
// current page's rows are returned up to the cancellation point.
func (c *Client) ListDeploymentsAll(ctx context.Context) ([]DeploymentResponse, error) {
	return walkDeployments(ctx, func(before string) (DeploymentListResponse, error) {
		return c.ListDeployments(ctx, before, 200)
	})
}

// ListAppDeploymentsAll walks the app-scoped deployment cursor to completion.
func (c *Client) ListAppDeploymentsAll(ctx context.Context, slug string) ([]DeploymentResponse, error) {
	return walkDeployments(ctx, func(before string) (DeploymentListResponse, error) {
		return c.ListAppDeployments(ctx, slug, before, 200)
	})
}

var errDeploymentCursor = errors.New("invalid deployment history cursor")

// Treat keyset tokens as opaque. After the first one, a timestamp-only
// continuation would silently skip deployments tied at the page boundary.
func walkDeployments(ctx context.Context, fetch func(string) (DeploymentListResponse, error)) ([]DeploymentResponse, error) {
	var out []DeploymentResponse
	var before string
	seen := make(map[string]bool)
	keyset := false
	for {
		page, err := fetch(before)
		if err != nil {
			return out, err
		}
		next := page.NextCursor
		if next != "" {
			keyset = true
		} else if page.NextBefore != "" {
			if keyset {
				return out, errDeploymentCursor
			}
			next = page.NextBefore
			// Legacy timestamps can use different offsets or precision.
			if prev, err := time.Parse(time.RFC3339Nano, before); err == nil {
				if at, err := time.Parse(time.RFC3339Nano, next); err == nil && !at.Before(prev) {
					return out, errDeploymentCursor
				}
			}
		}
		if seen[next] {
			return out, errDeploymentCursor
		}
		out = append(out, page.Items...)
		if next == "" {
			return out, nil
		}
		if err := ctx.Err(); err != nil {
			return out, err
		}
		seen[next] = true
		before = next
	}
}
