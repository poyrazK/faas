package mcpmanagement

// ADR-20261121170000: route resource peaks and route splits for agents. An
// agent reads which routes an app's memory and CPU peaks come from and the
// split the platform suggests, reviews applying that split (or undoing a
// finished one) as a plan, and applies it with gregale_apply_operation like
// any other operation. The split itself runs on the server: it creates the
// route's app, routes the path to it, and sizes the app down.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routeresources"
)

type routeResourcesArgs struct {
	App   string `json:"app" jsonschema:"Existing app slug"`
	Since string `json:"since,omitempty" jsonschema:"Lookback window as a Go duration (24h by default, at most 336h)"`
}

type planRouteSplitArgs struct {
	App     string `json:"app" jsonschema:"Existing app slug"`
	Op      string `json:"op" jsonschema:"apply (the suggested split) or undo (a finished split)"`
	Since   string `json:"since,omitempty" jsonschema:"For apply: the window the suggestion was read over (24h by default)"`
	SplitID string `json:"split_id,omitempty" jsonschema:"For undo: the split to reverse"`
	Reason  string `json:"reason" jsonschema:"Reviewable reason; at most 280 characters"`
}

// routeSplitChange is the stored plan request. An apply carries the
// suggestion as reviewed; the server refuses it (route_split_changed) when
// its own suggestion has moved since.
type routeSplitChange struct {
	Op      string                       `json:"op"`
	Request *api.CreateRouteSplitRequest `json:"request,omitempty"`
	SplitID string                       `json:"split_id,omitempty"`
}

func registerRouteSplits(s *mcp.Server, m *management) {
	register(s, m, "gregale_get_route_resources", "Read which routes an app's memory and CPU peaks come from over a window, and the split the platform suggests when one rarely-called route sizes the whole app. Read-only.", m.getRouteResources)
	register(s, m, "gregale_list_route_splits", "List the app's route splits (a route moved to its own app) with their phase: creating, deploying, rule_live, done, rolled_back or undone. Read-only.", m.listRouteSplits)
	register(s, m, "gregale_plan_route_split", "Review applying the app's suggested route split (op apply: a new app serves the route, sized for it, and the app is sized down) or undoing a finished one (op undo: the app serves the route again at its earlier size and the route's app is deleted). Changes nothing; apply with gregale_apply_operation, then follow it with gregale_list_route_splits.", m.planRouteSplit)
}

func validRouteWindow(since string) error {
	if since == "" {
		return nil
	}
	d, err := time.ParseDuration(since)
	if err != nil || d <= 0 || d > api.RouteResourceWindowMax {
		return invalid("invalid_argument", fmt.Sprintf("since must be a positive duration of at most %s", api.RouteResourceWindowMax))
	}
	return nil
}

func (m *management) getRouteResources(ctx context.Context, a routeResourcesArgs) (any, error) {
	if err := validRouteWindow(a.Since); err != nil {
		return nil, err
	}
	if _, err := m.consentedApp(ctx, a.App, false); err != nil {
		return nil, err
	}
	return m.client.GetAppRouteResources(ctx, a.App, api.RouteResourcesOptions{Since: a.Since})
}

func (m *management) listRouteSplits(ctx context.Context, a appArgs) (any, error) {
	if _, err := m.consentedApp(ctx, a.App, false); err != nil {
		return nil, err
	}
	return m.client.ListAppRouteSplits(ctx, a.App)
}

func (m *management) planRouteSplit(ctx context.Context, a planRouteSplitArgs) (any, error) {
	if _, err := m.consentedApp(ctx, a.App, true); err != nil {
		return nil, err
	}
	var req routeSplitChange
	var view any
	var effect string
	switch a.Op {
	case "apply":
		if a.SplitID != "" {
			return nil, invalid("invalid_argument", "split_id is for undo")
		}
		if err := validRouteWindow(a.Since); err != nil {
			return nil, err
		}
		res, err := m.client.GetAppRouteResources(ctx, a.App, api.RouteResourcesOptions{Since: a.Since})
		if err != nil {
			return nil, err
		}
		s := res.Split
		if s == nil {
			return nil, invalid("no_split_suggested", "no route of "+a.App+" holds most of its memory or CPU peaks while running in few minutes; read gregale_get_route_resources")
		}
		kind := s.Kind
		if kind == "" {
			kind = routeresources.SplitMemory
		}
		req = routeSplitChange{Op: a.Op, Request: &api.CreateRouteSplitRequest{
			Kind: kind, Route: s.Route, Method: s.Method, RouteRAMMB: s.RouteRAMMB, MainRAMMB: s.MainRAMMB, Since: a.Since,
		}}
		view = s
		effect = fmt.Sprintf("A new app gets %s's live build, variables, secrets and bindings and serves %s at %d MB once it is live; requests for every other route stay on %s.",
			a.App, s.Route, s.RouteRAMMB, a.App)
		if kind == routeresources.SplitMemory {
			effect += fmt.Sprintf(" %s is then sized from %d MB to %d MB.", a.App, s.CurrentRAMMB, s.MainRAMMB)
		}
		if s.RouteRAMOverPlan {
			effect += " The route needs more memory than the plan's largest app, so the split will be refused until the plan allows it."
		}
	case "undo":
		if a.SplitID == "" {
			return nil, invalid("invalid_argument", "undo needs split_id; read gregale_list_route_splits")
		}
		if err := validateSegment(a.SplitID, "split_id"); err != nil {
			return nil, err
		}
		split, err := m.client.GetAppRouteSplit(ctx, a.App, a.SplitID)
		if err != nil {
			return nil, err
		}
		if split.Phase != "done" {
			return nil, invalid("invalid_argument", "only a finished split can be undone; split "+split.ID+" is "+split.Phase)
		}
		req = routeSplitChange{Op: a.Op, SplitID: split.ID}
		view = split
		effect = fmt.Sprintf("%s serves %s again", a.App, split.Route)
		if split.MainResized {
			effect += fmt.Sprintf(" at %d MB", split.PreviousRAMMB)
		}
		effect += fmt.Sprintf(", and the route's app %s is deleted with its own bindings.", split.TargetSlug)
	default:
		return nil, invalid("invalid_argument", "op must be apply or undo")
	}
	p, err := m.operationBase(ctx, operationArgs{App: a.App, Reason: a.Reason}, "route_split_change", req)
	if err != nil {
		return nil, err
	}
	p.Operation.Changes, _ = json.Marshal(view)
	p.TrafficEffect = effect
	return m.savePlan(p)
}

// runRouteSplitChange applies a route split plan. An apply the server
// refuses because its suggestion moved since the review is stale, not
// failed: the agent reads the new suggestion and plans again.
func (m *management) runRouteSplitChange(ctx context.Context, p *releasePlan) (any, error) {
	var req routeSplitChange
	if err := json.Unmarshal(p.Operation.Request, &req); err != nil {
		return nil, err
	}
	switch {
	case req.Op == "apply" && req.Request != nil:
		split, err := m.client.CreateAppRouteSplit(ctx, p.App, *req.Request)
		var apiErr *api.APIError
		if errors.As(err, &apiErr) && apiErr.Problem.Code == api.CodeRouteSplitChanged {
			return nil, invalid("plan_stale", "the suggested split changed after this plan; read gregale_get_route_resources and plan again")
		}
		return split, err
	case req.Op == "undo" && req.SplitID != "":
		split, err := m.client.UndoAppRouteSplit(ctx, p.App, req.SplitID)
		var apiErr *api.APIError
		if errors.As(err, &apiErr) && apiErr.Problem.Status == http.StatusConflict {
			return nil, invalid("plan_stale", "the split is no longer finished; read gregale_list_route_splits")
		}
		return split, err
	}
	return nil, invalid("invalid_plan", "unsupported route split change")
}
