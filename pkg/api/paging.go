package api

import (
	"context"
	"net/http"
	"strconv"
)

// Opaque legacy cursors have no ordering. Remember them across the walk
// so a cycle cannot accumulate rows indefinitely. Keysets are strictly ordered.
type deploymentWalk struct {
	before string
	seen   map[string]bool
}

func (w *deploymentWalk) advance(page DeploymentListResponse) error {
	next, err := page.Continuation(w.before)
	if err != nil {
		return err
	}
	if next != "" && page.NextCursor == "" {
		if w.seen[next] {
			return errDeploymentCursor
		}
		if w.seen == nil {
			w.seen = make(map[string]bool)
		}
		w.seen[next] = true
	}
	w.before = next
	return nil
}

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
	var out []DeploymentResponse
	var walk deploymentWalk
	for {
		page, err := c.ListDeployments(ctx, walk.before, 200)
		if err != nil {
			return out, err
		}
		if err := walk.advance(page); err != nil {
			return out, err
		}
		out = append(out, page.Items...)
		if walk.before == "" {
			return out, nil
		}
		if err := ctx.Err(); err != nil {
			return out, err
		}
	}
}

// ListAppDeploymentsAll walks the cursor on GET /v1/apps/{slug}/deployments
// until the server returns an empty cursor.
func (c *Client) ListAppDeploymentsAll(ctx context.Context, slug string) ([]DeploymentResponse, error) {
	deployments, _, _, err := c.listAppDeploymentHistory(ctx, slug, omitAppDeploymentGraph)
	return deployments, err
}

// ListAppDeploymentsWithProductionGraph returns deployment history and the
// app's member of the active Production release graph, when one exists.
func (c *Client) ListAppDeploymentsWithProductionGraph(ctx context.Context, slug string) ([]DeploymentResponse, string, error) {
	deployments, serving, _, err := c.ListAppDeploymentsWithProductionCanary(ctx, slug)
	return deployments, serving, err
}

// ListAppDeploymentsWithProductionCanary reads the active and candidate graph
// members from the first page of deployment history.
func (c *Client) ListAppDeploymentsWithProductionCanary(ctx context.Context, slug string) ([]DeploymentResponse, string, string, error) {
	return c.listAppDeploymentHistory(ctx, slug, includeAppDeploymentGraph)
}

// ListAppDeploymentsForProductionRouting returns the first deployment page when
// it identifies the Production graph. Legacy weighted routing uses the full history.
func (c *Client) ListAppDeploymentsForProductionRouting(ctx context.Context, slug string) ([]DeploymentResponse, string, string, error) {
	return c.listAppDeploymentHistory(ctx, slug, preferAppDeploymentGraph)
}

type appDeploymentGraphMode uint8

const (
	omitAppDeploymentGraph appDeploymentGraphMode = iota
	includeAppDeploymentGraph
	preferAppDeploymentGraph
)

func (c *Client) listAppDeploymentHistory(ctx context.Context, slug string, graphMode appDeploymentGraphMode) ([]DeploymentResponse, string, string, error) {
	var out []DeploymentResponse
	var walk deploymentWalk
	var graphDeploymentID, candidateDeploymentID string
	for {
		page, err := c.listAppDeployments(ctx, slug, walk.before, 200, graphMode != omitAppDeploymentGraph && walk.before == "")
		if err != nil {
			return out, graphDeploymentID, candidateDeploymentID, err
		}
		if walk.before == "" {
			graphDeploymentID = page.ProductionGraphDeploymentID
			candidateDeploymentID = page.ProductionGraphCandidateDeploymentID
		}
		if graphMode == preferAppDeploymentGraph && graphDeploymentID != "" {
			return page.Items, graphDeploymentID, candidateDeploymentID, nil
		}
		if err := walk.advance(page); err != nil {
			return out, graphDeploymentID, candidateDeploymentID, err
		}
		out = append(out, page.Items...)
		if walk.before == "" {
			return out, graphDeploymentID, candidateDeploymentID, nil
		}
		if err := ctx.Err(); err != nil {
			return out, graphDeploymentID, candidateDeploymentID, err
		}
	}
}

// GetBuildsAll walks the next_before cursor on GET /v1/builds
// until the server returns an empty cursor, returning every
// build the account owns in started_at DESC NULLS LAST order
// (DEPLOY-PROV-6 follow-up / ADR-091, issue #741 close-out).
// Mirrors ListDeploymentsAll above.
//
// The server caps each page at 200 rows (handled by GetBuilds);
// this method requests max page size when walking. The
// `app`, `status`, and empty-cursor termination conditions all
// propagate through GetBuilds — callers that pass `app` /
// `status` only see the filtered slice walked to completion.
//
// The cursor is the opaque tuple `<started_at>|<id_hex>` from
// the server (post-review fix for the original single-column
// cursor that lost queued-build tails + sub-second rows past
// page 1). The helper threads it verbatim — no parsing here.
// See ADR-091 §3 + cmd/apid/handlers_ext.go::parseBuildCursor.
//
// Cancelling ctx stops the walk at the next page boundary — the
// current page's rows are returned up to the cancellation point.
func (c *Client) GetBuildsAll(ctx context.Context, app, status string) ([]BuildResponse, error) {
	var out []BuildResponse
	cursor := ""
	for {
		page, err := c.GetBuilds(ctx, app, status, cursor, 200)
		if err != nil {
			return out, err
		}
		out = append(out, page.Items...)
		if page.NextBefore == "" {
			return out, nil
		}
		cursor = page.NextBefore
		if err := ctx.Err(); err != nil {
			return out, err
		}
	}
}

// SecretsListPageMax is the largest page GET /v1/secrets serves. The CLI
// pages through account secrets with the same value so a client page size
// can never drift above the server cap (`gregale secrets audit` asked for
// 200 and failed every run with "Bad limit").
const SecretsListPageMax = 100

// ParseLimit parses a ?limit= query value with a strict 400 contract
// (issue #393 — matches /v1/invoices' parseInvoiceListParams shape).
// Returns:
//
//   - (nil, defaultN) when raw is "" — caller passes the default.
//   - (nil, n) when raw parses to an integer in [1, maxN].
//   - (*Problem, 0) when raw is malformed, < 1, or > maxN. The
//     Problem is RFC 7807-shaped, carries the limit + observed value
//     via WithLimit, and pins the docs URL via WithDocs so a customer
//     hitting the cap from a script gets an actionable message.
//   - (nil, n) when raw parses to a number inside the allowed range.
//
// label is the URL-friendly noun used in the WithDocs fragment
// (e.g. "instances", "secrets"). Must be lowercase plural so the
// docs URL stays stable across endpoints.
//
// Call site:
//
//	prob, limit := api.ParseLimit(r.URL.Query().Get("limit"), 25, 100, "instances")
//	if prob != nil { api.WriteProblem(w, prob); return }
//
// The matching free function (vs. a method) keeps the import cycle
// out of cmd/apid: pkg/api does not import cmd/apid, but cmd/apid
// already imports pkg/api, so the call direction is one-way.
func ParseLimit(raw string, defaultN, maxN int, label string) (*Problem, int) {
	if raw == "" {
		return nil, defaultN
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > maxN {
		observed := int64(0)
		if err == nil {
			observed = int64(n)
		}
		return NewProblem(http.StatusBadRequest, CodeValidation,
			"Bad limit", "expected 1.."+strconv.Itoa(maxN)).
			WithLimit(int64(maxN), observed).
			WithDocs(docsBase + "/faas_openapi_spec"), 0
	}
	return nil, n
}
