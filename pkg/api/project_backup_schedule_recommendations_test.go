package api

import (
	"slices"
	"testing"
	"time"
)

func TestProjectBackupScheduleWindow(t *testing.T) {
	for _, test := range []struct {
		window string
		want   []int16
	}{
		{"00:00-01:00", []int16{0, 30, 60}},
		{"23:45-00:25", []int16{1425, 15, 25}},
		{"02:15-02:16", []int16{135, 136}},
		{"02:15-02:15", nil},
		{"2:00-03:00", nil},
		{"00:00-24:00", nil},
	} {
		got, err := ParseProjectBackupScheduleWindow("orders", test.window, 0)
		if (err != nil) != (test.want == nil) || !slices.Equal(got, test.want) {
			t.Errorf("%s: got %v, %v; want %v", test.window, got, err, test.want)
		}
	}
	if _, err := ParseProjectBackupScheduleWindow("orders", "00:00-01:00", -1); err == nil {
		t.Fatal("window accepted negative minimum headroom")
	}
}

func TestProjectBackupScheduleRecommendationRanking(t *testing.T) {
	start := time.Date(2026, 12, 3, 22, 0, 0, 0, time.UTC)
	makeCandidate := func(coverage bool, status string, minute int16, headroom float64) ProjectBackupScheduleCandidate {
		at := NextManagedPostgresDailyBackup(start, minute)
		return (ProjectBackupScheduleImpact{
			CoverageComplete: coverage, Status: status, DailyAtUTC: at.Format("15:04"),
			ProposedNextRunAt: at, LimitingEnvironmentID: "production", MinimumCompletionSecondsBeforeExpiry: &headroom,
		}).ScheduleCandidate(1800)
	}
	exact := makeCandidate(true, "before_expiry", 0, 1800)
	best := makeCandidate(true, "before_expiry", 23*60, 3600)
	later := makeCandidate(true, "before_expiry", 60, 3600)
	unknown := makeCandidate(false, "unknown", 23*60+30, 1800)
	low := makeCandidate(true, "before_expiry", 90, 600)
	late := makeCandidate(false, "at_risk", 120, -60)
	if exact.Status != "fits" || unknown.Status != "unknown" || low.Status != "below_minimum_headroom" || late.Status != "at_risk" {
		t.Fatalf("wrong candidate classification: exact=%+v unknown=%+v low=%+v late=%+v", exact, unknown, low, late)
	}
	result := ProjectBackupScheduleRecommendations{Candidates: []ProjectBackupScheduleCandidate{unknown, later, exact, late, low, best}}
	result.Rank()
	if result.Status != "recommended" || result.RecommendedDailyAtUTC != "23:00" ||
		!slices.EqualFunc(result.Candidates, []ProjectBackupScheduleCandidate{best, later, exact, unknown, low, late}, sameScheduleCandidate) {
		t.Fatalf("wrong candidate order or recommendation: %+v", result)
	}
	result.Candidates = []ProjectBackupScheduleCandidate{late, low, unknown}
	result.Rank()
	if result.Status != "evidence_incomplete" || result.RecommendedDailyAtUTC != "" || result.Candidates[0].Status != "unknown" {
		t.Fatalf("incomplete evidence produced an answer: %+v", result)
	}
	result.Candidates = []ProjectBackupScheduleCandidate{late, low}
	result.Rank()
	if result.Status != "no_matching_time" || result.RecommendedDailyAtUTC != "" {
		t.Fatalf("a known shortfall produced a recommendation: %+v", result)
	}
}
