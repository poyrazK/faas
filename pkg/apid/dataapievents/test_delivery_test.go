package dataapievents

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type fakeTestDeliveryStore struct {
	fakeWebhooks
	byID   map[string]state.AppWebhook
	getErr error
}

func (f *fakeTestDeliveryStore) AppWebhookByID(_ context.Context, id string) (state.AppWebhook, error) {
	if f.getErr != nil {
		return state.AppWebhook{}, f.getErr
	}
	hook, ok := f.byID[id]
	if !ok {
		return state.AppWebhook{}, state.ErrNotFound
	}
	return hook, nil
}

// adr: 20261130140000 — a test delivery reaches only this app's enabled
// webhook; a store outage is not reported as a missing webhook.
func TestQueueTestDelivery(t *testing.T) {
	const hookID, otherID, offID = "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002", "00000000-0000-4000-8000-000000000003"
	acct, app := state.Account{ID: "acct"}, state.App{ID: "app"}
	hook := changeHook(hookID, api.AppWebhookDataChangeRule{Table: "api.orders"})
	hook.AppID, hook.AccountID = app.ID, acct.ID
	other := hook
	other.ID, other.AppID = otherID, "another-app"
	off := hook
	off.ID, off.Enabled = offID, false
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	for _, tc := range []struct {
		name   string
		id     string
		getErr error
		record func(state.AppWebhookDelivery) error
		status int
	}{
		{"queued", hookID, nil, nil, 0},
		{"a malformed id", "not-a-uuid", nil, nil, http.StatusNotFound},
		{"an unknown id", "00000000-0000-4000-8000-000000000009", nil, nil, http.StatusNotFound},
		{"another app's webhook", otherID, nil, nil, http.StatusNotFound},
		{"a store outage", hookID, errors.New("connection reset"), nil, http.StatusServiceUnavailable},
		{"a disabled webhook", offID, nil, nil, http.StatusBadRequest},
		{"a full outbox", hookID, nil, func(state.AppWebhookDelivery) error {
			return &state.AppWebhookOutboxFullError{Limit: 10, Observed: 10}
		}, http.StatusTooManyRequests},
	} {
		store := &fakeTestDeliveryStore{fakeWebhooks: fakeWebhooks{recordErr: tc.record}, getErr: tc.getErr,
			byID: map[string]state.AppWebhook{hookID: hook, otherID: other, offID: off}}
		delivery, _, prob := QueueTestDelivery(context.Background(), store, log, TestDelivery{Account: acct, App: app, HookID: tc.id, Now: time.Unix(0, 0)})
		if tc.status == 0 {
			if prob != nil || len(store.deliveries) != 1 || delivery.Event != state.AppWebhookEventDataAPIChange {
				t.Fatalf("%s: %+v %+v", tc.name, prob, store.deliveries)
			}
			continue
		}
		if prob == nil || prob.Status != tc.status {
			t.Fatalf("%s: got %+v, want status %d", tc.name, prob, tc.status)
		}
	}
}
