package journeys

import (
	"flag"
	"regexp"
	"strings"
	"testing"
	"time"
)

// pgJourneysDatabases is how many databases the PostgreSQL journeys hold at
// once when they run together: TestManagedPostgres,
// TestManagedPostgresRollbackRestore, TestManagedPostgresRollbackCancelled
// and TestManagedPostgresRestoreSwitch two each (a database and its restored
// copy), TestStatelessAgent and the Data API journey one each.
const pgJourneysDatabases = 10

// pgSwitchWait bounds a rollback that restores the database: the restore,
// the drain (at most ten minutes) and the switch.
const pgSwitchWait = 30 * time.Minute

// TestManagedPostgresRollbackRestore is the restore-and-switch journey
// (#6146 PG-03, ADR-20261023181931). v2's release command deletes every
// row; `gregale rollback --restore-databases` undoes it by restoring the
// database to the moment that release command started and moving the app
// back to v1 on the restored copy. The original database keeps the write
// made after the bad release. The journey reports the time from the
// rollback to the first read on the copy and checks that no row written
// before the bad release is lost.
func TestManagedPostgresRollbackRestore(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &postgresJourney{tg: tg, bindings: map[string]string{}}
	j.available(t)
	hidden := hiddenCapabilities(t, tg)
	skipHidden(t, hidden, "database-rollbacks")
	skipHidden(t, hidden, "release-commands")
	j.needRoomForAllJourneys(t)
	j.app = tg.app(t, "pg-rb")
	j.db = tg.slug("pg-rb")
	// The copy is purged first (cleanups run last-registered first): a
	// source cannot be deleted while a database restored from it exists.
	t.Cleanup(func() { j.purge(t, j.db) })
	t.Cleanup(func() {
		if j.restored != "" {
			j.purge(t, j.restored)
		}
	})
	s := newStory(t)
	v1, v2 := j.badRelease(s)
	s.step("rollback_restores_database", func(t *testing.T) { j.rollbackRestore(t, str(*v1, "id")) })
	s.check("restored_copy", j.restoredCopy)
	s.check("original_keeps_later_writes", func(t *testing.T) {
		j.attach(t, j.db, "ORIGINAL_DATABASE_URL")
		j.expectRows(t, "ORIGINAL_DATABASE_URL", "after-wipe")
		j.expectRows(t, "DATABASE_URL", "first")
	})
	s.check("undone_release_refused", func(t *testing.T) {
		res := tg.run(t, time.Minute, "rollback", j.app, "--to", str(*v2, "id"), "--acknowledge-releases", "--no-wait")
		if code := res.problemCode(); res.exit == 0 || code != "rollback_target_database_restored" {
			t.Errorf("a rollback to the release the switch undid answered exit %d %s, want rollback_target_database_restored", res.exit, res.problem())
		}
	})
}

// TestManagedPostgresRollbackCancelled cancels a restore-and-switch rollback
// before it switches (#6146 PG-03, ADR-20261023181931): the app keeps
// serving the release it served, on its original database with every write,
// and the restored copy is kept for its owner to delete.
func TestManagedPostgresRollbackCancelled(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &postgresJourney{tg: tg, bindings: map[string]string{}}
	j.available(t)
	hidden := hiddenCapabilities(t, tg)
	skipHidden(t, hidden, "database-rollbacks")
	skipHidden(t, hidden, "release-commands")
	j.needRoomForAllJourneys(t)
	j.app = tg.app(t, "pg-rc")
	j.db = tg.slug("pg-rc")
	t.Cleanup(func() { j.purge(t, j.db) })
	t.Cleanup(func() {
		if j.restored != "" {
			j.purge(t, j.restored)
		}
	})
	s := newStory(t)
	v1, v2 := j.badRelease(s)
	var sw map[string]any
	s.step("cancel_switch", func(t *testing.T) {
		start := object(t, tg.ok(t, time.Minute, "rollback", j.app, "--to", str(*v1, "id"),
			"--restore-databases", "--acknowledge-releases", "--no-wait").stdout)
		id := str(start, "id")
		if id == "" {
			t.Fatalf("the rollback did not start a switch: %s", compact(start))
		}
		res := tg.run(t, pgSwitchWait+5*time.Minute, "rollback", "status", j.app, id, "--cancel", "--wait", "--timeout", pgSwitchWait.String())
		if res.problemCode() == "database_switch_not_cancellable" {
			t.Skipf("switch %s reached switching before the cancel landed: %s", id, res.problem())
		}
		sw = object(t, res.stdout)
		// target_name is chosen when the switch starts; a copy exists only once
		// the switch reserved it (target_database_id). A cancel that lands while
		// it is still restoring leaves no copy (production 2026-11-17).
		if str(sw, "target_database_id") != "" {
			j.restored = str(sw, "target_name")
		}
		if str(sw, "phase") != "cancelled" {
			t.Fatalf("the cancelled switch ended %q: %s", str(sw, "phase"), compact(sw))
		}
	})
	s.check("current_release_keeps_serving", func(t *testing.T) {
		// v2's code on the original database: the wipe stands and the
		// write after it is there.
		j.expectRows(t, "DATABASE_URL", "after-wipe")
		if live := str(sw, "from_deployment_id"); live != str(*v2, "id") {
			t.Errorf("the switch started from %s, want v2 %s", live, str(*v2, "id"))
		}
	})
	s.check("restored_copy_kept", func(t *testing.T) {
		if j.restored == "" {
			t.Skip("the switch was cancelled before it reserved a copy")
		}
		res := tg.run(t, time.Minute, "postgres", "get", j.restored)
		if res.exit != 0 {
			t.Fatalf("the cancelled switch's copy %s is gone: %s", j.restored, res.problem())
		}
	})
}

// badRelease creates the database, deploys v1 with a row, and then v2,
// whose release command deletes every row, with a write after it. It
// returns v1 and v2 as their steps fill them.
func (j *postgresJourney) badRelease(s *story) (*map[string]any, *map[string]any) {
	tg := j.tg
	v1, v2 := new(map[string]any), new(map[string]any)
	s.step("create_database", func(t *testing.T) {
		tg.ok(t, time.Minute, "postgres", "create", j.db, "--region", j.region)
		j.waitReady(t, j.db)
	})
	// v1's release command needs the migration binding, and only an app
	// that exists can be bound: the probe is deployed without one first.
	s.step("deploy_app", func(t *testing.T) {
		receipt := tg.deploy(t, j.app, "--path", postgresProbeSource(t, ""))
		j.base = strings.TrimRight(str(receipt, "app_url"), "/")
		if j.base == "" {
			j.base = tg.appURL(j.app)
		}
	})
	s.step("attach_database", func(t *testing.T) {
		j.bindings[j.db] = j.bind(t, j.db, "DATABASE_URL")
		j.bind(t, j.db, "MIGRATION_DATABASE_URL", "--access", "migration")
	})
	s.step("release_v1", func(t *testing.T) {
		*v1 = tg.deploy(t, j.app, "--path", postgresProbeSource(t, "create"), "--rollout", "immediate")
		j.firstAt = j.write(t, "DATABASE_URL", "first")
		j.expectRows(t, "DATABASE_URL", "first")
	})
	s.step("bad_release_v2", func(t *testing.T) {
		*v2 = tg.deploy(t, j.app, "--path", postgresProbeSource(t, "wipe"), "--rollout", "immediate")
		j.expectRows(t, "DATABASE_URL")
		j.write(t, "DATABASE_URL", "after-wipe")
	})
	return v1, v2
}

// rollbackRestore rolls the app back to v1 with --restore-databases and
// follows the switch to its end, then reads through the app: the copy holds
// the row written before the bad release and not the write after it.
func (j *postgresJourney) rollbackRestore(t *testing.T, v1 string) {
	start := time.Now()
	res := j.tg.ok(t, pgSwitchWait+5*time.Minute, "rollback", j.app, "--to", v1,
		"--restore-databases", "--acknowledge-releases", "--timeout", pgSwitchWait.String())
	sw := object(t, res.stdout)
	if str(sw, "phase") != "completed" || str(sw, "target_deployment_id") != v1 {
		t.Fatalf("the switch did not complete on v1: %s", compact(sw))
	}
	j.restored, j.restore = str(sw, "target_name"), str(sw, "restore_point")
	t.Logf("switch %s restored %s to %s as %s", str(sw, "id"), str(sw, "source_database_name"), j.restore, j.restored)
	if str(sw, "source_database_name") != j.db || j.restored == "" {
		t.Fatalf("the switch restored %q as %q, want %s", str(sw, "source_database_name"), j.restored, j.db)
	}
	j.expectRows(t, "DATABASE_URL", "first")
	t.Logf("metric postgres_rollback_restore_s=%.1f", time.Since(start).Seconds())
	// From the fence to the first read on the copy, by this machine's clock.
	if fenced, err := time.Parse(time.RFC3339Nano, str(sw, "fenced_at")); err == nil {
		t.Logf("metric postgres_rollback_unavailable_s=%.1f", time.Since(fenced).Seconds())
	}
}

// restoredCopy checks the database the app now runs on: restored to the
// switch's point, and an ordinary database rather than one holding the
// restore slot, whose bindings would be revoked when the slot ends
// (ADR-20261031123259).
func (j *postgresJourney) restoredCopy(t *testing.T) {
	doc := j.waitReady(t, j.restored)
	if str(doc, "restore_point_in_time") == "" {
		t.Errorf("the restored copy does not record its point in time: %s", compact(doc))
	}
	if until := str(doc, "restore_slot_until"); until != "" {
		t.Errorf("the app's database after the switch holds the restore slot until %s: %s", until, compact(doc))
	}
}

// pgJourneyDatabases is how many databases each journey that creates one
// holds at its peak. A journey missing here counts as the whole budget.
var pgJourneyDatabases = map[string]int{
	"TestManagedPostgres":                  2,
	"TestManagedPostgresRollbackRestore":   2,
	"TestManagedPostgresRollbackCancelled": 2,
	"TestManagedPostgresRestoreSwitch":     2,
	"TestManagedPostgresAppRehearsal":      2,
	"TestPostgresCustomRoles":              2,
	"TestStatelessAgent":                   1,
	"TestDataAPI":                          1,
	"TestDataAPISwitching":                 1,
	"TestDataAPIAuthLoginClone":            1,
	"TestDataAPIAgentsAndSearch":           1,
}

// pgJourneysSelected is how many databases the journeys this run selects
// hold together. Without -run every journey runs and the whole budget is
// needed; with it, only the databases of the journeys its top-level pattern
// matches, so a journey run on its own needs only its own room.
func pgJourneysSelected(t *testing.T) int {
	t.Helper()
	run := ""
	if f := flag.Lookup("test.run"); f != nil {
		run = f.Value.String()
	}
	if run == "" {
		return pgJourneysDatabases
	}
	pattern, err := regexp.Compile(strings.SplitN(run, "/", 2)[0])
	if err != nil {
		return pgJourneysDatabases
	}
	total := 0
	for name, databases := range pgJourneyDatabases {
		if pattern.MatchString(name) {
			total += databases
		}
	}
	if own := pgJourneyDatabases[t.Name()]; own == 0 {
		return pgJourneysDatabases
	}
	return min(total, pgJourneysDatabases)
}

// needRoomForAllJourneys skips a journey that would race the others for the
// account's database slots. It counts the databases the account already holds,
// not just the plan's limit: on production 2026-11-17 the owner account held 7
// of its 10, and the journeys failed with managed_postgres_quota_exceeded. It
// asks only for the room of the journeys this run selects (pgJourneysSelected),
// so one journey can run on an account that holds its own databases.
func (j *postgresJourney) needRoomForAllJourneys(t *testing.T) {
	t.Helper()
	held := 0
	for _, item := range items(object(t, j.tg.ok(t, time.Minute, "postgres", "list").stdout), "items") {
		// A deleted source kept only for its restore copies no longer counts
		// toward the limit, as the server counts it.
		keptForCopies := str(item, "state") == "deleting" && str(item, "last_error_code") == "restore_copies_remain"
		if str(item, "state") != "deleted" && !keptForCopies {
			held++
		}
	}
	need := pgJourneysSelected(t)
	if free := j.databaseLimit - held; free < need {
		t.Skipf("the PostgreSQL journeys this run selects hold up to %d databases at once; this account has %d of %d free (it holds %d)",
			need, free, j.databaseLimit, held)
	}
}
