//go:build !no_pg

package state_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261229180000
func TestReleaseNotesDelivery(t *testing.T) {
	pg, ctx, _ := pgWithPool(t)
	for name, s := range map[string]contractTestStore{"mem": state.NewMemStore(), "pg": pg} {
		t.Run(name, func(t *testing.T) {
			account, err := s.CreateAccount(ctx, "delivery-"+uuid.NewString()+"@example.com", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			app, err := s.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "delivery-" + uuid.NewString()[:8], Type: state.AppTypeApp,
				RAMMB: 128, MaxConcurrency: 1, IdleTimeoutS: 60})
			if err != nil {
				t.Fatal(err)
			}
			release := func(digest string, live bool) string {
				d, err := s.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: digest,
					Status: state.DeployPending, Scope: "default"})
				if err != nil {
					t.Fatal(err)
				}
				if live {
					if err := s.MarkDeploymentLive(ctx, d.ID); err != nil {
						t.Fatal(err)
					}
				}
				return d.ID
			}
			hook := func(events ...string) string {
				h, err := s.CreateAppWebhook(ctx, state.AppWebhook{AppID: app.ID, AccountID: account.ID, TargetURL: "https://hooks.example.com/" + uuid.NewString(),
					SecretSealed: []byte("sealed"), EventFilter: events, Enabled: true, RetryPolicy: state.AppWebhookRetryDefault, DeliveryFormat: state.AppWebhookDeliveryFormatJSON})
				if err != nil {
					t.Fatal(err)
				}
				return h.ID
			}
			release("sha256:a", true)
			if _, err := s.ReleaseNotesDelivery(ctx, app.ID); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("before it is on: %v", err)
			}
			hook() // An all-events webhook must not start to get a new, larger event.
			named := hook(string(state.AppWebhookEventReleaseNotesReady))
			if n, err := s.CountReleaseNotesWebhooks(ctx, app.ID); err != nil || n != 1 {
				t.Fatalf("webhooks = %d, %v", n, err)
			}
			channel := uuid.NewString()
			on := time.Now().UTC()
			first, err := s.SetReleaseNotesDelivery(ctx, state.ReleaseNotesDelivery{AppID: app.ID, AccountID: account.ID, UpdatedBy: "a"}, on)
			if err != nil {
				t.Fatal(err)
			}
			changed, err := s.SetReleaseNotesDelivery(ctx, state.ReleaseNotesDelivery{AppID: app.ID, AccountID: account.ID, UpdatedBy: "b", ChannelIDs: []string{channel}}, on.Add(time.Hour))
			if err != nil || !changed.EnabledAt.Equal(first.EnabledAt) || len(changed.ChannelIDs) != 1 || changed.UpdatedBy != "b" {
				t.Fatalf("new channels = %+v, %v; want the first enabled_at %s", changed, err, first.EnabledAt)
			}
			replaced, live := release("sha256:b", true), release("sha256:c", true)
			release("sha256:d", false)
			// The Postgres test database is shared, so look only at this app.
			claim := func(now time.Time) map[string]state.ReleaseNotesSend {
				t.Helper()
				if _, err := s.RecordReleaseNotesSends(ctx, now, now.Add(-time.Hour), 1000); err != nil {
					t.Fatal(err)
				}
				sends, err := s.ClaimReleaseNotesSends(ctx, now, now.Add(time.Minute), 1000)
				if err != nil {
					t.Fatal(err)
				}
				out := map[string]state.ReleaseNotesSend{}
				for _, send := range sends {
					if send.AppID == app.ID {
						out[send.DeploymentID] = send
					}
				}
				return out
			}
			now := time.Now().UTC().Add(time.Second)
			sends := claim(now)
			if len(sends) != 2 || sends[replaced].Attempts != 1 || sends[live].Attempts != 1 {
				t.Fatalf("claimed %+v; want the two releases that took over since it is on", sends)
			}
			if again := claim(now); len(again) != 0 {
				t.Fatalf("claimed twice: %+v", again)
			}
			if err := s.RetryReleaseNotesSend(ctx, sends[live], now.Add(2*time.Minute)); err != nil {
				t.Fatal(err)
			}
			if err := s.SkipReleaseNotesSend(ctx, sends[replaced], now); err != nil {
				t.Fatal(err)
			}
			second := claim(now.Add(3 * time.Minute))
			if len(second) != 1 || second[live].Attempts != 2 {
				t.Fatalf("after a retry: %+v", second)
			}
			notice, payload := json.RawMessage(`{"event":"release_notes"}`), json.RawMessage(`{"app":"x"}`)
			if err := s.FinishReleaseNotesSend(ctx, sends[live], notice, payload, now); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("a worker whose claim ended: %v", err)
			}
			if err := s.FinishReleaseNotesSend(ctx, second[live], notice, payload, now); err != nil {
				t.Fatal(err)
			}
			if err := s.FinishReleaseNotesSend(ctx, second[live], notice, payload, now); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("sent twice: %v", err)
			}
			last, err := s.LatestReleaseNotesSend(ctx, app.ID)
			if err != nil || last.DeploymentID != live || last.State != state.ReleaseNotesSendSent || last.FinishedAt == nil || last.ChannelState != state.ReleaseApprovalEventPending {
				t.Fatalf("last = %+v, %v", last, err)
			}
			got, _, err := s.ListAppWebhookDeliveries(ctx, app.ID, named, 10, "")
			if err != nil || len(got) != 1 || got[0].Event != state.AppWebhookEventReleaseNotesReady {
				t.Fatalf("webhook deliveries = %+v, %v", got, err)
			}

			// A canary and a manual split are announced when they take over, also
			// when delivery was turned on after their first traffic.
			staged := func(d state.Deployment) string {
				d.AppID, d.Kind, d.Status, d.Scope = app.ID, state.DeploymentKindImage, state.DeployPending, "default"
				d, err := s.CreateDeployment(ctx, d)
				if err != nil {
					t.Fatal(err)
				}
				if err := s.MarkDeploymentLive(ctx, d.ID); err != nil {
					t.Fatal(err)
				}
				return d.ID
			}
			again := func() time.Time {
				if err := s.DeleteReleaseNotesDelivery(ctx, app.ID); err != nil {
					t.Fatal(err)
				}
				// The clock of a local Postgres and this one may differ a little.
				time.Sleep(20 * time.Millisecond)
				at := time.Now().UTC()
				if _, err := s.SetReleaseNotesDelivery(ctx, state.ReleaseNotesDelivery{AppID: app.ID, AccountID: account.ID, UpdatedBy: "a"}, at); err != nil {
					t.Fatal(err)
				}
				time.Sleep(20 * time.Millisecond)
				return at
			}
			split := staged(state.Deployment{ImageDigest: "sha256:s", TrafficPercent: 10, TrafficPercentExplicit: true})
			if early := claim(time.Now().UTC().Add(time.Second)); len(early) != 0 {
				t.Fatalf("announced at 10%%: %+v", early)
			}
			again()
			if _, err := s.UpdateDeploymentTraffic(ctx, split, 100); err != nil {
				t.Fatal(err)
			}
			if done := claim(time.Now().UTC().Add(time.Second)); len(done) != 1 || done[split].Attempts != 1 {
				t.Fatalf("a split that reached 100%% = %+v", done)
			}
			if err := s.SkipReleaseNotesSend(ctx, state.ReleaseNotesSend{DeploymentID: split, Attempts: 1}, time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
			canary := staged(state.Deployment{ImageDigest: "sha256:r", TrafficPercent: 10, CanaryPreset: "custom", CanaryTotalSteps: 2, CanaryStages: json.RawMessage(`[10,100]`)})
			again()
			if early := claim(time.Now().UTC().Add(time.Second)); len(early) != 0 {
				t.Fatalf("announced a canary on its way: %+v", early)
			}
			if _, _, err := s.(state.CanaryAdvancer).AdvanceCanary(ctx, canary, state.CanaryAdvanceParams{ExpectedStep: 0, TrafficPercent: 100,
				Audit: state.DeploymentAudit{Kind: state.DeployTrafficChanged, Actor: "test:canary"}}); err != nil {
				t.Fatal(err)
			}
			if done := claim(time.Now().UTC().Add(time.Second)); len(done) != 1 || done[canary].Attempts != 1 {
				t.Fatalf("a completed canary = %+v", done)
			}
			if err := s.SkipReleaseNotesSend(ctx, state.ReleaseNotesSend{DeploymentID: canary, Attempts: 1}, time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
			if err := s.DeleteReleaseNotesDelivery(ctx, app.ID); err != nil {
				t.Fatal(err)
			}
			unannounced := release("sha256:e", true)
			if off := claim(now.Add(5 * time.Minute)); len(off) != 0 {
				t.Fatalf("claimed while off: %+v", off)
			}
			on = time.Now().UTC()
			if _, err := s.SetReleaseNotesDelivery(ctx, state.ReleaseNotesDelivery{AppID: app.ID, AccountID: account.ID, UpdatedBy: "a"}, on); err != nil {
				t.Fatal(err)
			}
			time.Sleep(20 * time.Millisecond)
			newest := release("sha256:f", true)
			if _, err := s.PrepareDeploymentRollback(ctx, app.ID, unannounced); err != nil {
				t.Fatal(err)
			}
			if err := s.MarkDeploymentLive(ctx, unannounced); err != nil {
				t.Fatal(err)
			}
			if back := claim(time.Now().UTC().Add(time.Second)); len(back) != 1 || back[newest].Attempts != 1 {
				t.Fatalf("after a rollback = %+v; want only the release that was new", back)
			}
			if err := s.DeleteReleaseNotesDelivery(ctx, app.ID); err != nil {
				t.Fatal(err)
			}
			if err := s.DeleteReleaseNotesDelivery(ctx, app.ID); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("turned off twice: %v", err)
			}
		})
	}
}
