package insights

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
)

func EventPathsRange(req api.InsightEventPathsRequest, now time.Time, retentionDays int, exact bool) (Range, error) {
	if !flags.ValidEventName(req.Event) {
		return Range{}, invalid("choose a valid starting event")
	}
	if req.From.IsZero() || req.Until.IsZero() {
		return Range{}, invalid("provide from and until for the path window")
	}
	rng, err := ResolveRange(&req.From, &req.Until, now, retentionDays, 0)
	if err != nil {
		return Range{}, err
	}
	if exact && (!req.From.Equal(rng.From) || !req.Until.Equal(rng.Until)) {
		return Range{}, invalid("refresh Paths to select a branch within retained event history")
	}
	return rng, nil
}

type pathNode struct {
	accounts, stopped int64
	children          map[string]*pathNode
}

func (n *pathNode) add(events []string, accounts int64, depth int) {
	n.accounts += accounts
	if len(events) == 0 {
		if depth < api.AnalyticsPathSteps {
			n.stopped += accounts
		}
		return
	}
	if n.children == nil {
		n.children = make(map[string]*pathNode)
	}
	child := n.children[events[0]]
	if child == nil {
		child = &pathNode{}
		n.children[events[0]] = child
	}
	child.add(events[1:], accounts, depth+1)
}

func (n *pathNode) branch(event string) api.InsightEventPathBranch {
	out := api.InsightEventPathBranch{
		Event: event, Accounts: n.accounts, StoppedAccounts: n.stopped,
		Children: make([]api.InsightEventPathBranch, 0, min(api.AnalyticsPathBranches, len(n.children))),
	}
	keys := slices.SortedFunc(maps.Keys(n.children), func(a, b string) int {
		if c := cmp.Compare(n.children[b].accounts, n.children[a].accounts); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})
	for i, name := range keys {
		if i < api.AnalyticsPathBranches {
			out.Children = append(out.Children, n.children[name].branch(name))
		} else {
			out.OtherAccounts += n.children[name].accounts
		}
	}
	return out
}

func eventPathsQuery(environmentID, event string, rng Range) state.AnalyticsEventPathsQuery {
	return state.AnalyticsEventPathsQuery{
		EnvironmentID: environmentID, Event: event, From: rng.From, Until: rng.Until,
		Window: api.AnalyticsPathWindow, AnchorLimit: api.AnalyticsPathMaxAccounts + 1, Steps: api.AnalyticsPathSteps,
	}
}

func queryEventPaths(ctx context.Context, store Store, query state.AnalyticsEventPathsQuery) (state.AnalyticsEventPathsResult, error) {
	paths, ok := store.(state.AnalyticsEventPathStore)
	if !ok {
		return state.AnalyticsEventPathsResult{}, errors.New("analytics event paths unavailable")
	}
	result, err := paths.AnalyticsEventPaths(ctx, query)
	if err == nil && result.Anchors >= int64(query.AnchorLimit) {
		err = invalid("more than %d accounts started this path. Choose a shorter lookback or a less frequent starting event", api.AnalyticsPathMaxAccounts)
	}
	return result, err
}

func EventPaths(ctx context.Context, store Store, environmentID string, req api.InsightEventPathsRequest, rng Range) (api.InsightEventPaths, error) {
	result, err := queryEventPaths(ctx, store, eventPathsQuery(environmentID, req.Event, rng))
	if err != nil {
		return api.InsightEventPaths{}, err
	}
	root := &pathNode{}
	for _, group := range result.Groups {
		root.add(group.Events, group.Accounts, 0)
	}
	req.From, req.Until = rng.From, rng.Until
	return api.InsightEventPaths{Query: req, Root: root.branch(req.Event), OpenWindows: result.OpenWindows}, nil
}

func EventPathAccounts(ctx context.Context, store Store, environmentID string, req api.InsightEventPathAccountsRequest, rng Range) (api.InsightEventPathAccountsPage, error) {
	if req.Prefix == nil {
		return api.InsightEventPathAccountsPage{}, invalid("provide the path prefix, using an empty list for the starting event")
	}
	if len(req.Prefix) > api.AnalyticsPathSteps || (req.Terminal && len(req.Prefix) == api.AnalyticsPathSteps) {
		return api.InsightEventPathAccountsPage{}, invalid("select a branch within the first %d follow-up events", api.AnalyticsPathSteps)
	}
	for _, event := range req.Prefix {
		if !flags.ValidEventName(event) {
			return api.InsightEventPathAccountsPage{}, invalid("the selected branch must contain valid event names")
		}
	}
	after, err := accountCursor(req.After)
	if err != nil {
		return api.InsightEventPathAccountsPage{}, err
	}
	query := eventPathsQuery(environmentID, req.Query.Event, rng)
	query.Accounts, query.Prefix, query.Terminal = true, req.Prefix, req.Terminal
	query.After, query.PageLimit = after, analyticsAccountsPageSize+1
	result, err := queryEventPaths(ctx, store, query)
	if err != nil {
		return api.InsightEventPathAccountsPage{}, err
	}
	out := api.InsightEventPathAccountsPage{From: rng.From, Until: rng.Until, Total: result.Matched,
		Accounts: make([]api.InsightEventPathAccount, 0, min(len(result.Accounts), analyticsAccountsPageSize))}
	for _, row := range result.Accounts[:min(len(result.Accounts), analyticsAccountsPageSize)] {
		out.Accounts = append(out.Accounts, api.InsightEventPathAccount{
			CustomerID: row.CustomerID, StartedAt: row.StartedAt, Events: row.Events,
		})
	}
	if len(result.Accounts) > analyticsAccountsPageSize {
		out.NextCursor = out.Accounts[len(out.Accounts)-1].CustomerID
	}
	return out, nil
}
