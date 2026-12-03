//go:build !no_pg

package scenarioacceptance_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReleaseEventOutputAssertions(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	const data = `{"invoice_id":"invoice-42","recorded":true}`
	for _, tt := range []struct {
		name, code string
		count      int
	}{
		{"retry_deduplicated", "", 1},
		{"retry_published_twice", "expected_event_duplicated", 2},
		{"missing", "expected_event_missing", 0},
		{"wrong_invoice", "expected_event_data_mismatch", 1},
		{"unattributed", "event_evidence_incomplete", 0},
		{"different_fixture", "expected_event_missing", 0},
		{"oversized", "event_evidence_incomplete", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			policy := api.ReleaseEventHandlerCheckPolicy{TimeoutSeconds: 60, Fixtures: []api.ReleaseEventHandlerFixture{{
				Name: "invoice-paid", Source: "billing.us", Type: "invoice.paid", Data: `{"invoice_id":"invoice-42"}`, RequireAck: true,
				ExpectEvent: &api.ReleaseEventHandlerExpectedEvent{Source: "ledger", Type: "invoice.recorded", Data: `{"invoice_id":"invoice-42"}`},
			}}}
			if tt.name == "different_fixture" {
				policy.Fixtures = append(policy.Fixtures, api.ReleaseEventHandlerFixture{
					Name: "another-invoice", Source: "billing.us", Type: "invoice.paid", Data: `{"invoice_id":"invoice-43"}`,
				})
			}
			account, candidate, sandbox := stageOutputAssertionRelease(t, store, policy)
			run := strings.ReplaceAll(candidate.ID, "-", "")
			_, err := store.StartReleaseEventHandlerCheck(ctx, account.ID, candidate.ID, sandbox.ID)
			mustOutputAssertion(t, err)
			var deployment string
			mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT sandbox_deployment_id::text FROM release_event_handler_checks WHERE deployment_id=$1`, candidate.ID).Scan(&deployment))
			// Publish the ready row that a successful Firecracker prime produces.
			mustOutputAssertion(t, store.MarkDeploymentLive(ctx, deployment))
			mustOutputAssertion(t, store.SampleReleaseEventHandlerCheck(ctx, candidate.ID))
			claim := func(name string) state.Invocation {
				t.Helper()
				var id string
				mustOutputAssertion(t, pool.QueryRow(ctx, `SELECT invocation_id::text FROM release_event_handler_check_fixtures
					WHERE deployment_id=$1 AND name=$2`, candidate.ID, name).Scan(&id))
				inv, err := store.ClaimInvocation(ctx, id, "output-assertion", 45)
				mustOutputAssertion(t, err)
				return inv
			}
			inv := claim("invoice-paid")
			handler := gateway.WithRehearsalPlatformAPI(http.NotFoundHandler(), func(context.Context, string) (string, error) {
				return sandbox.ID, nil
			}, store)
			publish := func(id, fixture, payload string, want int) {
				t.Helper()
				body, err := json.Marshal(api.PublishEventRequest{ID: id, Source: "ledger", Type: "invoice.recorded", Data: json.RawMessage(payload)})
				mustOutputAssertion(t, err)
				r := httptest.NewRequest(http.MethodPost, "http://"+api.ScenarioPlatformAPIHost+"/v1/events:publish", strings.NewReader(string(body)))
				if fixture != "" {
					r.Header.Set(api.ReleaseEventHandlerFixtureInvocationHeader, fixture)
				}
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				if w.Code != want {
					t.Fatalf("publish %s = %d %s, want %d", id, w.Code, w.Body, want)
				}
			}
			publish("unknown-fixture", uuid.NewString(), data, http.StatusConflict)
			var other state.Invocation
			switch tt.name {
			case "retry_deduplicated", "retry_published_twice":
				publish("recorded-first", inv.ID, data, http.StatusAccepted)
				mustOutputAssertion(t, store.FailInvocation(ctx, inv.ID, "guest returned 500", time.Millisecond, 3, state.WithInvocationClaim(inv)))
				mustOutputAssertion(t, store.SampleReleaseEventHandlerCheck(ctx, candidate.ID))
				time.Sleep(time.Millisecond)
				inv = claim("invoice-paid")
				id := "recorded-first"
				if tt.name == "retry_published_twice" {
					id = "recorded-retry"
				}
				publish(id, inv.ID, data, http.StatusAccepted)
			case "wrong_invoice":
				publish("recorded-wrong", inv.ID, `{"invoice_id":"invoice-999"}`, http.StatusAccepted)
			case "unattributed":
				publish("recorded-unattributed", "", data, http.StatusAccepted)
			case "different_fixture":
				other = claim("another-invoice")
				publish("recorded-other", other.ID, data, http.StatusAccepted)
			case "oversized":
				publish("recorded-oversized", inv.ID, `{"invoice_id":"invoice-42","padding":"`+
					strings.Repeat("a", api.MaxScenarioCapturedEventDataBytes)+`"}`, http.StatusAccepted)
			}
			token, err := store.OfferEventAcknowledgment(ctx, inv, 3, time.Second)
			mustOutputAssertion(t, err)
			_, err = store.AcceptEventAcknowledgment(ctx, inv, token)
			mustOutputAssertion(t, err)
			mustOutputAssertion(t, store.SampleReleaseEventHandlerCheck(ctx, candidate.ID))
			report, err := store.ReadReleaseEventHandlerCheck(ctx, candidate.ID)
			mustOutputAssertion(t, err)
			if report.Status != "running" || report.Fixtures[0].Status != "awaiting_acknowledgment" ||
				report.Fixtures[0].EventAssertion.Status != "pending" {
				t.Fatalf("report before acknowledgment = %+v", report)
			}
			_, err = store.ReleaseEventHandlerFixtureAcknowledgment(ctx, sandbox.ID, run, sandbox.Slug, inv.ID, token, "complete", nil)
			mustOutputAssertion(t, err)
			if other.ID != "" {
				mustOutputAssertion(t, store.SampleReleaseEventHandlerCheck(ctx, candidate.ID))
				report, err = store.ReadReleaseEventHandlerCheck(ctx, candidate.ID)
				mustOutputAssertion(t, err)
				out := report.Fixtures[0]
				if report.Status != "running" || out.Status != "pending" || !out.Acknowledged || out.EventAssertion.Status != "pending" {
					t.Fatalf("report while the other fixture runs = %+v", report)
				}
				mustOutputAssertion(t, store.CompleteInvocationClaim(ctx, other.ID, state.InvocationClaim{Attempt: other.Attempts}, nil))
			}
			// A sampler using the old report format cannot certify this candidate.
			_, err = pool.Exec(ctx, `UPDATE release_event_handler_checks SET status='passed', finished_at=clock_timestamp(), next_check_at=NULL,
				results='[{"name":"invoice-paid","status":"passed","acknowledged":true}]' WHERE deployment_id=$1`, candidate.ID)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.ConstraintName != "release_event_handler_output_assertions_required" {
				t.Fatalf("older sampler result = %v", err)
			}
			mustOutputAssertion(t, store.SampleReleaseEventHandlerCheck(ctx, candidate.ID))
			report, err = store.ReadReleaseEventHandlerCheck(ctx, candidate.ID)
			mustOutputAssertion(t, err)
			fixture := report.Fixtures[0]
			want := "passed"
			if tt.code != "" {
				want = "failed"
			}
			if report.Status != want || report.Code != tt.code || fixture.Code != tt.code || !fixture.Acknowledged ||
				fixture.EventAssertion == nil || fixture.EventAssertion.AcceptedCount != tt.count || fixture.EventAssertion.Status != want {
				t.Fatalf("report = %+v, fixture = %+v, evidence = %+v", report, fixture, fixture.EventAssertion)
			}
			publish("recorded-too-late", "", data, http.StatusConflict)
			_, err = store.UpdateDeploymentTraffic(ctx, candidate.ID, 100, "")
			if (want == "passed" && err != nil) || (want == "failed" && !errors.Is(err, state.ErrReleaseEventHandlerCheckRequired)) {
				t.Fatalf("promotion after %s = %v", want, err)
			}
		})
	}
}

func stageOutputAssertionRelease(t *testing.T, store *state.PgStore, policy api.ReleaseEventHandlerCheckPolicy) (state.Account, state.Deployment, state.App) {
	t.Helper()
	ctx := t.Context()
	tag := uuid.NewString()[:8]
	account, err := store.CreateAccount(ctx, tag+"@fixture.example.test", api.PlanPro)
	mustOutputAssertion(t, err)
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "invoice-" + tag, Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 2})
	mustOutputAssertion(t, err)
	config := &state.DeploymentEventSubscriptionConfig{
		MaxApp: 10, MaxAccount: 20, Subscriptions: []api.EventSubscriptionSpec{}, EventHandlerCheck: &policy,
	}
	candidate, err := store.CreateDeployment(state.ContextWithDeploymentEventSubscriptionConfig(ctx, config), state.Deployment{
		AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + uuid.NewString(), Status: state.DeployPending,
		TrafficPercentExplicit: true,
	})
	mustOutputAssertion(t, err)
	mustOutputAssertion(t, store.SetDeploymentRootfs(ctx, candidate.ID, "/rootfs/"+candidate.ID, "apps/"+app.Slug+"/"+candidate.ID+".ext4", 4096))
	mustOutputAssertion(t, store.MarkDeploymentLive(ctx, candidate.ID))
	expiry := time.Now().Add(time.Hour)
	sandbox, err := store.CreateAppIfUnderQuota(ctx, state.App{AccountID: account.ID, Slug: "dev-invoice-" + tag,
		Type: state.AppTypeApp, AppProtocol: app.AppProtocol, RAMMB: 512, MaxConcurrency: 2,
		PreviewOfSlug: app.Slug, PreviewPrState: state.PreviewPrStateOpen, PreviewExpiresAt: &expiry,
		PublicAuthMode: state.AppPublicAuthModeInternalOnly,
	}, api.MustLimitsFor(account.Plan))
	mustOutputAssertion(t, err)
	mustOutputAssertion(t, store.RegisterScenarioTestMembers(ctx, account.ID, strings.ReplaceAll(candidate.ID, "-", ""), []state.ScenarioTestMember{{
		Workload: "event-handler", AppID: sandbox.ID, NetworkMode: state.ScenarioNetworkContained, WebhookMode: state.ScenarioWebhookCaptureMode,
	}}))
	return account, candidate, sandbox
}

func mustOutputAssertion(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
