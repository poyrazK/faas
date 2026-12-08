package object

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectmultipart"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

type multipartRecoveryLoopHost struct{ multipartRecoveryHost }

func (multipartRecoveryLoopHost) Ops() *wire.OpsMetrics { return nil }

func TestMultipartRecoveryCooldownMem(t *testing.T) {
	ctx := t.Context()
	now := time.Now().UTC()
	store := state.NewMemStore()
	store.SetClockForTest(func() time.Time { return now })
	account, err := store.CreateAccount(ctx, "cooldown@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "multipart-cooldown", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	backend := objectstorage.Backend{ID: "slow", Fingerprint: strings.Repeat("a", 64)}
	bucket := receiptRecoveryBucket(t, store, backend, account.ID, app.ID, "slow", "slow-cooldown")
	reserve := func(key string) state.ObjectMultipartRecoveryCandidate {
		t.Helper()
		u, err := store.ReserveObjectMultipartUpload(ctx, state.ObjectMultipartUpload{ID: uuid.NewString(), AccountID: account.ID,
			AppID: app.ID, BucketID: bucket.ID, Key: key, ExpiresAt: now.Add(time.Hour)}, 10)
		if err != nil {
			t.Fatal(err)
		}
		return state.ObjectMultipartRecoveryCandidate{Upload: u, BackendID: backend.ID}
	}
	owner, waiting := reserve("owner"), reserve("waiting")
	if _, err := store.ClaimObjectMultipartRecovery(ctx, owner, "owner"); err != nil {
		t.Fatal(err)
	}
	if err := store.DeferObjectMultipartRecoverySlot(ctx, backend.ID, "owner", 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := store.ReleaseObjectMultipartRecoverySlot(ctx, backend.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	page, err := store.ListOperatorMultipartRecovery(ctx, backend.ID, 1, 2)
	if err != nil || len(page.Items) != 0 || page.CooldownUntil == nil || !page.CooldownUntil.Equal(now.Add(30*time.Second)) {
		t.Fatalf("cooldown missing on an empty page: %+v, %v", page, err)
	}
	if _, err = store.NextObjectMultipartRecovery(ctx, nil, nil, false); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("cooling backend was scheduled: %v", err)
	}
	now = now.Add(30 * time.Second)
	if _, err = store.ClaimObjectMultipartRecovery(ctx, waiting, "probe"); err != nil {
		t.Fatalf("expired cooldown blocked recovery: %v", err)
	}
	page, err = store.ListOperatorMultipartRecovery(ctx, backend.ID, 2, 0)
	if err != nil || page.CooldownUntil != nil {
		t.Fatalf("operator queue retained an expired cooldown: %+v, %v", page, err)
	}
}

func TestObjectStorageRecoveryContinuesPastSlowMultipartBackend(t *testing.T) {
	slowStarted := make(chan struct{})
	settlements := make(chan string, 2)
	var slowCalls, healthyCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Query().Has(objectrecovery.Query):
			var job objectrecovery.Settlement
			if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			select {
			case <-slowStarted:
			case <-r.Context().Done():
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(objectrecovery.Acknowledgement{Version: 1, ID: job.ID, Status: job.Status, SettledAt: time.Now()}); err != nil {
				t.Error(err)
				return
			}
			select {
			case settlements <- job.ID:
			default:
				t.Error("unexpected settlement replay")
			}
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/slow-physical/"):
			_, _ = io.Copy(io.Discard, r.Body)
			if slowCalls.Add(1) == 1 {
				close(slowStarted)
			}
			<-r.Context().Done()
		case r.Method == http.MethodHead:
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/physical/"):
			healthyCalls.Add(1)
			w.Header().Set("Content-Type", "application/xml")
			_, _ = io.WriteString(w, `<CompleteMultipartUploadResult><ETag>"recovered"</ETag></CompleteMultipartUploadResult>`)
		default:
			t.Errorf("unexpected provider request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)

	st, originalRegistry, healthy, _ := receiptRecoverySettlementFixture(t, server.URL, true)
	slowConfig := receiptRecoveryBackend(server.URL, false)
	slowConfig.ID, slowConfig.Namespace, slowConfig.OwnedNodeReceipts = "slow", "test-slow", false
	registry := receiptRecoveryRegistry(t, originalRegistry.Accounting, receiptRecoveryBackend(server.URL, true), slowConfig)
	var slow state.ObjectBucket
	for _, backend := range registry.Backends() {
		if backend.ID == "slow" {
			slow = receiptRecoveryBucket(t, st, backend, healthy.AccountID, healthy.AppID, "slow", "slow-physical")
		}
	}
	if slow.ID == "" {
		t.Fatal("slow backend is missing")
	}

	var clock atomic.Int64
	clock.Store(time.Now().UnixNano())
	st.SetClockForTest(func() time.Time { return time.Unix(0, clock.Load()) })
	// The slow backend has more older candidates than fit in a sweep.
	var slowUploads []state.ObjectMultipartUpload
	for i := range multipartRecoveryBatch + 1 {
		slowUploads = append(slowUploads, admitMultipartRecovery(t, st, slow, fmt.Sprintf("slow-%d", i), false, registry.Accounting))
	}
	clock.Add(int64(time.Second))
	healthyUploads := []state.ObjectMultipartUpload{
		admitMultipartRecovery(t, st, healthy, "healthy-first", false, registry.Accounting),
		admitMultipartRecovery(t, st, healthy, "healthy-second", false, registry.Accounting),
	}
	terminal := admitMultipartRecovery(t, st, healthy, "previously-completed", true, registry.Accounting)
	if err := st.DispatchObjectMultipartCompletion(t.Context(), terminal); err != nil {
		t.Fatal(err)
	}
	if _, err := st.FinishObjectMultipartCompletion(t.Context(), terminal, state.ObjectMultipartCompletionResult{ETag: `"earlier"`}); err != nil {
		t.Fatal(err)
	}
	clock.Add(int64(state.ObjectMultipartLeaseDuration + time.Second))

	service := Service{Host: multipartRecoveryLoopHost{multipartRecoveryHost{receiptRecoveryHost{store: st, registry: registry}}}}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	done := make(chan struct{})
	go func() {
		service.RunObjectStorageRecovery(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(api.ObjectUploadSettlementTimeout + time.Second):
			t.Error("recovery loop did not stop after cancellation")
		}
	})
	select {
	case settled := <-settlements:
		if settled != terminal.ID {
			t.Fatalf("settled %s, want %s", settled, terminal.ID)
		}
	case <-ctx.Done():
		t.Fatal("receipt settlement waited for the stalled multipart recovery")
	}

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		completed := 0
		for _, upload := range healthyUploads {
			got, err := st.GetObjectMultipartUpload(t.Context(), upload.AccountID, upload.AppID, upload.BucketID, upload.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.State == state.ObjectMultipartCompleted && got.CompletionETag == `"recovered"` {
				completed++
			}
		}
		backlog, err := st.ObjectNodeSettlementBacklog(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if completed == len(healthyUploads) && backlog.Ready == 0 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("healthy completions=%d, ready settlements=%d", completed, backlog.Ready)
		case <-ticker.C:
		}
	}
	if healthyCalls.Load() != int32(len(healthyUploads)) || slowCalls.Load() != 1 {
		t.Fatalf("healthy completion calls=%d, slow completion calls=%d", healthyCalls.Load(), slowCalls.Load())
	}
	claimed := 0
	for _, upload := range slowUploads {
		got, err := st.GetObjectMultipartUpload(t.Context(), upload.AccountID, upload.AppID, upload.BucketID, upload.ID)
		if err != nil || got.State != state.ObjectMultipartCompleting {
			t.Fatal(got, err)
		}
		if got.LeaseToken != upload.LeaseToken {
			claimed++
		}
	}
	if claimed != 1 {
		t.Fatalf("slow backend holds %d recovery leases, want 1", claimed)
	}
	backlog, err := st.ObjectMultipartRecoveryBacklog(t.Context(), false)
	if err != nil || !backlog["slow"].SlotBusy || backlog["slow"].DueUploads != multipartRecoveryBatch ||
		backlog["slow"].OldestDueAt.IsZero() || backlog["owned"].DueUploads != 0 || backlog["owned"].SlotBusy {
		t.Fatalf("observing health while the slow backend is blocked: %+v, %v", backlog, err)
	}
}

func admitMultipartRecovery(t *testing.T, st *state.MemStore, b state.ObjectBucket, key string, settle bool, policy api.ObjectStoragePolicy) state.ObjectMultipartUpload {
	t.Helper()
	ctx := t.Context()
	u, err := st.ReserveObjectMultipartUpload(ctx, state.ObjectMultipartUpload{
		ID: objectrecovery.NewID(), AccountID: b.AccountID, AppID: b.AppID, BucketID: b.ID, Key: key, ExpiresAt: time.Now().Add(time.Hour), QueueNodeSettlement: settle,
	}, multipartRecoveryBatch+2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.ClaimObjectMultipartUpload(ctx, b.AccountID, b.AppID, b.ID, u.ID, "init", state.ObjectMultipartInitiating, nil, false); err != nil {
		t.Fatal(err)
	}
	if err = st.ActivateObjectMultipartUpload(ctx, u.ID, "init", objectmultipart.NativeUploadID(u.ID)); err != nil {
		t.Fatal(err)
	}
	u, err = st.GetObjectMultipartUpload(ctx, b.AccountID, b.AppID, b.ID, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	parts := []api.ObjectMultipartCompletedPart{{PartNumber: 1, ETag: `"part"`}}
	u, err = st.PrepareObjectMultipartCompletion(ctx, u, "original", 1, parts, policy)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
