package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// `gregale data-api search status NAME` shows the embedding progress the
// runtime last reported (ADR-20261129170000), without waking the API.

const dataAPISearchStatusUsage = "usage: gregale data-api search status NAME"

// dataAPISearchStatusReceipt is what the command prints (and --json emits).
type dataAPISearchStatusReceipt struct {
	App            string                            `json:"app"`
	RuntimeReports string                            `json:"runtime_reports,omitempty"`
	UsageReporting bool                              `json:"usage_reporting"`
	Embeddings     *api.DataAPIEmbeddingStatus       `json:"embeddings,omitempty"`
	Tables         []api.DataAPIEmbeddingTableReport `json:"tables"`
}

func cmdDataAPISearchStatus(args []string) int {
	if len(args) != 1 || !api.ValidAppSlug(args[0]) {
		PrintUsage(os.Stderr, dataAPISearchStatusUsage, "data-api")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	receipt, err := dataAPISearchStatus(context.Background(), client, args[0])
	if err != nil {
		return printErr("Could not read embedding progress", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	_, _ = fmt.Fprint(osStdout, dataAPISearchStatusText(receipt))
	return 0
}

func dataAPISearchStatus(ctx context.Context, client *api.Client, slug string) (dataAPISearchStatusReceipt, error) {
	receipt := dataAPISearchStatusReceipt{App: slug, Tables: []api.DataAPIEmbeddingTableReport{}}
	secrets, err := client.ListSecretsWithScope(ctx, slug, api.DefaultEnvScope)
	if err != nil {
		return receipt, err
	}
	for _, secret := range secrets.Secrets {
		if secret.Key == dataAPIUsageURLKey && (secret.Scope == "" || secret.Scope == api.DefaultEnvScope) {
			receipt.UsageReporting = true
		}
	}
	status, ok := dataAPIPlatformStatus(ctx, client, slug)
	if !ok {
		return receipt, errors.New("this Gregale installation does not report Data API status yet")
	}
	receipt.RuntimeReports, receipt.Embeddings = status.RuntimeReports, status.Embeddings
	if status.Embeddings != nil {
		receipt.Tables = status.Embeddings.Tables
	}
	return receipt, nil
}

// dataAPISearchStatusText is the human summary of a receipt.
func dataAPISearchStatusText(r dataAPISearchStatusReceipt) string {
	var b strings.Builder
	switch {
	case r.Embeddings == nil && r.RuntimeReports == api.DataAPIRuntimeReportsUnavailable:
		return "No embedding progress reported: this installation accepts no runtime reports (workload identity is not configured). As the database owner, read the queue in SQL: the gregale_embed_jobs table in the API schema.\n"
	case r.Embeddings == nil && !r.UsageReporting:
		return fmt.Sprintf("No embedding progress reported. The API reports it with usage reporting: gregale data-api configure %s --usage-reporting on\n", r.App)
	case r.Embeddings == nil:
		return "No embedding progress reported yet. The API reports it while it runs, at most once a minute, once a migration from `gregale data-api search add --embed-with` is deployed.\n"
	}
	fmt.Fprintf(&b, "Embeddings for %s, reported %s:\n", r.App, r.Embeddings.ReportedAt.Format(time.RFC3339))
	failed := false
	for _, t := range r.Tables {
		fmt.Fprintf(&b, "  %s (%s): %d waiting, %d failed", t.Table, t.Model, t.Pending, t.Failed)
		if t.OldestPendingAt != nil {
			b.WriteString(", oldest queued " + t.OldestPendingAt.Format(time.RFC3339))
		}
		if t.LastFailureCode != "" {
			b.WriteString(", last failure " + t.LastFailureCode)
		}
		b.WriteString("\n")
		failed = failed || t.Failed > 0
	}
	if r.Embeddings.LastEmbeddedAt != nil {
		fmt.Fprintf(&b, "Last embedded %s.\n", r.Embeddings.LastEmbeddedAt.Format(time.RFC3339))
	}
	if failed {
		b.WriteString("Fix the cause (the model name, the AI integration bound to the app), then queue failed rows again in a migration: SELECT gregale_embed.retry_failed();\n")
	}
	return b.String()
}
