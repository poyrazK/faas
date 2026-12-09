package api

import (
	"cmp"
	"context"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const maxBackupScheduleHeadroomSeconds = int64(math.MaxInt64 / time.Second)

type ProjectBackupScheduleRecommendations struct {
	WindowUTC              string                           `json:"window_utc"`
	MinimumHeadroomSeconds int64                            `json:"minimum_headroom_seconds"`
	Status                 string                           `json:"status"`
	RecommendedDailyAtUTC  string                           `json:"recommended_daily_at_utc,omitempty"`
	Impact                 ProjectBackupScheduleImpact      `json:"impact"`
	Candidates             []ProjectBackupScheduleCandidate `json:"candidates"`
}

type ProjectBackupScheduleCandidate struct {
	DailyAtUTC                           string    `json:"daily_at_utc"`
	ProposedNextRunAt                    time.Time `json:"proposed_next_run_at"`
	Status                               string    `json:"status"`
	LimitingEnvironmentID                string    `json:"limiting_environment_id,omitempty"`
	MinimumCompletionSecondsBeforeExpiry *float64  `json:"minimum_completion_seconds_before_expiry,omitempty"`
}

// ParseProjectBackupScheduleWindow returns the inclusive candidate minutes in an
// allowed UTC window. Candidates start every 30 minutes from the lower bound,
// with the upper bound included even when it falls between candidates.
func ParseProjectBackupScheduleWindow(database, windowUTC string, minimumHeadroomSeconds int64) ([]int16, error) {
	start, end, ok := strings.Cut(windowUTC, "-")
	if !ok {
		return nil, ErrValidation("window_utc must use HH:MM-HH:MM")
	}
	first, err := ParseProjectEnvironmentBackupScheduleProposal(database, start)
	if err != nil {
		return nil, err
	}
	last, err := ParseManagedPostgresBackupDailyTime(end)
	if err != nil {
		return nil, err
	}
	if first == last {
		return nil, ErrValidation("window_utc must have distinct start and end times")
	}
	if minimumHeadroomSeconds < 0 || minimumHeadroomSeconds > maxBackupScheduleHeadroomSeconds {
		return nil, ErrValidation("minimum_headroom_seconds must be a non-negative duration in whole seconds")
	}
	const day = 24 * 60
	if last < first {
		last += day
	}
	var candidates []int16
	for minute := first; minute < last; minute += 30 {
		candidates = append(candidates, minute%day)
	}
	return append(candidates, last%day), nil
}

func (p ProjectBackupScheduleImpact) ScheduleCandidate(minimumHeadroomSeconds int64) ProjectBackupScheduleCandidate {
	candidate := ProjectBackupScheduleCandidate{
		DailyAtUTC: p.DailyAtUTC, ProposedNextRunAt: p.ProposedNextRunAt,
		LimitingEnvironmentID: p.LimitingEnvironmentID, MinimumCompletionSecondsBeforeExpiry: p.MinimumCompletionSecondsBeforeExpiry,
	}
	headroom := candidate.MinimumCompletionSecondsBeforeExpiry
	switch {
	case p.Status == "at_risk":
		candidate.Status = "at_risk"
	case headroom != nil && *headroom < float64(minimumHeadroomSeconds):
		candidate.Status = "below_minimum_headroom"
	case p.Status == "before_expiry" && p.CoverageComplete && headroom != nil:
		candidate.Status = "fits"
	default:
		candidate.Status = "unknown"
	}
	return candidate
}

// Rank orders candidates by outcome, then by greatest known completion headroom
// and earliest next start. It derives the overall result from every candidate.
func (r *ProjectBackupScheduleRecommendations) Rank() {
	slices.SortFunc(r.Candidates, func(a, b ProjectBackupScheduleCandidate) int {
		if rank := cmp.Compare(candidateRank(a.Status), candidateRank(b.Status)); rank != 0 {
			return rank
		}
		if headroom := cmp.Compare(candidateHeadroom(b), candidateHeadroom(a)); headroom != 0 {
			return headroom
		}
		return a.ProposedNextRunAt.Compare(b.ProposedNextRunAt)
	})
	r.Status, r.RecommendedDailyAtUTC = "no_matching_time", ""
	switch {
	case len(r.Candidates) == 0 || r.Candidates[0].Status == "unknown":
		r.Status = "evidence_incomplete"
	case r.Candidates[0].Status == "fits":
		r.Status, r.RecommendedDailyAtUTC = "recommended", r.Candidates[0].DailyAtUTC
	}
}

func candidateRank(status string) int {
	switch status {
	case "fits":
		return 0
	case "unknown":
		return 1
	case "below_minimum_headroom":
		return 2
	default:
		return 3
	}
}

func candidateHeadroom(c ProjectBackupScheduleCandidate) float64 {
	if c.MinimumCompletionSecondsBeforeExpiry == nil {
		return math.Inf(-1)
	}
	return *c.MinimumCompletionSecondsBeforeExpiry
}

func (c *Client) RecommendProjectBackupSchedule(ctx context.Context, project, database, windowUTC string, minimumHeadroomSeconds int64, environmentIDs []string) (ProjectBackupScheduleRecommendations, error) {
	var result ProjectBackupScheduleRecommendations
	if !ValidProjectSlug(project) {
		return result, ErrValidation("a project slug is required")
	}
	minutes, err := ParseProjectBackupScheduleWindow(database, windowUTC, minimumHeadroomSeconds)
	if err != nil {
		return result, err
	}
	if err := ValidateProjectBackupScheduleImpactEnvironmentIDs(environmentIDs); err != nil {
		return result, err
	}
	query := url.Values{"database": {database}, "window_utc": {windowUTC}, "minimum_headroom_seconds": {strconv.FormatInt(minimumHeadroomSeconds, 10)}}
	for _, id := range environmentIDs {
		query.Add("environment_id", id)
	}
	path := "/v1/projects/" + url.PathEscape(project) + "/backup-schedule-recommendations?" + query.Encode()
	if err := c.do(ctx, http.MethodGet, path, nil, &result); err != nil {
		return result, err
	}
	if !result.validFor(project, database, windowUTC, minimumHeadroomSeconds, minutes, environmentIDs) {
		return ProjectBackupScheduleRecommendations{}, ErrValidation("backup schedule recommendations did not match the requested scope or window")
	}
	return result, nil
}

func (r ProjectBackupScheduleRecommendations) validFor(project, database, windowUTC string, minimumHeadroomSeconds int64, minutes []int16, environmentIDs []string) bool {
	if r.WindowUTC != windowUTC || r.MinimumHeadroomSeconds != minimumHeadroomSeconds || len(r.Candidates) != len(minutes) || len(r.Candidates) == 0 {
		return false
	}
	first := r.Candidates[0]
	firstMinute, err := ParseManagedPostgresBackupDailyTime(first.DailyAtUTC)
	if err != nil || !r.Impact.validFor(project, database, first.DailyAtUTC, firstMinute, environmentIDs) ||
		!sameScheduleCandidate(first, r.Impact.ScheduleCandidate(minimumHeadroomSeconds)) {
		return false
	}
	environments := make(map[string]bool, len(r.Impact.Environments))
	for _, row := range r.Impact.Environments {
		environments[row.EnvironmentID] = true
	}
	seen := make(map[int16]bool, len(minutes))
	for _, candidate := range r.Candidates {
		minute, err := ParseManagedPostgresBackupDailyTime(candidate.DailyAtUTC)
		if err != nil || seen[minute] || !slices.Contains(minutes, minute) ||
			!candidate.ProposedNextRunAt.Equal(NextManagedPostgresDailyBackup(r.Impact.EvaluatedAt, minute)) ||
			!candidate.validFor(r.Impact.CoverageComplete, environments, minimumHeadroomSeconds) {
			return false
		}
		seen[minute] = true
	}
	expected := r
	expected.Candidates = slices.Clone(r.Candidates)
	expected.Rank()
	return r.Status == expected.Status && r.RecommendedDailyAtUTC == expected.RecommendedDailyAtUTC &&
		slices.EqualFunc(r.Candidates, expected.Candidates, sameScheduleCandidate)
}

func (c ProjectBackupScheduleCandidate) validFor(coverageComplete bool, environments map[string]bool, minimumHeadroomSeconds int64) bool {
	headroom := c.MinimumCompletionSecondsBeforeExpiry
	if headroom == nil && c.LimitingEnvironmentID != "" ||
		headroom != nil && (!environments[c.LimitingEnvironmentID] || math.IsNaN(*headroom) || math.IsInf(*headroom, 0)) {
		return false
	}
	switch c.Status {
	case "fits":
		return coverageComplete && headroom != nil && *headroom > 0 && *headroom >= float64(minimumHeadroomSeconds)
	case "below_minimum_headroom":
		return headroom != nil && *headroom > 0 && *headroom < float64(minimumHeadroomSeconds)
	case "unknown":
		return headroom == nil || *headroom > 0 && *headroom >= float64(minimumHeadroomSeconds)
	case "at_risk":
		return headroom == nil || *headroom <= 0
	default:
		return false
	}
}

func sameScheduleCandidate(a, b ProjectBackupScheduleCandidate) bool {
	return a.DailyAtUTC == b.DailyAtUTC && a.ProposedNextRunAt.Equal(b.ProposedNextRunAt) &&
		a.Status == b.Status && a.LimitingEnvironmentID == b.LimitingEnvironmentID && candidateHeadroom(a) == candidateHeadroom(b)
}
