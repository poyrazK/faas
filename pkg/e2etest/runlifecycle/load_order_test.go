package runlifecycle_test

import (
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// loadOrderMargin covers the time from claim to a started guest, which
// differs between Runs. A Run in the full queue waits longer.
const loadOrderMargin = 1500 * time.Millisecond

type loadRun struct {
	account string
	id      string
	status  api.ExecutionStatus
	// wait is admission to a running guest.
	wait time.Duration
	// started is zero for a Run whose guest never started.
	created, started, finished time.Time
}

// startedWithin counts the Runs whose guest started between from and to.
func startedWithin(runs []loadRun, from, to time.Time) int {
	n := 0
	for _, run := range runs {
		if run.started.After(from) && run.started.Before(to) {
			n++
		}
	}
	return n
}

// overtaken counts the Free Runs that started while a paid Run was waiting:
// one admitted over loadOrderMargin earlier that waited as much longer. A
// paid Run that never started waited until it finished.
func overtaken(paid, free []loadRun) int {
	n := 0
	for _, run := range free {
		if !run.started.IsZero() && slices.ContainsFunc(paid, func(p loadRun) bool {
			waited := p.started
			if waited.IsZero() {
				waited = p.finished
			}
			return run.started.Sub(p.created) > loadOrderMargin && waited.Sub(run.started) > loadOrderMargin
		}) {
			n++
		}
	}
	return n
}

func TestOvertaken(t *testing.T) {
	t0 := time.Unix(1_800_000_000, 0)
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }
	free := []loadRun{{created: at(0), started: at(5), finished: at(6)}}
	for _, tc := range []struct {
		name string
		paid loadRun
		free []loadRun
		want int
	}{
		{"paid waits on and starts later", loadRun{created: at(1), started: at(8), finished: at(9)}, free, 1},
		{"paid waits on and never starts", loadRun{created: at(1), finished: at(11)}, free, 1},
		{"paid started first", loadRun{created: at(1), started: at(4), finished: at(9)}, free, 0},
		{"paid came after", loadRun{created: at(6), started: at(9), finished: at(10)}, free, 0},
		{"paid came too shortly before to tell", loadRun{created: at(4), started: at(8), finished: at(9)}, free, 0},
		{"paid was being started already", loadRun{created: at(1), started: at(6), finished: at(7)}, free, 0},
		{"free never started", loadRun{created: at(1), started: at(8), finished: at(9)}, []loadRun{{created: at(0), finished: at(10)}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := overtaken([]loadRun{tc.paid}, tc.free); got != tc.want {
				t.Errorf("overtaken = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestStartedWithin(t *testing.T) {
	t0 := time.Unix(1_800_000_000, 0)
	runs := []loadRun{{}, {started: t0.Add(time.Second)}, {started: t0.Add(5 * time.Second)}, {started: t0.Add(30 * time.Second)}}
	if got := startedWithin(runs, t0.Add(2*time.Second), t0.Add(25*time.Second)); got != 1 {
		t.Errorf("startedWithin = %d, want 1", got)
	}
}
