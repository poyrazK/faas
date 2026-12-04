// adr: 20261129170000 — data-api search status reads the embedding progress
// the runtime last reported, without waking the API.
package main_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestDataAPISearchStatusReportsEmbeddingProgress(t *testing.T) {
	reported := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	oldest, embedded := reported.Add(-time.Hour), reported.Add(-time.Minute)
	fake := &hooksAPI{secrets: []api.AppSecretResponse{{Key: "DATA_API_USAGE_URL", Scope: "default"}},
		status: &api.DataAPIStatus{RuntimeReports: api.DataAPIRuntimeReportsAvailable, Embeddings: &api.DataAPIEmbeddingStatus{
			ReportedAt: reported, LastEmbeddedAt: &embedded, Tables: []api.DataAPIEmbeddingTableReport{
				{Table: "docs", Model: "text-embedding-3-small", Pending: 3, Failed: 1, OldestPendingAt: &oldest, LastFailureCode: "embedding_refused_401"}}}}}
	client := newHooksClient(t, fake, "https://api.gregale.example")
	receipt, err := main.DataAPISearchStatus(context.Background(), client, "shop-data")
	if err != nil || !receipt.UsageReporting || len(receipt.Tables) != 1 || receipt.Tables[0].Pending != 3 {
		t.Fatalf("status %+v %v", receipt, err)
	}
	text := main.DataAPISearchStatusText(receipt)
	for _, want := range []string{"docs (text-embedding-3-small): 3 waiting, 1 failed", "oldest queued 2026-11-29T11:00:00Z", "last failure embedding_refused_401", "Last embedded 2026-11-29T11:59:00Z", "gregale_embed.retry_failed()"} {
		if !strings.Contains(text, want) {
			t.Fatalf("status text %q lacks %q", text, want)
		}
	}
	if len(fake.writes) != 0 {
		t.Fatalf("status wrote %v", fake.writes)
	}
}

func TestDataAPISearchStatusExplainsAMissingReport(t *testing.T) {
	for name, tc := range map[string]struct {
		secrets []api.AppSecretResponse
		reports string
		want    string
	}{
		"usage reporting off": {nil, api.DataAPIRuntimeReportsAvailable, "--usage-reporting on"},
		"not reported yet":    {[]api.AppSecretResponse{{Key: "DATA_API_USAGE_URL", Scope: "default"}}, api.DataAPIRuntimeReportsAvailable, "at most once a minute"},
		"no runtime reports":  {nil, api.DataAPIRuntimeReportsUnavailable, "gregale_embed_jobs"},
	} {
		fake := &hooksAPI{secrets: tc.secrets, status: &api.DataAPIStatus{RuntimeReports: tc.reports}}
		receipt, err := main.DataAPISearchStatus(context.Background(), newHooksClient(t, fake, "https://api.gregale.example"), "shop-data")
		if err != nil || receipt.Tables == nil {
			t.Fatalf("%s: %+v %v", name, receipt, err)
		}
		if text := main.DataAPISearchStatusText(receipt); !strings.Contains(text, tc.want) {
			t.Errorf("%s: %q lacks %q", name, text, tc.want)
		}
	}
	if _, err := main.DataAPISearchStatus(context.Background(), newHooksClient(t, &hooksAPI{}, "https://api.gregale.example"), "shop-data"); err == nil {
		t.Fatal("an older control plane was not reported")
	}
}
