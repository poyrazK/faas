// adr: 20261130140000 — search tuning tools: `data-api search test` shows the
// keyword, vector and hybrid rankings for one query side by side, and
// `data-api search costs` reads each table's embedding usage from the AI
// gateway's tag usage.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	dataAPISearchTestUsage = "usage: gregale data-api search test NAME SCHEMA.TABLE QUERY [--limit N] [--show COL,...]"
	dataAPISearchCostUsage = "usage: gregale data-api search costs NAME [--days N]"
	// dataAPISearchTagKey is the AI usage tag the runtime puts on each
	// embedding call: data_api_table=<table>.
	dataAPISearchTagKey = "data_api_table"
	// dataAPISearchPreviewChars bounds a result's preview.
	dataAPISearchPreviewChars = 70
)

// dataAPISearchRanking is one search function's answer.
type dataAPISearchRanking struct {
	Kind     string           `json:"kind"`
	Function string           `json:"function"`
	Status   string           `json:"status"` // ok, not_set_up or error
	Error    string           `json:"error,omitempty"`
	Rows     []map[string]any `json:"rows,omitempty"`
}

type dataAPISearchTestReceipt struct {
	App      string                 `json:"app"`
	Table    string                 `json:"table"`
	Query    string                 `json:"query"`
	Subject  string                 `json:"subject,omitempty"`
	Rankings []dataAPISearchRanking `json:"rankings"`
}

func cmdDataAPISearchTest(args []string) int {
	fs := newFlagSet("data-api search test", flag.ContinueOnError)
	limit := fs.Int("limit", 5, "results per ranking, 1 to 20")
	show := fs.String("show", "", "columns to print for each result (default id and the first text column)")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 3 || !api.ValidAppSlug(fs.Arg(0)) || *limit < 1 || *limit > 20 {
		PrintUsage(os.Stderr, dataAPISearchTestUsage, "data-api")
		return 1
	}
	schema, table, ok := strings.Cut(fs.Arg(1), ".")
	if !ok || !dataAPIStorageSchema.MatchString(schema) || !dataAPIStorageSchema.MatchString(table) {
		return printErr("Invalid table", fmt.Errorf("%q must be SCHEMA.TABLE", fs.Arg(1)))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	receipt, err := dataAPISearchTest(context.Background(), client, fs.Arg(0), schema, table, fs.Arg(2), *limit)
	if err != nil {
		return printErr("Could not test search", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	_, _ = fmt.Fprint(osStdout, dataAPISearchTestText(receipt, splitColumns(*show)))
	return 0
}

// dataAPISearchTest calls the table's search functions through the MCP data
// tools route, as the configured MCP subject: the Data API embeds the query
// for the vector and hybrid functions as it does for any caller.
func dataAPISearchTest(ctx context.Context, client *api.Client, slug, schema, table, query string, limit int) (dataAPISearchTestReceipt, error) {
	receipt := dataAPISearchTestReceipt{App: slug, Table: schema + "." + table, Query: query}
	settings, err := client.DataAPIMCPSettings(ctx, slug)
	if err != nil {
		return receipt, err
	}
	if !settings.Enabled {
		return receipt, fmt.Errorf("search test calls the API through its MCP data tools; turn them on with `gregale data-api configure %s --mcp on --mcp-read-only` (add --mcp-subject USER to search as a user)", slug)
	}
	receipt.Subject = settings.Subject
	params := url.Values{"query": {query}, "match_count": {strconv.Itoa(limit)}}.Encode()
	for _, kind := range [...]struct{ kind, prefix string }{{"keyword", "search_"}, {"vector", "match_"}, {"hybrid", "hybrid_search_"}} {
		ranking := dataAPISearchRanking{Kind: kind.kind, Function: kind.prefix + table}
		answer, err := client.DataAPIMCP(ctx, slug, api.DataAPIMCPRequest{Operation: api.DataAPIMCPReadRPC, Schema: schema, Function: ranking.Function, Query: params})
		switch {
		case err != nil:
			return receipt, err
		case answer.Status == 200 && json.Unmarshal(answer.Body, &ranking.Rows) == nil:
			ranking.Status = "ok"
		case answer.Status == 404 || dataAPIProblemCode(answer.Body) == "PGRST202":
			ranking.Status = "not_set_up"
		default:
			ranking.Status, ranking.Error = "error", dataAPISearchError(answer)
		}
		receipt.Rankings = append(receipt.Rankings, ranking)
	}
	return receipt, nil
}

func dataAPIProblemCode(body json.RawMessage) string {
	var problem struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(body, &problem)
	return problem.Code
}

func dataAPISearchError(answer api.DataAPIMCPResponse) string {
	var problem struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	_ = json.Unmarshal(answer.Body, &problem)
	text := strings.TrimSpace(strings.Join(slices.DeleteFunc([]string{problem.Code, problem.Message, problem.Detail}, func(s string) bool { return s == "" }), ": "))
	if text == "" {
		text = "HTTP " + strconv.Itoa(answer.Status)
	}
	return text
}

func dataAPISearchTestText(receipt dataAPISearchTestReceipt, show []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Search %s for %q", receipt.Table, receipt.Query)
	if receipt.Subject != "" {
		fmt.Fprintf(&b, " as %s", receipt.Subject)
	}
	b.WriteString(":\n")
	setUp := false
	for _, ranking := range receipt.Rankings {
		fmt.Fprintf(&b, "\n%s (%s)\n", ranking.Kind, ranking.Function)
		switch ranking.Status {
		case "not_set_up":
			b.WriteString("  not set up\n")
			continue
		case "error":
			fmt.Fprintf(&b, "  failed: %s\n", ranking.Error)
			continue
		}
		setUp = true
		if len(ranking.Rows) == 0 {
			b.WriteString("  no matches the caller can see\n")
		}
		for i, row := range ranking.Rows {
			fmt.Fprintf(&b, "  %d. %s\n", i+1, dataAPISearchPreview(row, show))
		}
	}
	if !setUp {
		fmt.Fprintf(&b, "\nNo search function answered. Add search with `gregale data-api search add %s --text COLS` or `--embed-with MODEL --source COLS`.\n", receipt.Table)
	}
	return b.String()
}

// dataAPISearchPreview prints a result: the chosen columns, or the id and the
// first text column. Vectors and tsvectors are never printed.
func dataAPISearchPreview(row map[string]any, show []string) string {
	if len(show) == 0 {
		show = dataAPISearchDefaultColumns(row)
	}
	parts := make([]string, 0, len(show))
	for _, column := range show {
		value, ok := row[column]
		if !ok {
			continue
		}
		text := fmt.Sprint(value)
		if encoded, err := json.Marshal(value); err == nil {
			if _, isString := value.(string); !isString {
				text = string(encoded)
			}
		}
		text = strings.Join(strings.Fields(text), " ")
		if runes := []rune(text); len(runes) > dataAPISearchPreviewChars {
			text = string(runes[:dataAPISearchPreviewChars-1]) + "…"
		}
		parts = append(parts, column+"="+text)
	}
	if len(parts) == 0 {
		return "(no columns to show; pick some with --show)"
	}
	return strings.Join(parts, "  ")
}

func dataAPISearchDefaultColumns(row map[string]any) []string {
	columns := make([]string, 0, len(row))
	for column := range row {
		columns = append(columns, column)
	}
	sort.Strings(columns)
	var out []string
	if _, ok := row["id"]; ok {
		out = append(out, "id")
	}
	for _, column := range columns {
		if value, ok := row[column].(string); ok && column != "id" && column != "search_text" && !strings.HasPrefix(value, "'") {
			return append(out, column)
		}
	}
	return out
}

// dataAPISearchCostRow is one table's embedding usage over the window.
type dataAPISearchCostRow struct {
	Table          string `json:"table"`
	Requests       int64  `json:"requests"`
	InputTokens    int64  `json:"input_tokens"`
	CostMillicents int64  `json:"cost_millicents"`
}

type dataAPISearchCostReceipt struct {
	App          string                 `json:"app"`
	From         string                 `json:"from"`
	To           string                 `json:"to"`
	Integrations []string               `json:"integrations"`
	Tables       []dataAPISearchCostRow `json:"tables"`
}

func cmdDataAPISearchCost(args []string) int {
	fs := newFlagSet("data-api search costs", flag.ContinueOnError)
	days := fs.Int("days", 7, "UTC days to sum, ending today, 1 to 31")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || !api.ValidAppSlug(fs.Arg(0)) || *days < 1 || *days > 31 {
		PrintUsage(os.Stderr, dataAPISearchCostUsage, "data-api")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	receipt, err := dataAPISearchCost(context.Background(), client, fs.Arg(0), *days, time.Now().UTC())
	if err != nil {
		return printErr("Could not read embedding cost", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	_, _ = fmt.Fprint(osStdout, dataAPISearchCostText(receipt))
	return 0
}

// dataAPISearchCost sums the app's AI integrations' usage by the
// data_api_table tag over the window.
func dataAPISearchCost(ctx context.Context, client *api.Client, slug string, days int, now time.Time) (dataAPISearchCostReceipt, error) {
	receipt := dataAPISearchCostReceipt{App: slug, To: now.Format(time.DateOnly), From: now.AddDate(0, 0, 1-days).Format(time.DateOnly), Tables: []dataAPISearchCostRow{}}
	bindings, err := client.ListOutboundAppBindings(ctx, slug)
	if err != nil {
		return receipt, err
	}
	totals := map[string]*dataAPISearchCostRow{}
	for _, binding := range bindings.Items {
		if binding.Integration.AIProvider == "" || slices.Contains(receipt.Integrations, binding.Integration.ID) {
			continue
		}
		receipt.Integrations = append(receipt.Integrations, binding.Integration.ID)
		raw, err := client.ExportOutboundAITagUsage(ctx, binding.Integration.ID, receipt.From, receipt.To, dataAPISearchTagKey, "ndjson")
		if err != nil {
			return receipt, fmt.Errorf("AI usage of integration %s: %w", binding.Integration.ID, err)
		}
		if err := addDataAPISearchCost(totals, raw); err != nil {
			return receipt, err
		}
	}
	for _, row := range totals {
		receipt.Tables = append(receipt.Tables, *row)
	}
	sort.Slice(receipt.Tables, func(i, j int) bool {
		if receipt.Tables[i].CostMillicents != receipt.Tables[j].CostMillicents {
			return receipt.Tables[i].CostMillicents > receipt.Tables[j].CostMillicents
		}
		return receipt.Tables[i].Table < receipt.Tables[j].Table
	})
	return receipt, nil
}

// addDataAPISearchCost adds an ndjson tag usage export to the totals.
func addDataAPISearchCost(totals map[string]*dataAPISearchCostRow, raw []byte) error {
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var item api.OutboundAITagUsageExportRow
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			return errors.New("the AI usage export is not readable")
		}
		table, ok := strings.CutPrefix(item.Tag, dataAPISearchTagKey+"=")
		if !ok {
			continue
		}
		row := totals[table]
		if row == nil {
			row = &dataAPISearchCostRow{Table: table}
			totals[table] = row
		}
		row.Requests += item.Requests
		row.InputTokens += item.InputTokens
		row.CostMillicents += item.CostMillicents
	}
	return nil
}

func dataAPISearchCostText(receipt dataAPISearchCostReceipt) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Embedding usage of %s, %s to %s (UTC):\n", receipt.App, receipt.From, receipt.To)
	switch {
	case len(receipt.Integrations) == 0:
		fmt.Fprintf(&b, "%s has no AI integration bound, so nothing is embedded. Bind one with `gregale add ai --app %s`.\n", receipt.App, receipt.App)
		return b.String()
	case len(receipt.Tables) == 0:
		b.WriteString("No embedding calls tagged with a table in this window. Runtimes before this release do not tag their calls; `gregale data-api deploy` upgrades it.\n")
		return b.String()
	}
	fmt.Fprintf(&b, "  %-32s %10s %14s %12s\n", "TABLE", "CALLS", "INPUT TOKENS", "COST")
	var total int64
	for _, row := range receipt.Tables {
		fmt.Fprintf(&b, "  %-32s %10d %14d %12s\n", row.Table, row.Requests, row.InputTokens, financialMoney(row.CostMillicents))
		total += row.CostMillicents
	}
	fmt.Fprintf(&b, "  %-32s %10s %14s %12s\n", "total", "", "", financialMoney(total))
	b.WriteString("Calls include indexing rows and embedding search queries.\n")
	return b.String()
}
