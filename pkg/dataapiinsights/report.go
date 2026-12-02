package dataapiinsights

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Index inventory states in a Report.
const (
	IndexesLive        = "live"             // read from the runtime
	IndexesMCPOff      = "mcp_off"          // the API's MCP data tools are off: no server key to ask with
	IndexesOldRuntime  = "runtime_outdated" // the runtime predates /__gregale/indexes
	IndexesUnavailable = "unavailable"      // the runtime could not answer
)

// Sources are the reads a report makes: the app's retained logs (of one
// deployment, or all when "") and the runtime's index inventory through
// apid's MCP data route.
type Sources struct {
	Logs    func(ctx context.Context, deployment string) (io.ReadCloser, error)
	Indexes func(ctx context.Context) (api.DataAPIMCPResponse, error)
}

// Options shape a report. Since is an RFC3339 lookback start.
type Options struct {
	Since      string
	Deployment string
	Sort       string
	Limit      int
	// MinMS is the p95 below which a shape gets no index advice.
	MinMS float64
	// Previous, when set, is the deployment the current one is compared
	// with; Deployment must then name the current one.
	Previous string
}

// Report is the ranked shapes of one Data API with advice.
type Report struct {
	Since            string       `json:"since"`
	Deployment       string       `json:"deployment,omitempty"`
	Previous         string       `json:"previous_deployment,omitempty"`
	Sort             string       `json:"sort"`
	Records          int          `json:"records"`
	ShapedRequests   int          `json:"shaped_requests"`
	UnshapedRequests int          `json:"unshaped_requests"`
	Partial          string       `json:"partial,omitempty"`
	TotalShapes      int          `json:"total_shapes"`
	Shapes           []ShapeStats `json:"shapes"`
	Indexes          string       `json:"indexes"`
	IndexesTruncated bool         `json:"indexes_truncated,omitempty"`
	MissingIndexes   int          `json:"missing_indexes"`
}

// Build reads the logs, ranks the shapes, compares them with the previous
// deployment when asked and advises indexes for the slow ones. A failed
// index read leaves the shapes without advice and says why in Indexes.
func Build(ctx context.Context, src Sources, opts Options) (Report, error) {
	if opts.Sort == "" {
		opts.Sort = SortTime
	}
	report := Report{Since: opts.Since, Deployment: opts.Deployment, Previous: opts.Previous, Sort: opts.Sort, Shapes: []ShapeStats{}}
	current, err := collect(ctx, src, opts.Deployment, opts.Since)
	if err != nil {
		return report, err
	}
	report.Records, report.ShapedRequests, report.UnshapedRequests, report.Partial = current.Records, current.Shaped, current.Unshaped, current.Partial
	shapes := current.Shapes(opts.Sort)
	report.TotalShapes = len(shapes)
	if opts.Limit > 0 && len(shapes) > opts.Limit {
		shapes = shapes[:opts.Limit]
	}
	if opts.Previous != "" {
		previous, err := collect(ctx, src, opts.Previous, opts.Since)
		if err != nil {
			return report, err
		}
		Compare(shapes, previous.Shapes(opts.Sort))
	}
	inventory, state := readInventory(ctx, src)
	report.Indexes, report.IndexesTruncated = state, inventory.Truncated
	for i := range shapes {
		if p := shapes[i].P95(); state == IndexesLive && p != nil && *p >= opts.MinMS {
			shapes[i].Advice = Advise(shapes[i], inventory)
			if shapes[i].Advice.Missing() {
				report.MissingIndexes++
			}
		}
	}
	report.Shapes = shapes
	return report, nil
}

func collect(ctx context.Context, src Sources, deployment, since string) (*Collector, error) {
	start, _ := time.Parse(time.RFC3339Nano, since)
	c := NewCollector(start)
	body, err := src.Logs(ctx, deployment)
	if err != nil {
		return c, err
	}
	defer func() { _ = body.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = body.Close() })
	defer stop()
	c.Partial = Read(ctx, body, true, c.Observe)
	return c, nil
}

func readInventory(ctx context.Context, src Sources) (Inventory, string) {
	var inventory Inventory
	answer, err := src.Indexes(ctx)
	var problem *api.APIError
	switch {
	case errors.As(err, &problem) && problem.Problem.Code == api.CodeDataAPIMCPDisabled:
		return inventory, IndexesMCPOff
	case err != nil:
		return inventory, IndexesUnavailable
	case answer.Status == 404:
		return inventory, IndexesOldRuntime
	case answer.Status != 200 || json.Unmarshal(answer.Body, &inventory) != nil || inventory.Version != 1:
		return Inventory{}, IndexesUnavailable
	}
	return inventory, IndexesLive
}

// Deployments picks the deployments a comparison reads from a newest-first
// list: the newest live one and the newest older one that did not fail.
func Deployments(items []api.DeploymentResponse) (current, previous string) {
	for _, d := range items {
		switch {
		case current == "" && d.Status == "live":
			current = d.ID
		case current != "" && d.Status != "failed":
			return current, d.ID
		}
	}
	return current, ""
}
