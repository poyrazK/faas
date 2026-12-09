package state

import (
	"cmp"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func promotionTimelineSQLStateCounts(row sqlc.ReadPostgresPromotionTimelineSQLStatesRow) api.PostgresPromotionTimelineSQLStateCounts {
	return api.PostgresPromotionTimelineSQLStateCounts{
		Deadlock: row.Deadlock, LockNotAvailable: row.LockNotAvailable, QueryCanceled: row.QueryCanceled,
	}
}

func addPromotionTimelineBindingBreakdown(report *api.PostgresPromotionTimeline, before, after []sqlc.ReadPostgresPromotionTimelineSQLStatesRow) {
	result := &report.Sources.QueryErrors
	groups := make(map[string]*api.PostgresPromotionTimelineBindingGroup)
	for _, window := range []struct {
		rows     []sqlc.ReadPostgresPromotionTimelineSQLStatesRow
		evidence api.PostgresPromotionTimelineErrorWindow
		before   bool
	}{{before, result.Before, true}, {after, result.After, false}} {
		for _, row := range window.rows {
			group := groups[row.BindingID]
			if group == nil {
				group = &api.PostgresPromotionTimelineBindingGroup{
					BindingID: row.BindingID, Kind: "binding", AppID: row.AppID, App: row.AppSlug,
				}
				if row.BindingID == "" {
					group.Kind = api.PostgresUnattributedBinding
				}
				groups[row.BindingID] = group
			}
			binding := row.BindingID
			if binding == "" {
				binding = api.PostgresUnattributedBinding
			}
			counts := &api.PostgresPromotionTimelineBindingWindow{
				Counts: promotionTimelineSQLStateCounts(row),
				FollowUp: &api.ManagedPostgresErrorHistoryWindow{
					DatabaseID: report.DatabaseID, Binding: binding, From: *window.evidence.From, Until: *window.evidence.Until,
				},
			}
			if window.before {
				group.Before = counts
			} else {
				group.After = counts
			}
		}
	}
	breakdown := api.PostgresPromotionTimelineBindingBreakdown{Groups: make([]api.PostgresPromotionTimelineBindingGroup, 0, len(groups))}
	for _, group := range groups {
		if group.Before == nil && result.Before.Counts != nil {
			group.Before = &api.PostgresPromotionTimelineBindingWindow{}
		}
		if group.After == nil && result.After.Counts != nil {
			group.After = &api.PostgresPromotionTimelineBindingWindow{}
		}
		breakdown.Groups = append(breakdown.Groups, *group)
	}
	slices.SortFunc(breakdown.Groups, func(a, b api.PostgresPromotionTimelineBindingGroup) int {
		if order := cmp.Compare(promotionTimelineBindingTotal(b.After), promotionTimelineBindingTotal(a.After)); order != 0 {
			return order
		}
		if order := cmp.Compare(promotionTimelineBindingTotal(b.Before), promotionTimelineBindingTotal(a.Before)); order != 0 {
			return order
		}
		return cmp.Compare(a.BindingID, b.BindingID)
	})
	result.ByBinding = &breakdown
}

func promotionTimelineBindingTotal(window *api.PostgresPromotionTimelineBindingWindow) int64 {
	if window == nil {
		return 0
	}
	return window.Counts.Deadlock + window.Counts.LockNotAvailable + window.Counts.QueryCanceled
}
