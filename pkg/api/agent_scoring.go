package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// Automatic scoring of agent runs (ADR-20261222121500 amendment 8): a model
// the account chooses grades a sample of an agent's succeeded runs.

// AgentScoring is `scoring` of an agent version. The model runs on, and is
// billed to, one of the version's own integrations: Provider is a key of
// them, and may be left out when there is one.
type AgentScoring struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model"`
	// Criteria are what a run is graded on. Each becomes a score of its name.
	Criteria []AgentScoringCriterion `json:"criteria"`
	// Sample is the percent of succeeded runs that are graded; omitted, 10.
	Sample int `json:"sample,omitempty"`
	// MonthlyBudgetMillicents stops grading for the rest of the UTC month
	// once the agent's grading spent it.
	MonthlyBudgetMillicents int64 `json:"monthly_budget_millicents"`
}

// AgentScoringCriterion is one question about a run, answered from 0, the
// worst, to 1.
type AgentScoringCriterion struct {
	Name   string `json:"name"`
	Rubric string `json:"rubric"`
}

// ValidateAgentScoring checks what the settings alone can show.
func ValidateAgentScoring(s AgentScoring) error {
	switch {
	case s.Model == "" || len(s.Model) > AgentScoringModelMaxBytes || !utf8.ValidString(s.Model):
		return fmt.Errorf("scoring.model is required, at most %d bytes", AgentScoringModelMaxBytes)
	case s.Sample < 0 || s.Sample > 100:
		return errors.New("scoring.sample must be a percent of the runs from 1 to 100, or left out for the default")
	case s.MonthlyBudgetMillicents < 1 || s.MonthlyBudgetMillicents > MaxOutboundAICostMillicents:
		return fmt.Errorf("scoring needs a monthly budget from 1 to %d millicents", MaxOutboundAICostMillicents)
	case len(s.Criteria) == 0 || len(s.Criteria) > AgentScoringCriteriaMax:
		return fmt.Errorf("scoring needs 1 to %d criteria", AgentScoringCriteriaMax)
	}
	seen := map[string]bool{}
	for i, c := range s.Criteria {
		switch {
		case !ValidAgentRunScoreName(c.Name):
			return fmt.Errorf("scoring.criteria[%d].name must be 1 to 64 characters of a-z, 0-9, '_' and '-', starting with a letter or digit", i)
		case seen[c.Name]:
			return fmt.Errorf("scoring.criteria: %q is declared twice", c.Name)
		case strings.TrimSpace(c.Rubric) == "" || len(c.Rubric) > AgentScoringRubricMaxBytes || !utf8.ValidString(c.Rubric) || strings.ContainsRune(c.Rubric, 0):
			return fmt.Errorf("scoring.criteria[%d].rubric must say what to grade in at most %d bytes", i, AgentScoringRubricMaxBytes)
		}
		seen[c.Name] = true
	}
	return nil
}

// What became of a run queued for grading.
const (
	AgentGradingPending = "pending"
	AgentGradingDone    = "done"
	AgentGradingSkipped = "skipped"
	AgentGradingFailed  = "failed"
)

// Why a run was not graded. The first six are of skipped runs.
const (
	// AgentGradingBudget: the monthly budget is spent.
	AgentGradingBudget = "monthly_budget"
	// AgentGradingDailyLimit: the account had its plan's graded runs today.
	AgentGradingDailyLimit = "daily_limit"
	// AgentGradingNothing: the run left no result, reply or recorded content.
	AgentGradingNothing = "nothing_to_grade"
	// AgentGradingUnavailable: the version's model integration is gone.
	AgentGradingUnavailable = "integration_unavailable"
	// AgentGradingUnpriced: the model has no price, so no budget could hold.
	AgentGradingUnpriced = "model_unpriced"
	// AgentGradingExpired: the run waited too long.
	AgentGradingExpired = "expired"
	// AgentGradingCallFailed: every call to the model failed.
	AgentGradingCallFailed = "call_failed"
	// AgentGradingBadAnswer: the model did not answer with grades.
	AgentGradingBadAnswer = "bad_answer"
)

// AgentScoringStatus is GET /v1/agents/{agent}/scoring. Settings are those of
// the agent's latest version.
type AgentScoringStatus struct {
	Agent    string        `json:"agent"`
	Version  int           `json:"version"`
	Settings *AgentScoring `json:"settings,omitempty"`
	// SpentMillicents is what grading this agent's runs spent this UTC month.
	SpentMillicents int64 `json:"spent_millicents"`
	// GradedToday counts the account's runs graded this UTC day, of
	// DailyLimit.
	GradedToday int `json:"graded_today"`
	DailyLimit  int `json:"daily_limit"`
	// Runs are those queued in the last AgentScoringStatusDays, by outcome.
	Runs []AgentGradingCount `json:"runs"`
	AgentGradeCheck
}

// AgentGradeCheck compares a model's grades with what people gave the same
// runs, or traces, under the same name in the last AgentGradeAgreementDays
// (ADR-20261222121500 amendment 10). Only the grades of the model and criteria
// in use now count.
type AgentGradeCheck struct {
	Agreement []AgentGradeAgreement `json:"agreement,omitempty"`
	// Unchecked are the IDs of the latest graded ones that nobody scored on
	// what the model graded: scoring them makes the comparison better.
	Unchecked []string `json:"unchecked,omitempty"`
}

// AgentGradeAgreement is how near the model and people are on one criterion.
type AgentGradeAgreement struct {
	Name string `json:"name"`
	// Runs have both grades. In Near of them the two are at most
	// AgentGradeNear apart.
	Runs          int     `json:"runs"`
	Near          int     `json:"near"`
	ModelAverage  float64 `json:"model_average"`
	PeopleAverage float64 `json:"people_average"`
	// Difference is how far apart the two are on average, whichever is higher.
	Difference float64 `json:"difference"`
	// Furthest are those with the largest differences, the largest first.
	Furthest []AgentGradePair `json:"furthest"`
}

// AgentGradePair is a run, or trace, that both graded. With several people,
// People is their average.
type AgentGradePair struct {
	ID     string  `json:"id"`
	Model  float64 `json:"model"`
	People float64 `json:"people"`
}

// AgentGradingCount counts the runs with one outcome.
type AgentGradingCount struct {
	State  string    `json:"state"`
	Reason string    `json:"reason,omitempty"`
	Runs   int       `json:"runs"`
	LastAt time.Time `json:"last_at"`
}

// GetAgentScoring reads how an agent's runs are graded.
func (c *Client) GetAgentScoring(ctx context.Context, agent string) (AgentScoringStatus, error) {
	var out AgentScoringStatus
	return out, c.do(ctx, http.MethodGet, "/v1/agents/"+url.PathEscape(agent)+"/scoring", nil, &out)
}
