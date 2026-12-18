package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) debugRouteRecoveryHandler(w http.ResponseWriter, r *http.Request, acct state.Account) {
	q := r.URL.Query()
	window := api.AppHealthMetricsWindow
	var minutes int
	if q.Has("window_minutes") {
		var err error
		minutes, err = strconv.Atoi(q.Get("window_minutes"))
		if err != nil || !api.ValidDebugRouteRecoveryWindowMinutes(minutes) {
			api.WriteProblem(w, api.ErrValidation("window_minutes must be 5, 10, 15, 20, 25, or 30"))
			return
		}
		window = time.Duration(minutes) * time.Minute
	}
	target, ok := s.debugRouteReadTarget(w, r, acct, window)
	if !ok {
		return
	}
	route := api.DebugRouteSelector{Method: q.Get("method"), Path: q.Get("path")}
	if !route.Valid() {
		api.WriteProblem(w, api.ErrValidation("provide an exact method and telemetry path"))
		return
	}
	compare := q.Get("compare_rollout")
	if compare != "" && compare != "true" && compare != "false" {
		api.WriteProblem(w, api.ErrValidation("compare_rollout must be true or false"))
		return
	}
	success := q.Get("compare_success")
	if success != "" && success != "true" && success != "false" {
		api.WriteProblem(w, api.ErrValidation("compare_success must be true or false"))
		return
	}
	runtime := q.Get("include_runtime")
	if runtime != "" && runtime != "true" && runtime != "false" {
		api.WriteProblem(w, api.ErrValidation("include_runtime must be true or false"))
		return
	}
	signal := q.Get("signal")
	if signal != "" && signal != "errors" && signal != "latency" {
		api.WriteProblem(w, api.ErrValidation("signal must be errors or latency"))
		return
	}
	if signal == "latency" && (compare == "true" || success == "true" || runtime == "true") {
		api.WriteProblem(w, api.ErrValidation("latency cannot be combined with 5xx comparison options"))
		return
	}
	startupGroup := q.Get("startup_group")
	if q.Has("startup_group") && (signal != "latency" || !api.ValidDebugRouteStartupGroup(startupGroup)) {
		api.WriteProblem(w, api.ErrValidation("startup_group must be warm or cold-start and requires signal=latency"))
		return
	}
	reader, ok := s.store.(state.DebugRouteRecoveryReader)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("read route recovery evidence"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.MCPIncidentSectionTimeout)
	defer cancel()
	opts := api.DebugRouteRecoveryOptions{CompareRollout: compare == "true", CompareSuccess: success == "true", IncludeRuntime: runtime == "true",
		Signal: signal, StartupGroup: startupGroup, WindowMinutes: minutes}
	out, err := reader.ReadDebugRouteRecovery(ctx, acct.ID, target.app.ID, target.scope, route, target.until, opts)
	if s.checkDebugRouteRead(w, target, out.ProjectID, "read route recovery evidence", err) {
		writeJSON(w, http.StatusOK, out)
	}
}

func (s *server) debugRouteDiscoveryHandler(w http.ResponseWriter, r *http.Request, acct state.Account) {
	target, ok := s.debugRouteReadTarget(w, r, acct, api.AppHealthMetricsWindow)
	if !ok {
		return
	}
	q := r.URL.Query()
	signal := q.Get("signal")
	if signal != "" && signal != "errors" && signal != "latency" {
		api.WriteProblem(w, api.ErrValidation("signal must be errors or latency"))
		return
	}
	var route *api.DebugRouteSelector
	if q.Has("method") || q.Has("path") {
		selected := api.DebugRouteSelector{Method: q.Get("method"), Path: q.Get("path")}
		if signal != "latency" || !selected.Valid() {
			api.WriteProblem(w, api.ErrValidation("an exact method and telemetry path require signal=latency"))
			return
		}
		route = &selected
	}
	startupGroup := q.Get("startup_group")
	if q.Has("startup_group") && (signal != "latency" || !api.ValidDebugRouteStartupGroup(startupGroup)) {
		api.WriteProblem(w, api.ErrValidation("startup_group must be warm or cold-start and requires signal=latency"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.MCPIncidentSectionTimeout)
	defer cancel()
	if signal == "latency" {
		var out api.DebugRouteDiscovery
		var err error
		if startupGroup != "" {
			reader, ok := s.store.(state.DebugRouteStartupLatencyDiscoveryReader)
			if !ok {
				api.WriteProblem(w, api.ErrCapacity("read startup-group route discovery evidence"))
				return
			}
			out, err = reader.ReadDebugRouteStartupLatencyDiscovery(ctx, acct.ID, target.app.ID, target.scope, target.until, target.retentionStart, route, startupGroup)
		} else {
			reader, ok := s.store.(state.DebugRouteLatencyDiscoveryReader)
			if !ok {
				api.WriteProblem(w, api.ErrCapacity("read route latency discovery evidence"))
				return
			}
			out, err = reader.ReadDebugRouteLatencyDiscovery(ctx, acct.ID, target.app.ID, target.scope, target.until, target.retentionStart, route)
		}
		if s.checkDebugRouteRead(w, target, out.ProjectID, "read route latency discovery evidence", err) {
			writeJSON(w, http.StatusOK, out)
		}
		return
	}
	reader, ok := s.store.(state.DebugRouteDiscoveryReader)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("read route discovery evidence"))
		return
	}
	out, err := reader.ReadDebugRouteDiscovery(ctx, acct.ID, target.app.ID, target.scope, target.until)
	if s.checkDebugRouteRead(w, target, out.ProjectID, "read route discovery evidence", err) {
		writeJSON(w, http.StatusOK, out)
	}
}

type debugRouteReadTarget struct {
	app            state.App
	scope          string
	until          time.Time
	retentionStart time.Time
}

func (s *server) debugRouteReadTarget(w http.ResponseWriter, r *http.Request, acct state.Account, window time.Duration) (debugRouteReadTarget, bool) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return debugRouteReadTarget{}, false
	}
	limits := api.MustLimitsFor(acct.Plan)
	if !limits.DebugTelemetryEnabled {
		api.WriteProblem(w, api.ErrPlanFeatureGated("debugger", acct.Plan))
		return debugRouteReadTarget{}, false
	}
	q := r.URL.Query()
	until, err := time.Parse(time.RFC3339Nano, q.Get("until"))
	now := time.Now().UTC()
	retention := time.Duration(limits.DebugTelemetryRetentionDays) * 24 * time.Hour
	if err != nil || !until.Equal(until.Truncate(time.Minute)) || until.After(api.DebugRouteRecoveryWindowEnd(now)) {
		api.WriteProblem(w, api.ErrValidation("provide a closed request window within debugger retention"))
		return debugRouteReadTarget{}, false
	}
	if age := now.Sub(until.Add(-window)); age > retention {
		problem := api.ErrValidation("the route window is outside debugger retention").
			WithLimit(int64(retention/time.Second), int64(age/time.Second))
		problem.LimitKind = "debug_route_retention_seconds"
		api.WriteProblem(w, problem)
		return debugRouteReadTarget{}, false
	}
	scope := api.DefaultEnvScope
	if environment := q.Get("environment"); environment != "" {
		if !api.ValidProjectEnvironmentSlug(environment) || app.ProjectID == "" {
			api.WriteProblem(w, api.ErrValidation("environment must name an environment in this app's project"))
			return debugRouteReadTarget{}, false
		}
		scope = environment
	}
	return debugRouteReadTarget{app: app, scope: scope, until: until.UTC(), retentionStart: now.Add(-retention)}, true
}

func (s *server) checkDebugRouteRead(w http.ResponseWriter, target debugRouteReadTarget, projectID, action string, err error) bool {
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "app or environment not found")
		return false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity(action))
		return false
	}
	if target.scope != api.DefaultEnvScope && projectID != target.app.ProjectID {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Environment changed", "Inspect the environment again"))
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	return true
}
