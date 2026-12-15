// adr: 20261122132055 §8 amendment 2 — apid steps the paused sandbox storage
// charge under a compare-and-set ledger, closes it at month end, and meterd
// reserves its live rows under the overage cap.
package state

import (
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxStorageBillingProgressOnBothStores(t *testing.T) {
	workflowScheduleStores(t, func(t *testing.T, store Store) {
		progress, ok := store.(SandboxStorageBillingProgressStore)
		if !ok {
			t.Fatalf("%T does not keep sandbox storage billing progress", store)
		}
		acct, err := store.CreateAccount(t.Context(), "sbx-progress-"+time.Now().Format("150405.000000")+"@example.com", api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		period := time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)
		live := SandboxStorageBillingProgress{Provider: "polar", AccountID: acct.ID, PeriodStart: period, Mode: ObjectStorageDeliveryLive}
		if _, err := progress.GetSandboxStorageBillingProgress(t.Context(), "polar", acct.ID, period, ObjectStorageDeliveryLive); !errors.Is(err, ErrNotFound) {
			t.Fatalf("progress before any write: %v", err)
		}
		for _, bad := range []SandboxStorageBillingProgress{
			{Provider: "polar", AccountID: acct.ID, PeriodStart: period, Mode: "off"},
			{Provider: "polar", AccountID: acct.ID, PeriodStart: period, Mode: ObjectStorageDeliveryLive, PendingFixed: true},
			{Provider: "polar", AccountID: acct.ID, PeriodStart: period, Mode: ObjectStorageDeliveryLive, PendingMillicents: 5, Closed: true},
			{Provider: "polar", AccountID: acct.ID, PeriodStart: period.Add(time.Hour), Mode: ObjectStorageDeliveryLive, DeliveredMillicents: -1},
		} {
			if _, err := progress.SaveSandboxStorageBillingProgress(t.Context(), bad); err == nil {
				t.Fatalf("SaveSandboxStorageBillingProgress(%+v) accepted an invalid row", bad)
			}
		}

		// Reserve, fix and complete, each against the version it read.
		live.PendingMillicents = 500
		reserved, err := progress.SaveSandboxStorageBillingProgress(t.Context(), live)
		if err != nil || reserved.Version != 1 || reserved.UpdatedAt.IsZero() {
			t.Fatalf("reserved = %+v, err = %v", reserved, err)
		}
		if _, err := progress.SaveSandboxStorageBillingProgress(t.Context(), live); !errors.Is(err, ErrConflict) {
			t.Fatalf("second insert error = %v, want ErrConflict", err)
		}
		fixed := reserved
		fixed.PendingMillicents, fixed.PendingFixed = 300, true
		if fixed, err = progress.SaveSandboxStorageBillingProgress(t.Context(), fixed); err != nil || fixed.Version != 2 {
			t.Fatalf("fixed = %+v, err = %v", fixed, err)
		}
		if _, err := progress.SaveSandboxStorageBillingProgress(t.Context(), reserved); !errors.Is(err, ErrConflict) {
			t.Fatalf("stale write error = %v, want ErrConflict", err)
		}
		completed := fixed
		completed.DeliveredMillicents, completed.PendingMillicents, completed.PendingFixed = 300, 0, false
		if completed, err = progress.SaveSandboxStorageBillingProgress(t.Context(), completed); err != nil {
			t.Fatal(err)
		}
		lowered := completed
		lowered.DeliveredMillicents = 200
		if _, err := progress.SaveSandboxStorageBillingProgress(t.Context(), lowered); !errors.Is(err, ErrConflict) {
			t.Fatalf("lowering delivered error = %v, want ErrConflict", err)
		}

		// The cap reserves live delivered and pending millicents for the
		// month: not shadow rows, not other months.
		pending := completed
		pending.PendingMillicents = 40
		if pending, err = progress.SaveSandboxStorageBillingProgress(t.Context(), pending); err != nil {
			t.Fatal(err)
		}
		for _, other := range []SandboxStorageBillingProgress{
			{Provider: "polar", AccountID: acct.ID, PeriodStart: period, Mode: ObjectStorageDeliveryShadow, DeliveredMillicents: 7000},
			{Provider: "polar", AccountID: acct.ID, PeriodStart: period.AddDate(0, -1, 0), Mode: ObjectStorageDeliveryLive, DeliveredMillicents: 9000},
		} {
			if _, err := progress.SaveSandboxStorageBillingProgress(t.Context(), other); err != nil {
				t.Fatal(err)
			}
		}
		if delivered, pend, err := progress.LiveSandboxStorageMillicents(t.Context(), acct.ID, period.Add(36*time.Hour)); err != nil || delivered != 300 || pend != 40 {
			t.Fatalf("live charge = %d delivered, %d pending, err = %v; want 300 and 40", delivered, pend, err)
		}

		// Month close: once closed, a write may not reopen the month.
		closing := pending
		closing.DeliveredMillicents, closing.PendingMillicents, closing.Closed = 340, 0, true
		closed, err := progress.SaveSandboxStorageBillingProgress(t.Context(), closing)
		if err != nil || !closed.Closed {
			t.Fatalf("closed = %+v, err = %v", closed, err)
		}
		reopened := closed
		reopened.Closed = false
		if _, err := progress.SaveSandboxStorageBillingProgress(t.Context(), reopened); !errors.Is(err, ErrConflict) {
			t.Fatalf("reopening a closed month error = %v, want ErrConflict", err)
		}
		got, err := progress.GetSandboxStorageBillingProgress(t.Context(), "polar", acct.ID, period, ObjectStorageDeliveryLive)
		if err != nil || !got.Closed || got.DeliveredMillicents != 340 || got.Version != closed.Version {
			t.Fatalf("stored progress = %+v, err = %v", got, err)
		}
	})
}
