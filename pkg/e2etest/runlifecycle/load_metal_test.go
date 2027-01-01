//go:build metal

// adr: 20261224120000 — Free Runs give way to paid ones, on real VMs under
// load, and the queue empties once the load stops.
package runlifecycle_test

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	// loadSlots is the fixture's dispatch concurrency with templates on.
	loadSlots = 4
	loadPhase = 25 * time.Second
	// loadWork is how long each Run works.
	loadWork       = 500 * time.Millisecond
	loadSource     = `export default async () => { await new Promise(done => setTimeout(done, 500)); return 'done'; };`
	loadRunMB      = 256
	loadTimeoutMS  = 10_000
	loadDrainLimit = 45 * time.Second
	// loadSettle is how long a phase takes to fill the slots and the queue.
	loadSettle = 5 * time.Second
	// loadFreeMin is well under what one free slot serves in a phase, and over
	// what slips in while every paid lane is between two Runs.
	loadFreeMin = 5
	// loadOrderMargin covers the time from claim to a started guest, which
	// differs between Runs. A Run in the full queue waits longer.
	loadOrderMargin = 1500 * time.Millisecond
)

// loadAccount submits Runs, each lane waiting for its own before the next.
type loadAccount struct {
	id     string
	plan   api.Plan
	lanes  int
	client *api.Client
}

type loadRun struct {
	account string
	id      string
	status  api.ExecutionStatus
	// wait is admission to a running guest.
	wait time.Duration
	// created and started are zero where the Run did not get that far.
	created, started time.Time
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
// one admitted over loadOrderMargin earlier that started as much later.
func overtaken(paid, free []loadRun) int {
	n := 0
	for _, run := range free {
		if !run.started.IsZero() && slices.ContainsFunc(paid, func(p loadRun) bool {
			return !p.started.IsZero() && run.started.Sub(p.created) > loadOrderMargin && p.started.Sub(run.started) > loadOrderMargin
		}) {
			n++
		}
	}
	return n
}

func (f *runFixture) loadAccounts(t *testing.T, plan api.Plan, count, lanes int) []loadAccount {
	t.Helper()
	store := state.NewPgStore(f.h.Pool)
	accounts := make([]loadAccount, 0, count)
	for range count {
		account, err := store.CreateAccount(t.Context(), "run-load-"+uuid.NewString()+"@example.test", plan)
		if err != nil {
			t.Fatal(err)
		}
		token, digest, err := api.GenerateAPIKey()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateAPIKey(t.Context(), account.ID, digest, "run-load", api.ScopesAdminOnly); err != nil {
			t.Fatal(err)
		}
		accounts = append(accounts, loadAccount{id: account.ID, plan: plan, lanes: lanes, client: api.NewClient(f.h.APIDURL, token)})
	}
	return accounts
}

// drive keeps every account's lanes busy until ctx ends, then waits for the
// Runs already admitted.
func (f *runFixture) drive(t *testing.T, ctx context.Context, accounts []loadAccount) []loadRun {
	t.Helper()
	var mu sync.Mutex
	var runs []loadRun
	var lanes sync.WaitGroup
	for _, account := range accounts {
		for range account.lanes {
			lanes.Go(func() {
				for ctx.Err() == nil {
					run, err := oneLoadRun(t.Context(), account)
					if err != nil {
						t.Errorf("%s Run: %v", account.plan, err)
						return
					}
					mu.Lock()
					runs = append(runs, run)
					mu.Unlock()
				}
			})
		}
	}
	lanes.Wait()
	return runs
}

func oneLoadRun(ctx context.Context, account loadAccount) (loadRun, error) {
	row, err := account.client.CreateExecution(api.ContextWithIdempotencyKey(ctx, uuid.NewString()), api.CreateExecutionRequest{
		Runtime: api.ExecutionRuntimeNode24, Source: loadSource,
		Limits: &api.ExecutionLimitRequest{TimeoutMS: loadTimeoutMS, MemoryMB: loadRunMB, EphemeralDiskMB: 64}})
	if err != nil {
		return loadRun{}, err
	}
	for deadline := time.Now().Add(loadTimeoutMS*time.Millisecond + 30*time.Second); !row.Status.Terminal(); {
		if time.Now().After(deadline) {
			return loadRun{}, errors.New("Run " + row.ID + " is still " + string(row.Status))
		}
		time.Sleep(200 * time.Millisecond)
		if row, err = account.client.GetExecution(ctx, row.ID); err != nil {
			return loadRun{}, err
		}
	}
	run := loadRun{account: account.id, id: row.ID, status: row.Status, wait: runStartDelay(row)}
	if run.created, err = time.Parse(time.RFC3339Nano, row.CreatedAt); err != nil {
		return loadRun{}, err
	}
	if row.StartedAt != nil {
		if run.started, err = time.Parse(time.RFC3339Nano, *row.StartedAt); err != nil {
			return loadRun{}, err
		}
	}
	return run, nil
}

// loadWatch samples the Runs holding a slot and the host's free memory.
type loadWatch struct {
	mostLive, mostFree, mostQueued int
	leastFreeMB                    int
}

func (f *runFixture) watchLoad(t *testing.T, ctx context.Context) func() loadWatch {
	t.Helper()
	watch := loadWatch{leastFreeMB: hostAvailableMB(t)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			var live, free, queued int
			err := f.h.Pool.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE e.status IN ('restoring','running')),
				count(*) FILTER (WHERE e.status IN ('restoring','running') AND a.plan='free'), count(*) FILTER (WHERE e.status='queued')
				FROM executions e JOIN accounts a ON a.id=e.account_id`).Scan(&live, &free, &queued)
			if err != nil {
				t.Errorf("sample the queue: %v", err)
				return
			}
			watch.mostLive, watch.mostFree, watch.mostQueued = max(watch.mostLive, live), max(watch.mostFree, free), max(watch.mostQueued, queued)
			watch.leastFreeMB = min(watch.leastFreeMB, hostAvailableMB(t))
			time.Sleep(200 * time.Millisecond)
		}
	}()
	return func() loadWatch { <-done; return watch }
}

func hostAvailableMB(t *testing.T) int {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		t.Errorf("read free memory: %v", err)
		return 0
	}
	for line := range strings.Lines(string(data)) {
		if rest, ok := strings.CutPrefix(line, "MemAvailable:"); ok {
			kb, _ := strconv.Atoi(strings.Fields(rest)[0])
			return kb >> 10
		}
	}
	return 0
}

// hostLoad is the host's load average, so a wait measured on a busy host can
// be told from a slow queue.
func hostLoad() string {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return err.Error()
	}
	return strings.TrimSpace(string(data))
}

func loadSummary(t *testing.T, name string, runs []loadRun) (p50, p95 time.Duration, succeeded int) {
	t.Helper()
	var waits []time.Duration
	outcomes := map[api.ExecutionStatus]int{}
	for _, run := range runs {
		outcomes[run.status]++
		if run.status == api.ExecutionStatusSucceeded {
			waits = append(waits, run.wait)
		}
	}
	if len(waits) > 0 {
		slices.Sort(waits)
		p50, p95 = waits[len(waits)/2], waits[(len(waits)*95-1)/100]
	}
	t.Logf("%s: outcomes=%v wait_p50=%s wait_p95=%s", name, outcomes, p50.Round(time.Millisecond), p95.Round(time.Millisecond))
	return p50, p95, len(waits)
}

func TestSourceLoadMetal(t *testing.T) {
	f := startRunFixtureWithServices(t, true, []string{"FAAS_EXECUTION_FREE_PLAN_ENABLED=1"}, nil, 0)
	waitTemplates(t, f, sched.CurrentRuntimeSnapshotFormatVersion)
	// Paid lanes stay under the slots, so a paid Run waits only when a Free
	// one is in its way.
	paid := append(f.loadAccounts(t, api.PlanHobby, 2, 1), f.loadAccounts(t, api.PlanPro, 1, 1)...)
	free := f.loadAccounts(t, api.PlanFree, 24, 1)
	busy := f.loadAccounts(t, api.PlanScale, 1, 3*loadSlots)
	var all []loadRun

	phase := func(accounts ...[]loadAccount) ([][]loadRun, loadWatch) {
		ctx, cancel := context.WithTimeout(t.Context(), loadPhase)
		defer cancel()
		watched := f.watchLoad(t, ctx)
		got := make([][]loadRun, len(accounts))
		var groups sync.WaitGroup
		for i := range accounts {
			groups.Go(func() { got[i] = f.drive(t, ctx, accounts[i]) })
		}
		groups.Wait()
		for _, runs := range got {
			all = append(all, runs...)
		}
		return got, watched()
	}
	check := func(t *testing.T, name string, watch loadWatch) {
		t.Helper()
		t.Logf("%s: most_live=%d most_free_live=%d most_queued=%d least_free_memory=%dMB host_load=%q", name,
			watch.mostLive, watch.mostFree, watch.mostQueued, watch.leastFreeMB, hostLoad())
		if watch.mostLive > loadSlots {
			t.Errorf("%d Runs held a slot, the node has %d", watch.mostLive, loadSlots)
		}
		if watch.leastFreeMB < 1024 {
			t.Errorf("the host fell to %d MB of free memory", watch.leastFreeMB)
		}
	}

	var alone time.Duration
	if !t.Run("paid_alone", func(t *testing.T) {
		got, watch := phase(paid)
		check(t, "paid_alone", watch)
		_, p95, n := loadSummary(t, "paid", got[0])
		if n != len(got[0]) {
			t.Error("a paid Run failed without any pressure")
		}
		alone = p95
	}) {
		return
	}
	t.Run("many_free_accounts_barely_delay_paid_runs", func(t *testing.T) {
		began := time.Now()
		got, watch := phase(paid, free)
		check(t, "paid_and_free", watch)
		_, p95, n := loadSummary(t, "paid", got[0])
		loadSummary(t, "free", got[1])
		// Free Runs still queued when the paid lanes stop do not count.
		served := startedWithin(got[1], began.Add(loadSettle), began.Add(loadPhase))
		t.Logf("free: started_beside_paid=%d", served)
		if n != len(got[0]) {
			t.Error("a paid Run failed under Free load")
		}
		// A paid Run may wait for one Free Run to leave its slot, no more.
		if limit := alone + 2*loadWork + time.Second; p95 > limit {
			t.Errorf("paid Runs waited %s at p95 under Free load, %s alone", p95, alone)
		}
		if served < loadFreeMin {
			t.Errorf("%d Free Runs were served beside a light paid load, want at least %d", served, loadFreeMin)
		}
	})
	t.Run("a_full_paid_queue_goes_before_free", func(t *testing.T) {
		got, watch := phase(busy, free)
		check(t, "busy_and_free", watch)
		p50, _, n := loadSummary(t, "busy", got[0])
		if n != len(got[0]) {
			t.Error("a paid Run failed in a full queue")
		}
		if p50 < 2*loadOrderMargin {
			t.Errorf("paid Runs waited %s at p50, too short to show the order", p50)
		}
		loadSummary(t, "free", got[1])
		ahead := overtaken(got[0], got[1])
		t.Logf("free: started_ahead_of_waiting_paid=%d", ahead)
		if ahead > 0 {
			t.Errorf("%d Free Runs started while a paid Run waited", ahead)
		}
	})
	t.Run("the_queue_empties_and_free_is_served_again", func(t *testing.T) {
		began := time.Now()
		for {
			var open int
			if err := f.h.Pool.QueryRow(t.Context(), `SELECT count(*) FROM executions WHERE status IN ('queued','restoring','running')`).Scan(&open); err != nil {
				t.Fatal(err)
			}
			if open == 0 {
				break
			}
			if time.Since(began) > loadDrainLimit {
				t.Fatalf("%d Runs still open %s after the load", open, loadDrainLimit)
			}
			time.Sleep(200 * time.Millisecond)
		}
		run, err := oneLoadRun(t.Context(), free[0])
		if err != nil || run.status != api.ExecutionStatusSucceeded {
			t.Fatalf("Free Run after the load: %+v, %v", run, err)
		}
		all = append(all, run)
		t.Logf("a Free Run after the load waited %s", run.wait.Round(time.Millisecond))
	})
	t.Run("every_run_is_charged_once", func(t *testing.T) {
		ids := make([]string, 0, len(all))
		for _, run := range all {
			ids = append(ids, run.id)
		}
		var payloads, charges int
		if err := f.h.Pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM execution_payloads WHERE execution_id=ANY($1::uuid[])),
			(SELECT count(*) FROM execution_usage_ledger WHERE execution_id=ANY($1::uuid[]))`, ids).Scan(&payloads, &charges); err != nil {
			t.Fatal(err)
		}
		if payloads != 0 || charges != len(ids) {
			t.Fatalf("%d Runs left %d payloads and %d usage rows", len(ids), payloads, charges)
		}
		f.assertSettled(t)
	})
}
