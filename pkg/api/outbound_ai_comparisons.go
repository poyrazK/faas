package api

import (
	"encoding/json"
	"strings"
)

// Comparison requests are a two-step operation. An empty quote only inspects
// eligible captures and pricing. A matching quote queues exactly those cases.
type AIComparisonRequest struct {
	Target             int                        `json:"target"`
	Model              string                     `json:"model,omitempty"`
	JudgeIntegrationID string                     `json:"judge_integration_id"`
	JudgeModel         string                     `json:"judge_model"`
	AppID              string                     `json:"app_id,omitempty"`
	CaptureModel       string                     `json:"capture_model,omitempty"`
	Feature            string                     `json:"feature,omitempty"`
	CaptureIDs         []string                   `json:"capture_ids,omitempty"`
	Fixtures           []string                   `json:"fixtures,omitempty"`
	Budget             int64                      `json:"budget_millicents"`
	MaxLossRate        int                        `json:"max_loss_rate"`
	RequireJSON        bool                       `json:"require_json,omitempty"`
	Expected           map[string]json.RawMessage `json:"expected,omitempty"`
	Quote              string                     `json:"quote,omitempty"`
}

func (r AIComparisonRequest) Valid() bool {
	if r.Target < 2 || r.Target > OutboundAIRouteTargetsMax || r.Budget < 1 || r.Budget > AIComparisonMaxCost ||
		r.MaxLossRate < 0 || r.MaxLossRate > 100 || !validAIModelText(r.JudgeModel) || (r.Model != "" && !validAIModelText(r.Model)) ||
		(r.AppID == "") != (len(r.Fixtures) > 0) || len(r.CaptureIDs)+len(r.Fixtures) > AIComparisonMaxCases ||
		(r.AppID == "" && (len(r.CaptureIDs) > 0 || r.Feature != "" || r.CaptureModel != "")) || (r.CaptureModel != "" && !validAIModelText(r.CaptureModel)) || len(r.Feature) > 128 {
		return false
	}
	for _, text := range r.Fixtures {
		if strings.TrimSpace(text) == "" || len(text) > AIComparisonMaxText || strings.ContainsRune(text, 0) {
			return false
		}
	}
	return true
}

type AIComparisonTarget struct {
	IntegrationID string `json:"integration_id"`
	Provider      string `json:"provider"`
	Model         string `json:"model"`
	Estimate      int64  `json:"estimate_millicents"`
}
type AIComparisonAnswer struct {
	Text  string `json:"text,omitempty"`
	Cost  int64  `json:"cost_millicents"`
	TTFB  *int64 `json:"ttfb_ms"`
	Error bool   `json:"error"`
	Valid *bool  `json:"valid,omitempty"`
}
type AIComparisonPair struct {
	ID        string             `json:"id"`
	Baseline  AIComparisonAnswer `json:"baseline"`
	Candidate AIComparisonAnswer `json:"candidate"`
	Verdict   string             `json:"verdict"`
}
type AIComparison struct {
	ID        string             `json:"id,omitempty"`
	State     string             `json:"state"`
	Target    int                `json:"target"`
	Baseline  AIComparisonTarget `json:"baseline"`
	Candidate AIComparisonTarget `json:"candidate"`
	Judge     AIComparisonTarget `json:"judge"`
	Previews  map[string]string  `json:"previews,omitempty"`
	Eligible  []string           `json:"eligible,omitempty"`
	Excluded  map[string]int     `json:"excluded,omitempty"`
	Quote     string             `json:"quote,omitempty"`
	Verdict   string             `json:"verdict,omitempty"`
	Reason    string             `json:"reason,omitempty"`
	Scored    int                `json:"scored"`
	Losses    int                `json:"losses"`
	Spent     int64              `json:"spent_millicents"`
	Pairs     []AIComparisonPair `json:"pairs,omitempty"`
}

// AIComparisonJob pins the translated, text-only inputs and approved targets.
// Never return this payload through a read endpoint.
type AIComparisonJob struct {
	Request AIComparisonRequest
	Plan    AIComparison
	Cases   []AIComparisonCase
}
type AIComparisonCase struct {
	ID       string
	Messages []AIComparisonMessage
	Recorded *AIComparisonAnswer
}
type AIComparisonMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}
