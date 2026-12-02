package dataapiusage_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/dataapiusage"
)

// The latest embedding report per app is kept whole.
func TestEmbeddingReportsKeepTheLatestPerApp(t *testing.T) {
	store := dataapiusage.New(open(t))
	ctx := context.Background()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	if got, err := store.Embeddings(ctx, app); err != nil || got != nil {
		t.Fatalf("before any report: %+v %v", got, err)
	}
	oldest, embedded := now.Add(-time.Hour), now.Add(-time.Minute)
	first := api.DataAPIEmbeddingReport{Version: 1, LastEmbeddedAt: &embedded, Tables: []api.DataAPIEmbeddingTableReport{
		{Table: "docs", Model: "text-embedding-3-small", Pending: 3, Failed: 1, OldestPendingAt: &oldest, LastFailureCode: "embedding_refused_401"}}}
	if err := store.RecordEmbeddings(ctx, account, app, first, now); err != nil {
		t.Fatal(err)
	}
	got, err := store.Embeddings(ctx, app)
	if err != nil || got == nil || !got.ReportedAt.Equal(now) || len(got.Tables) != 1 || got.Tables[0].Pending != 3 || !got.Tables[0].OldestPendingAt.Equal(oldest) ||
		got.Tables[0].LastFailureCode != "embedding_refused_401" || !got.LastEmbeddedAt.Equal(embedded) {
		t.Fatalf("first report: %+v %v", got, err)
	}
	done := api.DataAPIEmbeddingReport{Version: 1, Tables: []api.DataAPIEmbeddingTableReport{{Table: "docs", Model: "text-embedding-3-small"}}}
	if err := store.RecordEmbeddings(ctx, account, app, done, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got, err = store.Embeddings(ctx, app); err != nil || got.Tables[0].Pending != 0 || got.LastEmbeddedAt != nil || !got.ReportedAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("a later report: %+v %v", got, err)
	}
	for name, tc := range map[string]struct{ account, app string }{"other account": {other, app}, "deleted app": {account, gone}} {
		if err := store.RecordEmbeddings(ctx, tc.account, tc.app, done, now); !errors.Is(err, dataapiusage.ErrNotFound) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
