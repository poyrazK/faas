package alerts_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"filippo.io/age"

	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/alerts"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
	"github.com/onebox-faas/faas/pkg/webhookout"
)

func runAnomalyRegressionTick(t *testing.T, options alerts.EvaluatorOptions, now, scheduled time.Time, count float64) {
	t.Helper()
	options.Now = func() time.Time { return now }
	options.PromQL = &anomalyProm{currentSamples: count, pastSamples: 100, trafficDays: 7}
	options.Log = discardLog()
	if _, err := alerts.NewEvaluator(options).RunOnceAt(t.Context(), scheduled); err != nil {
		t.Fatal(err)
	}
}

func bindAnomalyRegressionPagerDuty(t *testing.T, store *state.MemStore, rule state.AlertRule, ident *age.X25519Identity) state.NotificationChannel {
	t.Helper()
	sealed, err := secretbox.SealBytes(ident.Recipient(), alertchannels.SealNamespace, []byte("0123456789abcdef0123456789abcdef"), 256)
	if err != nil {
		t.Fatal(err)
	}
	channel, err := store.CreateNotificationChannel(t.Context(), state.NotificationChannel{
		AccountID: rule.AccountID, Kind: alertchannels.KindPagerDuty, Name: "audit-oncall", TargetSealed: sealed, PagerDutyRegion: "us",
	}, api.MaxNotificationChannelsPerAccount)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetAlertRuleChannels(t.Context(), rule.ID, []string{channel.ID}); err != nil {
		t.Fatal(err)
	}
	return channel
}

func TestAnomalyPagerDutyRecoveryUsesAcceptedBindings(t *testing.T) {
	store := state.NewMemStore()
	rule, identity, _ := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
	first := bindAnomalyRegressionPagerDuty(t, store, rule, identity)
	var events []string
	options := alerts.EvaluatorOptions{
		Store: store, Identity: func() *age.X25519Identity { return identity },
		Dispatcher: &recordingDispatcher{result: webhookout.Result{StatusCode: 200}},
		Channels: handoffChannelFunc(func(_ context.Context, _ alertchannels.Target, event alertchannels.Message) error {
			events = append(events, event.Event)
			if event.Event == alertchannels.EventResolve {
				return errors.New("PagerDuty temporarily unavailable")
			}
			return nil
		}),
	}
	start := rule.UpdatedAt.Add(time.Minute)
	runAnomalyRegressionTick(t, options, start, start, 400)
	late := first
	late.ID, late.Name = "", "late binding"
	late, err := store.CreateNotificationChannel(t.Context(), late, api.MaxNotificationChannelsPerAccount)
	if err != nil {
		t.Fatal(err)
	}
	rule = updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{ChannelIDs: new([]string{first.ID, late.ID})})
	healthy := start.Add(time.Minute)
	runAnomalyRegressionTick(t, options, healthy, healthy, 100)
	if !slices.Equal(events, []string{alertchannels.EventFire, alertchannels.EventResolve}) {
		t.Fatalf("PagerDuty events = %v, want one fire and one resolve", events)
	}
	rows, err := store.DueAlertChannelResolveRetries(t.Context(), healthy.Add(time.Hour), 10)
	if err != nil || len(rows) != 1 || rows[0].ChannelID != first.ID {
		t.Fatalf("expected recovery only for the original recipient, got %+v, %v", rows, err)
	}
	updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{Comparison: new(state.AlertGt)})
	var open *state.PagerDutyOpenIncidentsError
	if _, err := store.UpdateNotificationChannel(t.Context(), rule.AccountID, first.ID, state.UpdateNotificationChannelParams{
		TargetSealed: []byte("new key"),
	}); !errors.As(err, &open) {
		t.Fatalf("key rotation with a queued recovery returned %v", err)
	}
	if err := store.DeleteNotificationChannel(t.Context(), rule.AccountID, first.ID); !errors.As(err, &open) {
		t.Fatalf("channel deletion with a queued recovery returned %v", err)
	}
}

func TestAnomalyQueuedWebhookRecoverySurvivesRuleDeletion(t *testing.T) {
	store := state.NewMemStore()
	rule, identity, _ := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
	updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{NotifyResolved: new(true)})
	var recovered int
	dispatch := handoffDispatchFunc(func(_ context.Context, _ webhookout.Target, event webhookout.Event) webhookout.Result {
		if event.Payload["event"] == "alert.resolved" {
			recovered++
			if recovered == 1 {
				return webhookout.Result{StatusCode: 503, Err: errors.New("receiver temporarily unavailable")}
			}
		}
		return webhookout.Result{StatusCode: 200}
	})
	options := alerts.EvaluatorOptions{Store: store, Identity: func() *age.X25519Identity { return identity }, Dispatcher: dispatch}
	start := rule.UpdatedAt.Add(time.Minute)
	runAnomalyRegressionTick(t, options, start, start, 400)
	healthy := start.Add(time.Minute)
	runAnomalyRegressionTick(t, options, healthy, healthy, 100)
	if recovered != 1 {
		t.Fatalf("first recovery attempts = %d, want 1", recovered)
	}
	if err := store.DeleteAlertRule(t.Context(), rule.ID); err != nil {
		t.Fatal(err)
	}
	retryAt := healthy.Add(10 * time.Minute)
	runAnomalyRegressionTick(t, options, retryAt, retryAt, 100)
	if recovered != 2 {
		t.Fatalf("recovery attempts after deletion = %d, want 2", recovered)
	}
}

type backloggedAnomalyStore struct {
	MemStore *state.MemStore
}

func (s backloggedAnomalyStore) ListEnabledAlertRules(ctx context.Context) ([]state.AlertRule, error) {
	time.Sleep(3 * time.Minute)
	return s.MemStore.ListEnabledAlertRules(ctx)
}

func TestAnomalyFireLeaseStartsAfterTickBacklog(t *testing.T) {
	for _, test := range []struct {
		name     string
		deferred bool
	}{
		{name: "new fire"},
		{name: "deferred fire", deferred: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				store := state.NewMemStore()
				rule, identity, _ := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
				if test.deferred {
					firedAt := time.Now()
					if wrote, err := store.RecordAlertAnomalyEvaluation(t.Context(), rule, firedAt, api.AlertAnomalyEvaluation{}); err != nil || !wrote {
						t.Fatalf("record breach: wrote=%t err=%v", wrote, err)
					}
					claim := state.WithAlertFireEvaluation(t.Context(), rule, true, time.Time{})
					if _, won, _, err := store.ClaimAlertFire(claim, rule.ID, "pending-breach", []byte(`{"event":"alert.fired"}`), 400, firedAt); err != nil || !won {
						t.Fatalf("queue breach: won=%t err=%v", won, err)
					}
				}
				var sent int
				dispatch := handoffDispatchFunc(func(ctx context.Context, _ webhookout.Target, _ webhookout.Event) webhookout.Result {
					sent++
					if due, err := store.DueDeferredAlertFires(ctx, time.Now(), 1, true); err != nil || len(due) != 0 {
						t.Errorf("fire available for another worker during transport: due=%+v err=%v", due, err)
					}
					return webhookout.Result{StatusCode: 200}
				})
				evaluator := alerts.NewEvaluator(alerts.EvaluatorOptions{
					Store: statetest.NewMem(backloggedAnomalyStore{MemStore: store}), Identity: func() *age.X25519Identity { return identity }, Dispatcher: dispatch,
					PromQL: &anomalyProm{currentSamples: 400, pastSamples: 100, trafficDays: 7}, Now: time.Now, Log: discardLog(),
				})
				if _, err := evaluator.RunOnce(t.Context()); err != nil || sent != 1 {
					t.Fatalf("fire after tick backlog: sent=%d err=%v", sent, err)
				}
			})
		})
	}
}

func TestAnomalyPauseQueuesWebhookBehindInFlightFire(t *testing.T) {
	for _, name := range []string{"pause", "pause then delete"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				store := state.NewMemStore()
				rule, ident, _ := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
				rule = updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{NotifyResolved: new(true)})
				var mu sync.Mutex
				var accepted []string
				entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
				dispatch := handoffDispatchFunc(func(ctx context.Context, _ webhookout.Target, event webhookout.Event) webhookout.Result {
					kind := event.Payload["event"].(string)
					if kind == "alert.fired" {
						close(entered)
						select {
						case <-release:
						case <-ctx.Done():
							return webhookout.Result{Err: ctx.Err()}
						}
					}
					mu.Lock()
					defer mu.Unlock()
					accepted = append(accepted, kind)
					return webhookout.Result{StatusCode: 200}
				})
				options := alerts.EvaluatorOptions{Store: store, Identity: func() *age.X25519Identity { return ident }, Dispatcher: dispatch}
				start := rule.UpdatedAt.Add(time.Minute)
				go func() {
					defer close(done)
					runAnomalyRegressionTick(t, options, start, start, 400)
				}()
				select {
				case <-entered:
				case <-done:
					t.Fatal("fire never entered transport")
				}
				updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{Enabled: new(false)})
				pause := start.Add(time.Minute)
				runAnomalyRegressionTick(t, options, pause, pause, 400)
				if name == "pause then delete" {
					if err := store.DeleteAlertRule(t.Context(), rule.ID); err != nil {
						t.Error(err)
					}
				}
				mu.Lock()
				before := slices.Clone(accepted)
				mu.Unlock()
				close(release)
				<-done
				next := pause.Add(time.Minute)
				runAnomalyRegressionTick(t, options, next, next, 400)
				if len(before) != 0 {
					t.Errorf("receiver accepted notifications before the fire completed: %v", before)
				}
				open, err := store.AlertRuleEpisodeOpen(t.Context(), rule.ID)
				if err != nil || open {
					t.Fatalf("expected locally closed episode, open=%t err=%v", open, err)
				}
				if !slices.Equal(accepted, []string{"alert.fired", "alert.resolved"}) {
					t.Errorf("paused rule webhook acceptance order: %v", accepted)
				}
			})
		})
	}
}

func TestAnomalyResumeWaitsForInFlightPagerDutyStandDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := state.NewMemStore()
		rule, ident, _ := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
		bindAnomalyRegressionPagerDuty(t, store, rule, ident)
		entered, release, paused := make(chan struct{}), make(chan struct{}), make(chan struct{})
		var mu sync.Mutex
		var firstResolve sync.Once
		var accepted []string
		channels := handoffChannelFunc(func(ctx context.Context, _ alertchannels.Target, event alertchannels.Message) error {
			if event.Event == alertchannels.EventResolve {
				firstResolve.Do(func() { close(entered) })
				select {
				case <-release:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			mu.Lock()
			defer mu.Unlock()
			accepted = append(accepted, event.Event+":"+event.DedupKey)
			return nil
		})
		options := alerts.EvaluatorOptions{
			Store: store, Identity: func() *age.X25519Identity { return ident },
			Dispatcher: &recordingDispatcher{result: webhookout.Result{StatusCode: 200}}, Channels: channels,
		}
		start := rule.UpdatedAt.Add(time.Minute)
		runAnomalyRegressionTick(t, options, start, start, 400)
		updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{Enabled: new(false)})
		pause := start.Add(time.Minute)
		go func() {
			defer close(paused)
			runAnomalyRegressionTick(t, options, pause, pause, 400)
		}()
		select {
		case <-entered:
		case <-paused:
			t.Fatal("pause resolve never entered transport")
		}
		updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{Enabled: new(true)})
		resume := start.Add(2 * time.Minute)
		resumed := make(chan struct{})
		go func() {
			defer close(resumed)
			runAnomalyRegressionTick(t, options, resume, resume, 400)
		}()
		synctest.Wait()
		close(release)
		<-paused
		<-resumed
		next := start.Add(3 * time.Minute)
		runAnomalyRegressionTick(t, options, next, next, 400)
		want := []string{"fire:" + rule.ID, "resolve:" + rule.ID, "fire:" + rule.ID}
		if !slices.Equal(accepted, want) {
			t.Errorf("PagerDuty acceptance order: %v, want %v", accepted, want)
		}
	})
}

func TestAnomalyChannelReleaseToggleStillClosesPagerDuty(t *testing.T) {
	for _, test := range []struct {
		name        string
		fireAllowed bool
		want        []string
	}{
		{name: "resolve an existing fire", fireAllowed: true, want: []string{alertchannels.EventFire, alertchannels.EventResolve}},
		{name: "do not resolve an unsent fire"},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := state.NewMemStore()
			rule, ident, _ := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
			bindAnomalyRegressionPagerDuty(t, store, rule, ident)
			var events []string
			channels := handoffChannelFunc(func(_ context.Context, _ alertchannels.Target, event alertchannels.Message) error {
				events = append(events, event.Event)
				return nil
			})
			start := rule.UpdatedAt.Add(time.Minute)
			for i, allow := range []bool{test.fireAllowed, false, true} {
				now := start.Add(time.Duration(i) * time.Minute)
				count := 100.
				if i == 0 {
					count = 400
				}
				evaluator := alerts.NewEvaluator(alerts.EvaluatorOptions{
					Store: store, Identity: func() *age.X25519Identity { return ident }, Channels: channels,
					Dispatcher: &recordingDispatcher{result: webhookout.Result{StatusCode: 200}},
					PromQL:     &anomalyProm{currentSamples: count, pastSamples: 100, trafficDays: 7},
					Now:        func() time.Time { return now }, Log: discardLog(),
				})
				evaluator.SetRuleRelease(func(context.Context, string) alerts.RuleRelease {
					return func(context.Context, state.AlertRule) (bool, bool) { return true, allow }
				})
				if _, err := evaluator.RunOnce(t.Context()); err != nil {
					t.Fatal(err)
				}
				if i == 1 && !slices.Equal(events, test.want) {
					t.Errorf("channel messages while gated: %v, want %v", events, test.want)
				}
			}
			open, err := store.AlertRuleEpisodeOpen(t.Context(), rule.ID)
			if err != nil || open || !slices.Equal(events, test.want) {
				t.Fatalf("open=%t err=%v channel messages=%v, want %v", open, err, events, test.want)
			}
		})
	}
}

func TestAnomalyWebhookRotationUpdatesQueuedRecovery(t *testing.T) {
	store := state.NewMemStore()
	rule, ident, old := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
	rule = updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{NotifyResolved: new(true)})
	start := rule.UpdatedAt.Add(time.Minute)
	nextSecret := []byte("replacement-signing-key")
	var expectedSecret = old
	var attempts, accepted []string
	dispatch := handoffDispatchFunc(func(_ context.Context, target webhookout.Target, event webhookout.Event) webhookout.Result {
		kind := event.Payload["event"].(string)
		if kind == "alert.resolved" && len(attempts) == 1 {
			attempts = append(attempts, kind+":503")
			return webhookout.Result{StatusCode: 503, Err: errors.New("receiver temporarily unavailable")}
		}
		sample := []byte("fixture")
		want := webhookout.NewSigner(expectedSecret).Sign(1, event.ID, sample)
		if target.Signer == nil || target.Signer.Sign(1, event.ID, sample) != want {
			attempts = append(attempts, kind+":401")
			return webhookout.Result{StatusCode: 401, Err: errors.New("wrong signature")}
		}
		attempts = append(attempts, kind+":200")
		accepted = append(accepted, kind)
		return webhookout.Result{StatusCode: 200}
	})
	options := alerts.EvaluatorOptions{Store: store, Identity: func() *age.X25519Identity { return ident }, Dispatcher: dispatch}
	at := func(i int) time.Time { return start.Add(time.Duration(i) * time.Minute) }
	runAnomalyRegressionTick(t, options, at(0), at(0), 400)
	runAnomalyRegressionTick(t, options, at(1), at(1), 100)
	sealed, err := secretbox.SealBytes(ident.Recipient(), alerts.AlertSecretNamespace, nextSecret, 256)
	if err != nil {
		t.Fatal(err)
	}
	updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{WebhookSecretSealed: &sealed})
	expectedSecret = nextSecret
	runAnomalyRegressionTick(t, options, at(2), at(2), 400)
	runAnomalyRegressionTick(t, options, at(4), at(4), 400)
	open, err := store.AlertRuleEpisodeOpen(t.Context(), rule.ID)
	if err != nil || !open {
		t.Fatalf("expected locally open episode, open=%t err=%v", open, err)
	}
	if !slices.Equal(accepted, []string{"alert.fired", "alert.resolved", "alert.fired"}) {
		t.Errorf("new incident is open locally; attempts=%v accepted=%v", attempts, accepted)
	}
}

func TestAnomalyDuplicateTelemetryWindowCannotConfirmRecovery(t *testing.T) {
	for _, observe := range []bool{false, true} {
		label := "notify"
		if observe {
			label = "observe"
		}
		t.Run(label, func(t *testing.T) {
			store := state.NewMemStore()
			rule, ident, _ := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
			rule = updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{NotifyResolved: new(true), ObserveOnly: new(observe), RecoveryConfirmationChecks: new(2)})
			options := alerts.EvaluatorOptions{
				Store: store, Identity: func() *age.X25519Identity { return ident },
				Dispatcher: &recordingDispatcher{result: webhookout.Result{StatusCode: 200}},
			}
			start := rule.UpdatedAt.Add(time.Minute).Truncate(time.Second)
			health := start.Add(time.Minute)
			runAnomalyRegressionTick(t, options, start, start, 400)
			runAnomalyRegressionTick(t, options, health.Add(time.Second), health, 100)
			runAnomalyRegressionTick(t, options, health.Add(5*time.Second), health.Add(150*time.Millisecond), 100)
			open, err := store.AlertRuleEpisodeOpen(t.Context(), rule.ID)
			if err != nil {
				t.Fatal(err)
			}
			got, err := store.AlertRuleByID(t.Context(), rule.ID)
			if err != nil {
				t.Fatal(err)
			}
			if observe {
				open = len(got.ObservedIncidents) == 1 && got.ObservedIncidents[0].EndedAt == nil
			}
			if !open || got.AnomalyEvaluation.Count != 1 {
				t.Errorf("same scheduled time %s handled twice: open=%t evidence=%s count=%d", health, open, got.AnomalyEvaluation.Reason, got.AnomalyEvaluation.Count)
			}
		})
	}
}

func TestAnomalyObserveCadenceChangePreservesCoverage(t *testing.T) {
	store := state.NewMemStore()
	rule, ident, _ := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
	rule = updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{ObserveOnly: new(true)})
	options := alerts.EvaluatorOptions{
		Store: store, Identity: func() *age.X25519Identity { return ident },
		Dispatcher: &recordingDispatcher{result: webhookout.Result{StatusCode: 200}},
		PromQL:     &anomalyProm{currentSamples: 100, pastSamples: 100, trafficDays: 7}, Log: discardLog(),
	}
	start := rule.UpdatedAt
	for _, tick := range []struct{ offset, cadence time.Duration }{{2, 2}, {4, 2}, {5, 1}} {
		at := start.Add(tick.offset * time.Minute)
		options.Now = func() time.Time { return at }
		ctx := state.WithAlertObservationInterval(t.Context(), tick.cadence*time.Minute)
		if _, err := alerts.NewEvaluator(options).RunOnceAt(ctx, at); err != nil {
			t.Fatal(err)
		}
	}
	rule, err := store.AlertRuleByID(t.Context(), rule.ID)
	if err != nil {
		t.Fatal(err)
	}
	coverage, err := store.AlertObservationCoverage(t.Context(), rule, start.Add(5*time.Minute+time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if coverage.Expected != 3 || coverage.Missed != 0 {
		t.Errorf("delivered all three ticks across cadence change: %+v", coverage)
	}
}

func TestAnomalyDeleteWaitsForActivePagerDutyFire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := state.NewMemStore()
		rule, identity, _ := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
		channel := bindAnomalyRegressionPagerDuty(t, store, rule, identity)
		entered, unblock, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
		var mu sync.Mutex
		var events []string
		start := rule.UpdatedAt.Add(time.Minute)
		options := alerts.EvaluatorOptions{
			Store: store, Identity: func() *age.X25519Identity { return identity },
			Dispatcher: &recordingDispatcher{result: webhookout.Result{StatusCode: 200}},
			Channels: handoffChannelFunc(func(ctx context.Context, _ alertchannels.Target, event alertchannels.Message) error {
				if event.Event == alertchannels.EventFire {
					close(entered)
					select {
					case <-unblock:
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				mu.Lock()
				defer mu.Unlock()
				events = append(events, event.Event+":"+event.DedupKey)
				return nil
			}),
		}
		go func() {
			defer close(done)
			runAnomalyRegressionTick(t, options, start, start, 400)
		}()
		select {
		case <-entered:
		case <-done:
			t.Fatal("fire did not enter transport")
		}
		if err := store.DeleteAlertRule(t.Context(), rule.ID); err != nil {
			t.Fatal(err)
		}
		var outstanding *state.PagerDutyOpenIncidentsError
		if err := store.DeleteNotificationChannel(t.Context(), rule.AccountID, channel.ID); !errors.As(err, &outstanding) {
			t.Fatalf("channel deletion with queued final recovery: %v", err)
		}
		next := start.Add(time.Minute)
		runAnomalyRegressionTick(t, options, next, next, 400)
		close(unblock)
		<-done
		next = next.Add(time.Minute)
		runAnomalyRegressionTick(t, options, next, next, 400)
		if !slices.Equal(events, []string{"fire:" + rule.ID, "resolve:" + rule.ID}) {
			t.Errorf("deleted rule PagerDuty acceptance order: %v", events)
		}
		if err := store.DeleteNotificationChannel(t.Context(), rule.AccountID, channel.ID); err != nil {
			t.Fatalf("channel deletion after final recovery: %v", err)
		}
	})
}

func TestAnomalyDeferredFireHonorsDowngradedPlanCap(t *testing.T) {
	store := state.NewMemStore()
	older, identity, _ := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 100)
	input := older
	input.ID, input.Name, input.Threshold = "", "newer-applied-rule", 3
	input.CreatedAt = older.CreatedAt.Add(time.Second)
	rule, err := store.CreateAlertRule(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	bindAnomalyRegressionPagerDuty(t, store, rule, identity)
	var attempts, delivered []string
	channels := handoffChannelFunc(func(_ context.Context, _ alertchannels.Target, event alertchannels.Message) error {
		attempts = append(attempts, event.Event)
		if len(attempts) == 1 {
			return errors.New("PagerDuty temporarily unavailable")
		}
		delivered = append(delivered, event.Event)
		return nil
	})
	start := rule.UpdatedAt.Add(time.Minute)
	for i, cap := range []int{2, 1} {
		now := start.Add(time.Duration(i) * 2 * time.Minute)
		e := alerts.NewEvaluator(alerts.EvaluatorOptions{
			Store: store, PromQL: &anomalyProm{currentSamples: 400, pastSamples: 100, trafficDays: 7},
			Identity:   func() *age.X25519Identity { return identity },
			Dispatcher: &recordingDispatcher{result: webhookout.Result{StatusCode: 200}}, Channels: channels,
			Now: func() time.Time { return now }, Log: discardLog(),
		})
		e.SetRuleRelease(func(context.Context, string) alerts.RuleRelease {
			return func(context.Context, state.AlertRule) (bool, bool) { return true, true }
		})
		e.SetRuleLimits(func(_ context.Context, rule state.AlertRule) (alerts.RuleLimit, bool) {
			return alerts.RuleLimit{PerApp: cap, PerAccount: cap, Subject: rule.AccountID}, true
		})
		stats, err := e.RunOnce(t.Context())
		if err != nil || i == 1 && stats.SkippedOverPlanLimit != 1 {
			t.Fatalf("iteration %d stats=%+v err=%v", i, stats, err)
		}
	}
	if len(attempts) == 0 {
		t.Fatal("initial fire did not enter transport")
	}
	if slices.Contains(delivered, alertchannels.EventFire) {
		t.Errorf("over-cap rule delivered a PagerDuty fire after downgrade: attempts=%v delivered=%v", attempts, delivered)
	}
}

type cooldownEvaluationHook struct {
	MemStore    *state.MemStore
	afterRecord func()
}

func (s cooldownEvaluationHook) RecordAlertAnomalyEvaluation(ctx context.Context, rule state.AlertRule, at time.Time, evidence api.AlertAnomalyEvaluation) (bool, error) {
	recorded, err := s.MemStore.RecordAlertAnomalyEvaluation(ctx, rule, at, evidence)
	if recorded && evidence.Reason == api.AlertAnomalyNotificationCooldown {
		s.afterRecord()
	}
	return recorded, err
}

func TestAnomalyCooldownWriteCannotReopenPausedEpisode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := state.NewMemStore()
		rule, identity, _ := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
		options := alerts.EvaluatorOptions{
			Store: store, Identity: func() *age.X25519Identity { return identity },
			Dispatcher: &recordingDispatcher{result: webhookout.Result{StatusCode: 200}},
		}
		start := rule.UpdatedAt.Add(time.Minute)
		runAnomalyRegressionTick(t, options, start, start, 400)
		degradedAt := start.Add(time.Minute)
		runAnomalyRegressionTick(t, options, degradedAt, degradedAt, -1)
		before, err := store.AlertRuleByID(t.Context(), rule.ID)
		if err != nil || before.State != state.AlertStateDegraded {
			t.Fatalf("expected degraded episode before recheck: state=%s err=%v", before.State, err)
		}

		entered, unblock, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
		older := options
		older.Store = statetest.NewMem(cooldownEvaluationHook{MemStore: store, afterRecord: func() {
			close(entered)
			<-unblock
		}})
		go func() {
			defer close(done)
			earlier := degradedAt.Add(time.Minute)
			runAnomalyRegressionTick(t, older, earlier, earlier, 400)
		}()
		select {
		case <-entered:
		case <-done:
			t.Fatal("cooldown checkpoint was not written")
		}

		updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{Enabled: new(false)})
		pauseAt := degradedAt.Add(2 * time.Minute)
		runAnomalyRegressionTick(t, options, pauseAt, pauseAt, 400)
		paused, err := store.AlertRuleByID(t.Context(), rule.ID)
		if err != nil || paused.State != state.AlertStateOk || paused.Enabled {
			close(unblock)
			<-done
			t.Fatalf("pause did not close episode: state=%v enabled=%t err=%v", paused.State, paused.Enabled, err)
		}
		close(unblock)
		<-done

		after, err := store.AlertRuleByID(t.Context(), rule.ID)
		history, episodeErr := store.ListAlertEpisodes(t.Context(), rule.AccountID, rule.AppID, start.Add(-time.Second), 10)
		if err != nil || episodeErr != nil || after.State != state.AlertStateOk || len(history) != 1 {
			t.Errorf("stale worker altered a paused rule: state=%s enabled=%t incident count=%d history=%+v errors=%v, %v", after.State, after.Enabled, len(history), history, err, episodeErr)
		}
	})
}

func TestAnomalyThresholdEditSupersedesDeferredFire(t *testing.T) {
	store := state.NewMemStore()
	rule, identity, _ := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
	bindAnomalyRegressionPagerDuty(t, store, rule, identity)
	var accepted []string
	var acceptedThreshold float64
	var rejected bool
	channels := handoffChannelFunc(func(_ context.Context, _ alertchannels.Target, event alertchannels.Message) error {
		if !rejected {
			rejected = true
			return errors.New("PagerDuty temporarily unavailable")
		}
		accepted = append(accepted, event.Event)
		if event.Event == alertchannels.EventFire {
			acceptedThreshold = event.Threshold
		}
		return nil
	})
	options := alerts.EvaluatorOptions{
		Store: store, Identity: func() *age.X25519Identity { return identity }, Channels: channels,
		Dispatcher: &recordingDispatcher{result: webhookout.Result{StatusCode: 200}},
	}
	start := rule.UpdatedAt.Add(time.Minute)
	runAnomalyRegressionTick(t, options, start, start, 400)
	updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{Threshold: new(6.0)})
	next := start.Add(2 * time.Minute)
	runAnomalyRegressionTick(t, options, next, next, 400)
	current, err := store.AlertRuleByID(t.Context(), rule.ID)
	if !rejected || err != nil || current.Threshold != 6 || current.State != state.AlertStateOk {
		t.Fatalf("fixture failed: state=%s threshold=%v rejected=%t err=%v", current.State, current.Threshold, rejected, err)
	}
	if slices.Contains(accepted, alertchannels.EventFire) {
		t.Errorf("old fire delivered with new threshold=%v on healthy edited rule: accepted=%v", acceptedThreshold, accepted)
	}
}

func TestAnomalyWebhookRecoveryRequiresAnAcceptedFire(t *testing.T) {
	store := state.NewMemStore()
	rule, identity, _ := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
	rule = updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{NotifyResolved: new(true)})
	var attempts, accepted []string
	dispatch := handoffDispatchFunc(func(_ context.Context, _ webhookout.Target, event webhookout.Event) webhookout.Result {
		kind := event.Payload["event"].(string)
		attempts = append(attempts, kind)
		if len(attempts) == 1 {
			return webhookout.Result{StatusCode: 503, Attempts: 4, Err: errors.New("retry budget exhausted")}
		}
		accepted = append(accepted, kind)
		return webhookout.Result{StatusCode: 200, Attempts: 1}
	})
	options := alerts.EvaluatorOptions{
		Store: store, Identity: func() *age.X25519Identity { return identity }, Dispatcher: dispatch,
	}
	start := rule.UpdatedAt.Add(time.Minute)
	runAnomalyRegressionTick(t, options, start, start, 400)
	next := start.Add(time.Minute)
	runAnomalyRegressionTick(t, options, next, next, 400)
	recovered := next.Add(time.Minute)
	runAnomalyRegressionTick(t, options, recovered, recovered, 100)
	rows, err := store.ListAlertDeliveriesForRule(t.Context(), rule.ID, 10, false)
	if err != nil || len(rows) != 1 {
		t.Fatalf("expected one fire ledger record: count=%d err=%v", len(rows), err)
	}
	if len(accepted) != 0 || rows[0].Status != state.AlertDeliveryFailed {
		t.Errorf("receiver only saw recovery: attempts=%v accepted=%v fire ledger=%s", attempts, accepted, rows[0].Status)
	}
}

func TestAnomalyPagerDutyReattachmentRequiresNewFire(t *testing.T) {
	store := state.NewMemStore()
	rule, identity, _ := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
	channel := bindAnomalyRegressionPagerDuty(t, store, rule, identity)
	var events []string
	options := alerts.EvaluatorOptions{
		Store: store, Identity: func() *age.X25519Identity { return identity },
		Dispatcher: &recordingDispatcher{result: webhookout.Result{StatusCode: 200}},
		Channels: handoffChannelFunc(func(_ context.Context, _ alertchannels.Target, event alertchannels.Message) error {
			events = append(events, event.Event)
			return nil
		}),
	}
	tick := func(minutes int, count float64) {
		t.Helper()
		at := rule.UpdatedAt.Add(time.Duration(minutes+1) * time.Minute)
		runAnomalyRegressionTick(t, options, at, at, count)
	}
	tick(0, 400)
	updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{ChannelIDs: new([]string{})})
	tick(1, 400)
	sealed, err := secretbox.SealBytes(identity.Recipient(), alertchannels.SealNamespace, []byte("fedcba9876543210fedcba9876543210"), 256)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateNotificationChannel(t.Context(), rule.AccountID, channel.ID, state.UpdateNotificationChannelParams{TargetSealed: sealed}); err != nil {
		t.Fatal(err)
	}
	updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{ChannelIDs: new([]string{channel.ID})})
	tick(2, 100)
	want := []string{alertchannels.EventFire, alertchannels.EventResolve}
	if !slices.Equal(events, want) {
		t.Fatalf("reattaching the rotated channel without a fire delivered %v, want %v", events, want)
	}
	tick(3, 400)
	tick(4, 100)
	want = append(want, want...)
	if !slices.Equal(events, want) {
		t.Fatalf("later fire and recovery delivered %v, want %v", events, want)
	}
}

func TestAnomalyWebhookReattachmentRequiresNewFire(t *testing.T) {
	store := state.NewMemStore()
	rule, identity, _ := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
	rule = updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{NotifyResolved: new(true)})
	var events []string
	dispatch := handoffDispatchFunc(func(_ context.Context, target webhookout.Target, event webhookout.Event) webhookout.Result {
		events = append(events, event.Payload["event"].(string)+" "+target.URL)
		return webhookout.Result{StatusCode: 200}
	})
	options := alerts.EvaluatorOptions{
		Store: store, Identity: func() *age.X25519Identity { return identity }, Dispatcher: dispatch,
	}
	tick := func(minutes int, count float64) {
		t.Helper()
		at := rule.UpdatedAt.Add(time.Duration(minutes+1) * time.Minute)
		runAnomalyRegressionTick(t, options, at, at, count)
	}
	tick(0, 400)
	updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{WebhookURL: new("https://example.com/backup")})
	tick(1, 400) // The first endpoint receives its route stand-down.
	updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{WebhookURL: &rule.WebhookURL})
	tick(2, 100)
	want := []string{"alert.fired " + rule.WebhookURL, "alert.resolved " + rule.WebhookURL}
	if !slices.Equal(events, want) {
		t.Fatalf("reattaching without a new fire delivered %v, want %v", events, want)
	}
	tick(3, 400)
	tick(4, 100)
	want = append(want, want...)
	if !slices.Equal(events, want) {
		t.Fatalf("later fire and recovery delivered %v, want %v", events, want)
	}
}

func TestAnomalyChannelRecoveryDoesNotBlockEvaluation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := state.NewMemStore()
		first, identity, _ := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
		bindAnomalyRegressionPagerDuty(t, store, first, identity)
		channels, err := store.ListAlertRuleChannels(t.Context(), first.ID)
		if err != nil || len(channels) != 1 {
			t.Fatalf("channels=%d err=%v", len(channels), err)
		}
		rules := []state.AlertRule{first}
		for _, name := range []string{"timeout-two", "timeout-three"} {
			input := first
			input.ID, input.Name = "", name
			rule, err := store.CreateAlertRule(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.SetAlertRuleChannels(t.Context(), rule.ID, []string{channels[0].ID}); err != nil {
				t.Fatal(err)
			}
			rules = append(rules, rule)
		}
		for _, rule := range rules {
			if _, err := store.SetAlertRuleState(t.Context(), rule.ID, state.AlertStateFiring, time.Now()); err != nil {
				t.Fatal(err)
			}
			if _, err := store.QueueAlertChannelStandDowns(t.Context(), rule.ID, state.StandDownNotReleased, time.Now()); err != nil {
				t.Fatal(err)
			}
			if _, err := store.SetAlertRuleState(t.Context(), rule.ID, state.AlertStateOk, time.Now()); err != nil {
				t.Fatal(err)
			}
			updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{Enabled: new(false)})
		}
		time.Sleep(time.Nanosecond)
		other, otherID, _ := seedRuleForApp(t, store, "unrelated-alert", state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
		entered := make(chan struct{}, len(rules))
		complete := make(chan struct{})
		e := alerts.NewEvaluator(alerts.EvaluatorOptions{
			Store:      store,
			Identities: func() []*age.X25519Identity { return []*age.X25519Identity{identity, otherID} },
			Dispatcher: &recordingDispatcher{result: webhookout.Result{StatusCode: 200}},
			Channels: handoffChannelFunc(func(ctx context.Context, _ alertchannels.Target, _ alertchannels.Message) error {
				entered <- struct{}{}
				<-ctx.Done()
				return ctx.Err()
			}),
			PromQL: &anomalyProm{currentSamples: 400, pastSamples: 100, trafficDays: 7},
			Now:    time.Now, Log: discardLog(),
		})
		go func() {
			defer close(complete)
			e.RunChannelRecoveries(t.Context())
		}()
		synctest.Wait()
		if len(entered) != len(rules) {
			t.Fatalf("only %d of %d stand-downs entered transport concurrently", len(entered), len(rules))
		}
		time.Sleep(time.Second)
		start := time.Now()
		stats, err := e.RunEvaluationAt(t.Context(), start)
		if err != nil || stats.Fired != 1 || time.Since(start) != 0 {
			t.Fatalf("slow stand-downs interrupted evaluation of %s: elapsed=%v fired=%d err=%v", other.ID, time.Since(start), stats.Fired, err)
		}
		select {
		case <-complete:
			t.Fatal("stand-downs finished before the unrelated evaluation")
		default:
		}
		<-complete
	})
}

func TestAnomalyPagerDutyRecoverySurvivesRejectedRefire(t *testing.T) {
	store := state.NewMemStore()
	rule, identity, _ := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
	bindAnomalyRegressionPagerDuty(t, store, rule, identity)
	var attempts, accepted []string
	allowFire, allowRecovery := true, false
	options := alerts.EvaluatorOptions{
		Store: store, Identity: func() *age.X25519Identity { return identity },
		Dispatcher: &recordingDispatcher{result: webhookout.Result{StatusCode: 200}},
		Channels: handoffChannelFunc(func(_ context.Context, _ alertchannels.Target, msg alertchannels.Message) error {
			attempts = append(attempts, msg.Event)
			if msg.Event == alertchannels.EventFire && allowFire || msg.Event == alertchannels.EventResolve && allowRecovery {
				accepted = append(accepted, msg.Event)
				return nil
			}
			return errors.New("PagerDuty temporarily unavailable")
		}),
	}
	first := rule.UpdatedAt.Add(time.Minute)
	tick := func(minutes int, count float64) {
		at := first.Add(time.Duration(minutes) * time.Minute)
		runAnomalyRegressionTick(t, options, at, at, count)
	}
	retries := func(minutes int) []state.AlertChannelResolveRetry {
		rows, err := store.DueAlertChannelResolveRetries(t.Context(), first.Add(time.Duration(minutes)*time.Minute), 10)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	tick(0, 400)
	tick(1, 100)
	if rows := retries(10); len(rows) != 1 || !slices.Equal(accepted, []string{alertchannels.EventFire}) {
		t.Fatalf("fixture expected accepted fire and recovery retry: accepted=%v retries=%+v", accepted, rows)
	}
	allowFire = false
	tick(2, 400)
	tick(3, 100)
	allowRecovery = true
	tick(10, 100)
	live, err := store.AlertRuleByID(t.Context(), rule.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(accepted, []string{alertchannels.EventFire, alertchannels.EventResolve}) {
		t.Errorf("PagerDuty incident remained open after provider recovered: attempts=%v accepted=%v rule=%s outstanding retries=%+v", attempts, accepted, live.State, retries(24))
	}
}

func TestAnomalyObservationRejectsTickScheduledBeforeSession(t *testing.T) {
	store := state.NewMemStore()
	rule, identity, _ := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
	rule = updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{ObserveOnly: new(true)})
	options := alerts.EvaluatorOptions{
		Store: store, Identity: func() *age.X25519Identity { return identity },
		Dispatcher: &recordingDispatcher{result: webhookout.Result{StatusCode: 200}},
	}
	at := rule.UpdatedAt.Add(10 * time.Second)
	scheduled := rule.UpdatedAt.Add(-time.Minute)
	runAnomalyRegressionTick(t, options, at, scheduled, 400)
	saved, err := store.AlertRuleByID(t.Context(), rule.ID)
	if err != nil {
		t.Fatal(err)
	}
	coverage, err := store.AlertObservationCoverage(t.Context(), saved, at)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.ObservedIncidents) != 0 || coverage.Completed != 0 {
		t.Fatalf("pre-activation scheduled window changed the new session: incidents=%d expected=%d attempted=%d completed=%d", len(saved.ObservedIncidents), coverage.Expected, coverage.Attempted, coverage.Completed)
	}
}

type interruptedPagerDutyReceiptStore struct {
	*state.MemStore // teststorecheck:allow FinishDeferredAlertFire belongs to the optional deferred fire store and has no statetest dispatch
	interrupt       bool
}

func (s *interruptedPagerDutyReceiptStore) FinishDeferredAlertFire(ctx context.Context, id string, now, until time.Time, failure string, delivered *state.NotificationChannel) (state.AlertDeliveryStatus, error) {
	if s.interrupt && delivered != nil && delivered.Kind == alertchannels.KindPagerDuty {
		s.interrupt = false
		return "", errors.New("fixture interrupted PagerDuty receipt settlement")
	}
	return s.MemStore.FinishDeferredAlertFire(ctx, id, now, until, failure, delivered)
}

func TestAnomalyHealthyCheckAfterInterruptedPagerDutyReceipt(t *testing.T) {
	store := state.NewMemStore()
	rule, identity, _ := seedRule(t, store, state.AlertMetricRequestCount, state.AlertAboveBaseline, 3)
	bindAnomalyRegressionPagerDuty(t, store, rule, identity)
	rule = updateHandoffRule(t, store, rule.ID, state.UpdateAlertRuleParams{WebhookURL: new("")})
	var attempts, accepted []string
	send := handoffChannelFunc(func(_ context.Context, _ alertchannels.Target, msg alertchannels.Message) error {
		attempts = append(attempts, msg.Event)
		if msg.Event == alertchannels.EventFire && len(attempts) > 1 {
			return errors.New("fixture PagerDuty is now unavailable for triggers")
		}
		accepted = append(accepted, msg.Event)
		return nil
	})
	options := alerts.EvaluatorOptions{
		Store:      &interruptedPagerDutyReceiptStore{MemStore: store, interrupt: true},
		Identity:   func() *age.X25519Identity { return identity },
		Dispatcher: &recordingDispatcher{result: webhookout.Result{StatusCode: 200}},
		Channels:   send,
	}
	first := rule.UpdatedAt.Add(time.Minute)
	runAnomalyRegressionTick(t, options, first, first, 400)
	rows, err := store.ListAlertDeliveriesForRule(t.Context(), rule.ID, 10, false)
	if err != nil || len(rows) != 1 || rows[0].Status != state.AlertDeliveryPending || !slices.Equal(accepted, []string{alertchannels.EventFire}) {
		t.Fatalf("an interrupted receipt must leave the delivery pending: rows=%+v accepted=%v err=%v", rows, accepted, err)
	}
	options.Store = store
	for _, minutes := range []int{3, 8, 20} {
		at := first.Add(time.Duration(minutes) * time.Minute)
		runAnomalyRegressionTick(t, options, at, at, 100)
	}
	live, err := store.AlertRuleByID(t.Context(), rule.ID)
	retries, retryErr := store.DueAlertChannelResolveRetries(t.Context(), first.Add(time.Hour), 10)
	if !slices.Equal(accepted, []string{alertchannels.EventFire, alertchannels.EventResolve}) {
		t.Errorf("PagerDuty trigger was accepted before the interruption but never resolved: attempts=%v accepted=%v rule=%s retries=%+v err=%v retryErr=%v", attempts, accepted, live.State, retries, err, retryErr)
	}
}
