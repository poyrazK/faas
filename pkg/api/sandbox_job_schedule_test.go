package api

import (
	"strings"
	"testing"
	"time"
)

func TestSandboxJobScheduleValidate(t *testing.T) {
	for _, tc := range []struct {
		name     string
		schedule SandboxJobSchedule
		ok       bool
	}{
		{"nightly", SandboxJobSchedule{Cron: "0 3 * * *", Branch: "main"}, true},
		{"hourly in a timezone", SandboxJobSchedule{Cron: "15 * * * 1-5", Timezone: "Europe/Istanbul", Branch: "release/1.x"}, true},
		{"twice an hour", SandboxJobSchedule{Cron: "0,30 3 * * *", Branch: "main"}, false},
		{"never", SandboxJobSchedule{Cron: "0 0 30 2 *", Branch: "main"}, false},
		{"no cron", SandboxJobSchedule{Branch: "main"}, false},
		{"macro", SandboxJobSchedule{Cron: "@daily", Branch: "main"}, false},
		{"own timezone prefix", SandboxJobSchedule{Cron: "CRON_TZ=UTC 0 3 * * *", Branch: "main"}, false},
		{"long cron", SandboxJobSchedule{Cron: "0 3 * * *" + strings.Repeat(" ", SandboxJobScheduleCronMaxBytes), Branch: "main"}, false},
		{"unknown timezone", SandboxJobSchedule{Cron: "0 3 * * *", Timezone: "Mars/Base", Branch: "main"}, false},
		{"host timezone", SandboxJobSchedule{Cron: "0 3 * * *", Timezone: "Local", Branch: "main"}, false},
		{"no branch", SandboxJobSchedule{Cron: "0 3 * * *"}, false},
		{"wildcard", SandboxJobSchedule{Cron: "0 3 * * *", Branch: "*"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trigger := SandboxJobTrigger{Repository: "acme/api", Schedule: &tc.schedule, SkipPullRequests: true}
			if prob := trigger.Validate(); (prob == nil) != tc.ok {
				t.Fatalf("Validate() = %v, want ok %v", prob, tc.ok)
			}
		})
	}
}

func TestSandboxJobScheduleAfter(t *testing.T) {
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ timezone, saved, next string }{
		{"", "UTC", "2026-12-25T03:00:00Z"},
		{"Europe/Istanbul", "Europe/Istanbul", "2026-12-26T00:00:00Z"}, // 03:00 is now, so the next one.
	} {
		got, err := SandboxJobSchedule{Cron: "0 3 * * *", Timezone: tc.timezone, Branch: "main", LastError: "missed"}.After(now)
		if err != nil || got.Timezone != tc.saved || got.LastError != "" || got.NextRunAt.Format(time.RFC3339) != tc.next {
			t.Fatalf("After(%q) = %+v %v", tc.timezone, got, err)
		}
	}
}
