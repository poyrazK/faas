package state_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestFirstGitReviewDiscoveryMem(t *testing.T) { firstGitReviewsSuite(t, state.NewMemStore()) }
func TestFirstGitReviewDiscoveryPG(t *testing.T) {
	store, _ := pgStore(t)
	firstGitReviewsSuite(t, store)
}

func firstGitReviewsSuite(t *testing.T, store state.Store) {
	ctx := t.Context()
	makeAccount := func() string {
		acct, err := store.CreateAccount(ctx, uuid.NewString()+"@first-review.test", api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		return acct.ID
	}
	first, other := makeAccount(), makeAccount()
	reviews := store.(state.FirstGitReviewStore)
	now := time.Now()
	save := func(account string, n int) {
		err := reviews.SaveFirstGitReview(ctx, account, state.FirstGitReviewRecord{
			AttemptID: fmt.Sprintf("%032x", n), OperationID: fmt.Sprintf("review-%d", n), ExpiresAt: now.Add(time.Duration(n-1) * time.Minute),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	save(other, 0)
	for n := 2; n <= 22; n++ {
		save(first, n)
	}
	if ids, err := reviews.ListFirstGitReviews(ctx, other); err != nil || len(ids) != 0 {
		t.Fatalf("expired or foreign operations returned: %v %v", ids, err)
	}
	save(other, 22)
	if ids, err := reviews.ListFirstGitReviews(ctx, first); err != nil || len(ids) != 20 || ids[0] != "review-22" || ids[19] != "review-3" {
		t.Fatalf("order or retention: %v %v", ids, err)
	}
	if ids, err := reviews.ListFirstGitReviews(ctx, other); err != nil || len(ids) != 1 || ids[0] != "review-22" {
		t.Fatalf("unexpected account history: %v %v", ids, err)
	}

	// A submitted review survives any number of later plans, and submitting a
	// review that was already trimmed puts it back.
	submit := func(n int) {
		err := reviews.SubmitFirstGitReview(ctx, first, state.FirstGitReviewRecord{
			AttemptID: fmt.Sprintf("%032x", n), OperationID: fmt.Sprintf("review-%d", n), ExpiresAt: now.Add(time.Duration(n-1) * time.Minute),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	submit(3)
	submit(2)
	for n := 23; n <= 50; n++ {
		save(first, n)
	}
	ids, err := reviews.ListFirstGitReviews(ctx, first)
	if err != nil || len(ids) != 22 || ids[0] != "review-50" || ids[19] != "review-31" || ids[20] != "review-3" || ids[21] != "review-2" {
		t.Fatalf("submitted reviews were trimmed or misordered: %v %v", ids, err)
	}

	// Many submitted reviews never hide the newest plans: each kind is
	// capped on its own.
	for n := 100; n < 160; n++ {
		submit(n)
	}
	save(first, 200)
	ids, err = reviews.ListFirstGitReviews(ctx, first)
	if err != nil || len(ids) != 70 || ids[0] != "review-200" || !slices.Contains(ids, "review-50") || !slices.Contains(ids, "review-32") ||
		slices.Contains(ids, "review-31") || !slices.Contains(ids, "review-159") || slices.Contains(ids, "review-109") || !slices.Contains(ids, "review-110") {
		t.Fatalf("submitted reviews crowded out new plans: %d %v %v", len(ids), ids, err)
	}
}
