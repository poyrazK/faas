package apidserver

// Operator WAF emergency rule report (ADR-20261202210153 amendment 2).
//
//	GET /v1/admin/obs/waf-emergency?window=24h

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/edgerules"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) obsWAFEmergency(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if allowed, prob := s.adminAllows(acct); !allowed {
		api.WriteProblem(w, prob)
		return
	}
	window, prob := parseWAFEmergencyWindow(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	ctx := r.Context()
	now := time.Now().UTC()
	in := edgerules.EmergencyStatsInput{
		Now: now, Window: window, Samples: edgerules.ReadEmergencyStats(ctx, s.promqlClient, window, now),
		Set: s.configuredWAFEmergencyRuleSet(),
	}
	if s.runtimeConfig != nil {
		in.Version = s.runtimeConfig.version(api.EdgeWAFEmergencyRulesKey)
	}
	in.Lookup = func(appID string) (string, string, bool) {
		app, err := s.store.AppByID(ctx, appID)
		if err != nil {
			return "", "", false
		}
		return app.Slug, app.AccountID, true
	}
	in.Excluded = s.wafEmergencyExcludedFunc(ctx)
	if events, ok := s.store.(state.EdgeRuleEventStore); ok {
		in.Events = func(appID, ruleUUID string, since time.Time) []state.EdgeRuleEvent {
			rows, err := events.ListEdgeRuleEvents(ctx, state.EdgeRuleEventQuery{AppID: appID, RuleID: ruleUUID, Since: since, Limit: api.ObsWAFEmergencyEventsPerApp})
			if err != nil {
				s.log.Warn("waf emergency report: read events", "app_id", appID, "err", err)
				return nil
			}
			return rows
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, edgerules.BuildEmergencyStats(in))
}

// wafEmergencyExcludedFunc reads each app's exclusions once per report.
func (s *server) wafEmergencyExcludedFunc(ctx context.Context) func(appID, rule string) bool {
	reader, ok := s.store.(state.WAFEmergencyExclusionReader)
	if !ok {
		return nil
	}
	byApp := map[string][]string{}
	return func(appID, rule string) bool {
		ids, seen := byApp[appID]
		if !seen {
			rows, err := reader.ListAppWAFEmergencyExclusions(ctx, appID)
			if err != nil {
				s.log.Warn("waf emergency report: read exclusions", "app_id", appID, "err", err)
			}
			for _, x := range rows {
				ids = append(ids, x.RuleID)
			}
			byApp[appID] = ids
		}
		return slices.Contains(ids, rule)
	}
}

func parseWAFEmergencyWindow(r *http.Request) (time.Duration, *api.Problem) {
	raw := r.URL.Query().Get("window")
	if raw == "" {
		return api.ObsWAFEmergencyWindowDefault, nil
	}
	d, err := time.ParseDuration(raw)
	if err == nil && d >= api.ObsWAFEmergencyWindowMin && d <= api.ObsWAFEmergencyWindowMax {
		return d, nil
	}
	detail := fmt.Sprintf("window must be a duration from %dm to %dh, such as %dh; got %q",
		int(api.ObsWAFEmergencyWindowMin.Minutes()), int(api.ObsWAFEmergencyWindowMax.Hours()), int(api.ObsWAFEmergencyWindowDefault.Hours()), raw)
	prob := api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad window", detail)
	prob.DocsURL = api.ObsWAFEmergencyDocsURL
	if err == nil {
		// Out of range: the bound crossed and the value, in seconds.
		limit := api.ObsWAFEmergencyWindowMax
		if d < api.ObsWAFEmergencyWindowMin {
			limit = api.ObsWAFEmergencyWindowMin
		}
		prob = prob.WithLimit(int64(limit.Seconds()), int64(d.Seconds()))
	}
	return 0, prob
}
