package api

import "testing"

func TestProjectBackupScheduleImpactSummary(t *testing.T) {
	headroom, late := 1200.0, -300.0
	impact := ProjectBackupScheduleImpact{
		Environments: []ProjectBackupScheduleImpactEnvironment{{
			EnvironmentID: "staging", CompletionSecondsBeforeExpiry: &headroom,
			CompletionForecast: &ProjectEnvironmentBackupCompletionForecast{Status: "estimated", Reason: BackupCompletionBeforeExpiry},
		}},
	}
	impact.Summarize()
	if impact.Status != "unknown" || impact.LimitingEnvironmentID != "staging" ||
		impact.MinimumCompletionSecondsBeforeExpiry == nil || *impact.MinimumCompletionSecondsBeforeExpiry != headroom {
		t.Fatalf("incomplete project appeared clear or lost known headroom: %+v", impact)
	}
	impact.Environments = append(impact.Environments, ProjectBackupScheduleImpactEnvironment{
		EnvironmentID: "production", CompletionSecondsBeforeExpiry: &late,
		CompletionForecast: &ProjectEnvironmentBackupCompletionForecast{Status: "estimated", Reason: BackupCompletionMayMiss},
	})
	impact.Summarize()
	if impact.Status != "at_risk" || impact.LimitingEnvironmentID != "production" ||
		impact.MinimumCompletionSecondsBeforeExpiry == nil || *impact.MinimumCompletionSecondsBeforeExpiry != late {
		t.Fatalf("known timing risk was lost under partial coverage: %+v", impact)
	}
}
