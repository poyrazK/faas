package cronexpr

import (
	"errors"
	"testing"
)

func TestRunsPerHour(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int
	}{
		{"0 * * * *", 1},
		{"15 9 * * 1-5", 1},
		{"0 0 1 1 *", 1},
		{"*/30 * * * *", 2},
		{"0,30 9 * * *", 2},
		{"*/5 * * * *", 12},
		{"* * * * *", 60},
		{"* 3 * * *", 60},
	} {
		got, err := RunsPerHour(tc.raw)
		if err != nil || got != tc.want {
			t.Errorf("RunsPerHour(%q) = %d, %v; want %d", tc.raw, got, err, tc.want)
		}
	}
	if _, err := RunsPerHour("not a cron"); !errors.Is(err, ErrInvalidSchedule) {
		t.Errorf("RunsPerHour(invalid) err = %v, want ErrInvalidSchedule", err)
	}
}
