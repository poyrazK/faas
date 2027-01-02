package main_test

// adr: 990 — dollar amounts become integer millicents without floating point.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestParseUSDMillicents(t *testing.T) {
	for in, want := range map[string]int64{
		"0": 0, "12": 1_200_000, "12.5": 1_250_000, "0.15": 15_000, ".075": 7_500, "0.00001": 1,
	} {
		if got, err := main.ParseUSDMillicents(in); err != nil || got != want {
			t.Errorf("parseUSDMillicents(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "-1", "+1", "1.000001", "1,5", "abc", "1e3", "99999999"} {
		if _, err := main.ParseUSDMillicents(bad); err == nil {
			t.Errorf("parseUSDMillicents(%q) accepted", bad)
		}
	}
}

func TestParseAIPriceSpec(t *testing.T) {
	entry, err := main.ParseAIPriceSpec("model=gpt-4o-mini,input=0.15,cached=0.075,output=0.60")
	if err != nil || entry.ModelPrefix != "gpt-4o-mini" || entry.InputMillicentsPerMTok != 15_000 ||
		entry.CachedInputMillicentsPerMTok == nil || *entry.CachedInputMillicentsPerMTok != 7_500 ||
		entry.OutputMillicentsPerMTok != 60_000 || entry.CacheWriteMillicentsPerMTok != nil {
		t.Fatalf("price spec = %+v, %v", entry, err)
	}
	for _, bad := range []string{"model=m,input=1", "model=m,input=1,output=2,input=3", "model=m,input=1,output=2,colour=red", "input=1,output=2"} {
		if _, err := main.ParseAIPriceSpec(bad); err == nil {
			t.Errorf("parseAIPriceSpec(%q) accepted", bad)
		}
	}
}

// adr: 20261027132936 — a price spec sets a one-hour cache-write price and a
// long-context tier, and the tables show them (amendment 3).
func TestParseAIPriceSpecTiers(t *testing.T) {
	entry, err := main.ParseAIPriceSpec("model=claude,input=3,output=15,cache-write-1h=6,long-context=200000:200:150")
	if err != nil || entry.CacheWrite1hMillicentsPerMTok == nil || *entry.CacheWrite1hMillicentsPerMTok != 600_000 ||
		entry.LongContext == nil || *entry.LongContext != (api.OutboundAILongContextTier{AboveInputTokens: 200_000, InputPercent: 200, OutputPercent: 150}) {
		t.Fatalf("price spec = %+v %+v, %v", entry, entry.LongContext, err)
	}
	if got := main.FormatPriceTiers(entry); got != "1h cache write USD 6.00; above 200k input tokens: 2x input, 1.5x output" {
		t.Fatalf("tiers = %q", got)
	}
	if got := main.FormatPriceTiers(api.OutboundAIPriceEntry{}); got != "-" {
		t.Fatalf("no tiers = %q", got)
	}
	for _, bad := range []string{"model=m,input=1,output=2,long-context=200000:200", "model=m,input=1,output=2,long-context=500:200:150",
		"model=m,input=1,output=2,long-context=200000:50:150", "model=m,input=1,output=2,long-context=a:b:c"} {
		if _, err := main.ParseAIPriceSpec(bad); err == nil {
			t.Errorf("parseAIPriceSpec(%q) accepted", bad)
		}
	}
}

// adr: 991 — guardrail flags merge into the current set; keys come from stdin.
func TestApplyAIGuardrailFlags(t *testing.T) {
	rpm := int64(60)
	current := api.PutOutboundBindingAIGuardrailsRequest{RequestsPerMinute: &rpm, AllowedModels: []string{"gpt-4o"}}
	got, err := main.ApplyAIGuardrailFlags(current, "", "5000", "o3*, gpt-4o-mini", "none")
	if err != nil || got.RequestsPerMinute == nil || *got.RequestsPerMinute != 60 || got.TokensPerMinute == nil || *got.TokensPerMinute != 5000 ||
		len(got.AllowedModels) != 2 || got.AllowedModels[1] != "gpt-4o-mini" || got.MaxOutputTokens != nil || !got.Valid() {
		t.Fatalf("merged guardrails = %+v, %v", got, err)
	}
	cleared, err := main.ApplyAIGuardrailFlags(got, "none", "", "none", "")
	if err != nil || cleared.RequestsPerMinute != nil || cleared.AllowedModels != nil || cleared.TokensPerMinute == nil {
		t.Fatalf("cleared guardrails = %+v, %v", cleared, err)
	}
	if _, err := main.ApplyAIGuardrailFlags(current, "fast", "", "", ""); err == nil {
		t.Fatal("a non-numeric --rpm was accepted")
	}
}

func TestReadCredentialLine(t *testing.T) {
	if got, err := main.ReadCredentialLine(strings.NewReader("aws:AKID:secret\r\nignored\n")); err != nil || got != "aws:AKID:secret" {
		t.Fatalf("line = %q, %v", got, err)
	}
	if _, err := main.ReadCredentialLine(strings.NewReader("")); err == nil {
		t.Fatal("empty stdin accepted")
	}
	if main.AiRouteCallPath(api.OutboundAIRouteFormatOpenAI) != "v1/chat/completions" || main.AiRouteCallPath("native") != "<provider path>" {
		t.Fatal("route call path")
	}
}

func TestCmdAIJSONOutput(t *testing.T) {
	main.ResetJSONOutput()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/outbound/integrations/int-1/ai-usage":
			_ = json.NewEncoder(w).Encode(api.OutboundAIUsageResponse{UsageDate: "2026-10-11", AIProvider: "openai", DailyTokenCount: 42,
				Items: []api.OutboundAIUsageItem{{Caller: "runs", Model: "gpt-4o", Requests: 1, InputTokens: 30, OutputTokens: 12}}})
		case "/v1/outbound/integrations/int-1/ai-alerts":
			_ = json.NewEncoder(w).Encode(api.OutboundAIBudgetAlertList{Items: []api.OutboundAIBudgetAlert{{ID: "a1", Budget: "daily_cost", ThresholdPercent: 80}}})
		case "/v1/outbound/ai-price-catalog":
			_ = json.NewEncoder(w).Encode(api.OutboundAIPriceCatalogResponse{AIProvider: "openai", Currency: "USD",
				Entries: []api.OutboundAIPriceEntry{{ModelPrefix: "gpt-4o", InputMillicentsPerMTok: 223_096, OutputMillicentsPerMTok: 892_380}}})
		case "/v1/outbound/integrations/int-1/ai-usage/users":
			_ = json.NewEncoder(w).Encode(api.OutboundAIUserUsageResponse{UsageDate: "2026-10-12", TrackedUsers: 1,
				Items: []api.OutboundAIUserUsageItem{{EndUser: "user-1", Requests: 2, Tokens: 30, CostMillicents: 5}}})
		case "/v1/outbound/integrations/int-1/credential-keys":
			_ = json.NewEncoder(w).Encode(api.OutboundCredentialKeyList{Items: []api.OutboundCredentialKey{{ID: "k1", Label: "second"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	var buf bytes.Buffer
	prev := (*main.OsStdout)
	(*main.OsStdout) = &buf
	defer func() { (*main.OsStdout) = prev }()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	(*main.JsonOutput) = true
	defer func() { main.ResetJSONOutput() }()
	for _, args := range [][]string{{"usage", "int-1"}, {"alerts", "int-1"}, {"keys", "list", "int-1"}, {"catalog", "openai"}, {"users", "int-1"}} {
		buf.Reset()
		if code := main.CmdAI(args); code != 0 {
			t.Fatalf("gregale ai %v --json = %d", args, code)
		}
		var decoded map[string]any
		if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
			t.Fatalf("gregale ai %v --json is not JSON: %v\n%s", args, err, buf.String())
		}
	}
}

// adr: 995 — `gregale ai users export` writes the server's CSV unchanged
// and asks for the requested range.
func TestCmdAIUsersExport(t *testing.T) {
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/outbound/integrations/int-1/ai-usage/users/export" {
			http.NotFound(w, r)
			return
		}
		query = r.URL.RawQuery
		w.Header().Set("Content-Type", "text/csv")
		_, _ = io.WriteString(w, "usage_date,end_user\n2026-10-12,user-1\n")
	}))
	defer srv.Close()
	var buf bytes.Buffer
	prev := (*main.OsStdout)
	(*main.OsStdout) = &buf
	defer func() { (*main.OsStdout) = prev }()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	if code := main.CmdAI([]string{"users", "export", "int-1", "--from", "2026-10-01"}); code != 0 {
		t.Fatalf("export exit = %d", code)
	}
	if buf.String() != "usage_date,end_user\n2026-10-12,user-1\n" || query != "format=csv&from=2026-10-01" {
		t.Fatalf("export output %q, query %q", buf.String(), query)
	}
	if code := main.CmdAI([]string{"users", "export", "int-1", "--format", "xml"}); code == 0 {
		t.Fatal("an unknown export format was accepted")
	}
}

func TestParseAIRouteTargets(t *testing.T) {
	targets, err := main.ParseAIRouteTargets([]string{"11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222:gpt-4o-mini"})
	if err != nil || len(targets) != 2 || targets[1].Model != "gpt-4o-mini" || targets[0].Model != "" {
		t.Fatalf("targets = %+v, %v", targets, err)
	}
	if _, err := main.ParseAIRouteTargets(nil); err == nil {
		t.Fatal("empty target list accepted")
	}
}

func TestCmdAIUsageShowsEstimates(t *testing.T) {
	main.ResetJSONOutput()
	item := api.OutboundAIUsageItem{Caller: "runs", Model: "claude-haiku-5-5", Requests: 9, CostMillicents: 500_000}
	estimated := item
	estimated.FreeRequests = 4
	estimated.Estimates = []api.OutboundAIUsageEstimate{{Reason: api.OutboundAIEstimateNoAnswer, Requests: 1, CostMillicents: 200_000},
		{Reason: "newer_reason", Requests: 1}, {Reason: api.OutboundAIEstimateReceivedText, Requests: 1, CostMillicents: 100_000}}
	response := api.OutboundAIUsageResponse{UsageDate: "2027-01-01", AIProvider: "anthropic", Month: "2027-01"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/v1/outbound/integrations/int-1/ai-usage" {
			_, _ = w.Write([]byte(`{"apps":[]}`))
			return
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	var buf bytes.Buffer
	prev := (*main.OsStdout)
	(*main.OsStdout) = &buf
	defer func() { (*main.OsStdout) = prev }()
	for _, tc := range []struct {
		items []api.OutboundAIUsageItem
		shown bool
	}{{[]api.OutboundAIUsageItem{item}, false}, {[]api.OutboundAIUsageItem{estimated, estimated}, true}} {
		buf.Reset()
		response.Items = tc.items
		if code := main.CmdAI([]string{"usage", "int-1"}); code != 0 {
			t.Fatalf("gregale ai usage = %d", code)
		}
		out := buf.String()
		if !tc.shown {
			if strings.Contains(out, "stimated") || strings.Contains(out, "Free calls") {
				t.Fatalf("a day without estimates printed them:\n%s", out)
			}
			continue
		}
		text, none, newer := strings.Index(out, "Cut off: estimated from the text received"), strings.Index(out, "No answer from the provider"), strings.Index(out, "newer_reason")
		if !strings.Contains(out, "Free calls, such as counting tokens: 8") || text < 0 || none < text || newer < none {
			t.Fatalf("estimates:\n%s", out)
		}
	}
}

func TestCmdAILogsShowsEstimates(t *testing.T) {
	main.ResetJSONOutput()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/outbound/integrations/int-1/ai-requests" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.OutboundAIRequestLogList{Items: []api.OutboundAIRequestLogEntry{
			{ID: "cut-1", Model: "m", UsageEstimate: api.OutboundAIEstimateRunTime}, {ID: "cut-2", Model: "m", UsageEstimate: api.OutboundAIEstimateRunTime},
			{ID: "whole", Model: "m"}}})
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	var buf bytes.Buffer
	prev := (*main.OsStdout)
	(*main.OsStdout) = &buf
	defer func() { (*main.OsStdout) = prev }()
	if code := main.CmdAI([]string{"logs", "int-1"}); code != 0 {
		t.Fatalf("gregale ai logs = %d", code)
	}
	if out := buf.String(); strings.Count(out, "run_time") != 3 || strings.Count(out, "run_time: Cut off while output was hidden") != 1 {
		t.Fatalf("logs:\n%s", out)
	}
}
