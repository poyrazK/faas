// Package organic counts first-party search conversions with fixed metric labels.
package organic

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"

	"github.com/prometheus/client_golang/prometheus"
)

// Keep browser-reported conversions separate from authoritative signup metrics.
// Never create labels from arbitrary paths, query strings or account data.
var organicStages = []string{"organic_landing", "organic_product_click", "organic_signup", "organic_first_deploy"}
var organicEngines = []string{"google", "other", "chatgpt", "claude", "perplexity", "gemini", "copilot"}
var organicLandings = []string{
	"home", "docker_hosting", "railway_alternatives", "railway_migration",
	"railway_comparison", "postgres_pricing", "postgres_docs", "mcp_comparison",
	"mcp_hosting", "websocket_comparison", "realtime_hosting", "scale_to_zero",
	"cloud_run_timeout", "go_deadline", "compatibility", "pricing",
	"templates", "articles", "docs", "features",
	"solutions", "research", "vs", "tools",
	"free_backend", "discord_hosting", "integration_claude_code", "integration_chatgpt",
}

// InitCounters pre-initializes all combinations. Otherwise the first conversion for a
// low-volume page can be missed when computing increases between scrapes.
func InitCounters(count *prometheus.CounterVec) {
	for _, stage := range organicStages {
		for _, engine := range organicEngines {
			for _, landing := range organicLandings {
				count.WithLabelValues(stage, engine, landing).Add(0)
			}
		}
	}
}

// Record validates and counts a single event from the public site.
func Record(w http.ResponseWriter, r *http.Request, count *prometheus.CounterVec) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get("Origin") != "https://gregale.dev" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.Header.Get("Content-Type") != "application/json" || r.URL.RawQuery != "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var event struct {
		Stage   string `json:"stage"`
		Engine  string `json:"engine"`
		Landing string `json:"landing"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256))
	dec.DisallowUnknownFields()
	if dec.Decode(&event) != nil || dec.Decode(new(any)) != io.EOF ||
		!slices.Contains(organicStages, event.Stage) || !slices.Contains(organicEngines, event.Engine) || !slices.Contains(organicLandings, event.Landing) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if count == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	count.WithLabelValues(event.Stage, event.Engine, event.Landing).Inc()
	w.WriteHeader(http.StatusNoContent)
}
