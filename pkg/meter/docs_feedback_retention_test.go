package meter

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261223190000
func TestDocsFeedbackRetentionOnce(t *testing.T) {
	ctx, store, now := context.Background(), state.NewMemStore(), time.Now().UTC()
	acct, err := store.CreateAccount(ctx, "docs-retention@example.com", api.PlanFree)
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Time{now.Add(-api.DocsFeedbackRetention - time.Hour), now.Add(-time.Hour)} {
		if _, _, err := store.RecordDocsFeedback(ctx, state.DocsFeedback{AccountID: acct.ID, Page: "cron", Message: "x", CreatedAt: at}, now, 10); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := DocsFeedbackRetentionOnce(ctx, store, now); err != nil || n != 1 {
		t.Fatalf("deleted %d, %v; want only the report past retention", n, err)
	}
}
