package debugcompare

import (
	"slices"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// IsNamedRoute reports whether a label identifies a route. Overflow buckets
// may represent different routes in different releases.
func IsNamedRoute(label string) bool {
	return label != "" && label != "__route_other__" && !strings.HasSuffix(label, " __route_other__")
}

func namedComparisonRoutes(routes []api.DebugCompareRouteStats) []api.DebugCompareRouteStats {
	return slices.DeleteFunc(routes, func(row api.DebugCompareRouteStats) bool {
		return !IsNamedRoute(row.Route)
	})
}

func hasComparableRoute(routes []api.DebugCompareRouteStats, minimum int64) bool {
	for _, route := range routes {
		if IsNamedRoute(route.Route) && route.SourceN >= minimum && route.MirrorN >= minimum {
			return true
		}
	}
	return false
}

func merge(source, mirror map[string]Stats) []api.DebugCompareRouteStats {
	routes := make(map[string]api.DebugCompareRouteStats, len(source)+len(mirror))
	for route, s := range source {
		row := api.DebugCompareRouteStats{Route: route, SourceP50: s.P50, SourceP95: s.P95, SourceP99: s.P99, SourceN: s.N}
		if s.N > 0 {
			row.SourceServerErrors = &s.ServerErrors
			row.SourceSlowRequests = &s.SlowRequests
		}
		routes[route] = row
	}
	for route, m := range mirror {
		row := routes[route]
		row.Route, row.MirrorP50, row.MirrorP95, row.MirrorP99, row.MirrorN = route, m.P50, m.P95, m.P99, m.N
		if m.N > 0 {
			row.MirrorServerErrors = &m.ServerErrors
			row.MirrorSlowRequests = &m.SlowRequests
		}
		routes[route] = row
	}
	out := make([]api.DebugCompareRouteStats, 0, len(routes))
	for _, row := range routes {
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Route < out[j].Route })
	return out
}
