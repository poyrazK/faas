package apidserver

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/databaseswitch"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

type switchHealthRoutes struct {
	state.Store // teststorecheck:allow exposes the optional release migration database reader used by the switch worker
	app         state.App
	live        []state.Deployment
	database    string
}

func (s *switchHealthRoutes) AppByID(context.Context, string) (state.App, error) {
	return s.app, nil
}

func (s *switchHealthRoutes) LiveDeployments(context.Context, string) ([]state.Deployment, error) {
	return s.live, nil
}

func (s *switchHealthRoutes) ReleaseMigrationDatabases(context.Context, string, string) ([]state.ReleaseDatabase, error) {
	return []state.ReleaseDatabase{{ID: s.database}}, nil
}

type switchHealthNotify struct{ Notifier }

func (switchHealthNotify) Notify(context.Context, string, string) error { return nil }

func TestDatabaseSwitchHealthChecksServingRevision(t *testing.T) {
	oldDelay := routeProbeChallengeDelay
	routeProbeChallengeDelay = 0
	t.Cleanup(func() { routeProbeChallengeDelay = oldDelay })
	sw := state.DatabaseSwitch{AccountID: uuid.NewString(), AppID: uuid.NewString(), Scope: api.DefaultEnvScope, TargetDeploymentID: uuid.NewString(), TargetDatabaseID: uuid.NewString()}
	app := state.App{ID: sw.AppID, AccountID: sw.AccountID, Type: state.AppTypeApp, Slug: "restored", Visibility: api.AppVisibilityPublic}
	d := state.Deployment{ID: sw.TargetDeploymentID, AppID: app.ID, Scope: sw.Scope, TrafficPercent: 100, Status: state.DeployLive}
	for _, tc := range []struct {
		name  string
		want  databaseswitch.HealthResult
		paths []string
	}{
		{"default", databaseswitch.HealthPassed, []string{"/"}},
		{"all paths", databaseswitch.HealthPassed, []string{"/live", "/ready"}},
		{"second path fails", databaseswitch.HealthHTTPError, []string{"/live", "/ready"}},
		{"redirect", databaseswitch.HealthHTTPError, []string{"/live"}},
		{"no attribution", databaseswitch.HealthUnavailable, []string{"/live"}},
		{"gateway error", databaseswitch.HealthUnavailable, []string{"/live"}},
		{"old gateway", databaseswitch.HealthWrongRevision, []string{"/live"}},
		{"release changes during request", databaseswitch.HealthSuperseded, []string{"/live"}},
		{"database changes during request", databaseswitch.HealthDatabaseChanged, []string{"/live"}},
		{"database already changed", databaseswitch.HealthDatabaseChanged, nil},
		{"split traffic", databaseswitch.HealthSuperseded, nil},
		{"invalid paths", databaseswitch.HealthUnavailable, nil},
		{"private", databaseswitch.HealthSkipped, nil},
		{"nonproduction", databaseswitch.HealthSkipped, nil},
		{"worker", databaseswitch.HealthSkipped, nil},
		{"function without paths", databaseswitch.HealthSkipped, nil},
		{"grpc", databaseswitch.HealthSkipped, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := sw
			store := &switchHealthRoutes{app: app, database: sw.TargetDatabaseID, live: []state.Deployment{d}}
			store.app.Manifest.ReleaseProbePaths = []string{"/live", "/ready"}
			switch tc.name {
			case "default":
				store.app.Manifest.ReleaseProbePaths = nil
			case "database already changed":
				store.database = uuid.NewString()
			case "split traffic":
				store.live[0].TrafficPercent = 90
			case "invalid paths":
				store.app.Manifest.ReleaseProbePaths = []string{"bad-url"}
			case "private":
				store.app.Visibility = api.AppVisibilityInternal
			case "nonproduction":
				req.Scope = "staging"
			case "worker":
				store.app.Manifest.ExecutionMode = api.ExecutionModeWorker
			case "function without paths":
				store.app.Type = state.AppTypeFunction
				store.app.Manifest.ReleaseProbePaths = nil
			case "grpc":
				store.app.AppProtocol = api.AppProtocolGRPC
			}
			s := server{store: store, notif: switchHealthNotify{}}
			var calls []string
			s.servingPromotionProbe = func(ctx context.Context, slug, token, path string) (routeprobe.ServingResult, error) {
				if slug != app.Slug || token == "" {
					t.Fatalf("missing gateway challenge for app %s", slug)
				}
				if tc.name == "all paths" && len(calls) == 0 {
					deadline, ok := ctx.Deadline()
					if !ok || time.Until(deadline) <= api.RouteHealthProbeRequestTimeout+2*time.Second {
						t.Fatal("two paths received only a single probe budget")
					}
				}
				calls = append(calls, path)
				r := routeprobe.ServingResult{DeploymentID: d.ID, HTTPStatus: 204}
				switch tc.name {
				case "database changes during request":
					store.database = uuid.NewString()
				case "second path fails":
					if path == "/ready" {
						r.HTTPStatus = 503
					}
				case "redirect":
					r.HTTPStatus = 302
				case "no attribution":
					r.DeploymentID = ""
				case "gateway error":
					return r, errors.New("gateway unavailable")
				case "old gateway":
					r.DeploymentID = uuid.NewString()
				case "release changes during request":
					store.live[0].ID = uuid.NewString()
				}
				return r, nil
			}
			report := s.databaseSwitchHealth(t.Context(), req)
			if tc.name == "split traffic" {
				// The routing check refuses to send a GET. Keep the reason
				// in diagnostics without inventing an HTTP response.
				if len(report.Probes) != 1 || report.Probes[0].Status != api.PromotionServingSuperseded || report.Probes[0].HTTPStatus != 0 {
					t.Fatalf("unexpected traffic evidence: %+v", report)
				}
			} else if len(report.Probes) != len(tc.paths) {
				t.Fatalf("probe history: %+v", report)
			}
			if tc.name == "second path fails" {
				last := report.Probes[1]
				if last.HTTPStatus != 503 || last.Path != "/ready" || last.ObservedDeploymentID != d.ID || last.CheckedAt.IsZero() || last.DurationMS < 0 {
					t.Fatalf("probe: %+v", last)
				}
			}
			if got := report.Result; got != tc.want || !slices.Equal(calls, tc.paths) {
				t.Fatalf("result %v, paths %v, want %v %v", got, calls, tc.want, tc.paths)
			}
		})
	}
}
