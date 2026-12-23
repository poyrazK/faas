package journeys

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestPostgresCustomRoles is the custom Postgres roles journey (row 109,
// beta): declare a role an app switches to and a BYPASSRLS role its
// read_write logins start as, grant them from a release command, read a
// row-level-secured table through the app as each, check a restored copy
// keeps both declarations (ADR-20261116213000 amendment 3), switch the app to
// a copy without losing them (ADR-465 amendment), and delete them.
func TestPostgresCustomRoles(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &postgresJourney{tg: tg, bindings: map[string]string{}}
	hidden := hiddenCapabilities(t, tg)
	skipHidden(t, hidden, "postgres-custom-roles")
	skipHidden(t, hidden, "release-commands")
	j.app = tg.app(t, "pgroles")
	j.db, j.restored = tg.slug("pgroles"), tg.slug("pgroles-copy")
	t.Cleanup(func() { j.purge(t, j.db) })
	t.Cleanup(func() { j.purge(t, j.restored) })
	switched := tg.slug("pgroles-sw")
	t.Cleanup(func() { j.purge(t, switched) })
	s := newStory(t)
	s.step("postgres_available", j.available)
	s.step("create_database", func(t *testing.T) {
		tg.ok(t, time.Minute, "postgres", "create", j.db, "--region", j.region)
		j.waitReady(t, j.db)
	})
	s.step("declare_roles", func(t *testing.T) {
		tg.ok(t, time.Minute, "postgres", "roles", "create", j.db, "journey_user")
		tg.ok(t, time.Minute, "postgres", "roles", "create", j.db, "journey_admin",
			"--bypass-rls", "--member-of", "journey_user", "--default-for", "read_write")
		j.waitRoles(t, "journey_admin", "journey_user")
	})
	s.step("deploy_app", func(t *testing.T) {
		receipt := tg.deploy(t, j.app, "--path", postgresProbeSource(t, ""))
		j.base = strings.TrimRight(str(receipt, "app_url"), "/")
		if j.base == "" {
			j.base = tg.appURL(j.app)
		}
	})
	s.step("attach_database", func(t *testing.T) { j.attach(t, j.db, "DATABASE_URL") })
	s.step("migrate", func(t *testing.T) {
		// The release command creates the table, its policy and a function,
		// and grants the table to journey_user.
		id := j.bind(t, j.db, "MIGRATION_DATABASE_URL", "--access", "migration")
		tg.deploy(t, j.app, "--path", postgresProbeSource(t, "roles"), "--rollout", "immediate")
		j.unbind(t, j.db, id)
	})
	s.step("default_role", func(t *testing.T) {
		// read_write logins start as journey_admin, which bypasses RLS.
		j.expectRole(t, "", "journey_admin", 2)
	})
	s.step("set_role", func(t *testing.T) {
		// SET LOCAL ROLE journey_user: the policy shows alice's row only,
		// and the role runs the schema owner's function.
		j.expectRole(t, "journey_user", "journey_user", 1)
	})
	s.step("restored_copy_keeps_roles", func(t *testing.T) {
		// A copy carries its source's declarations and settles them itself.
		point := time.Now().Add(-10 * time.Second).UTC().Format(time.RFC3339Nano)
		tg.ok(t, time.Minute, "postgres", "restore", j.db, "--name", j.restored, "--point-in-time", point)
		j.waitReady(t, j.restored)
		j.waitRolesOn(t, j.restored, "journey_admin", "journey_user")
		j.purgeNow(t, j.restored)
	})
	s.step("switch_keeps_roles", func(t *testing.T) {
		skipHidden(t, hidden, "database-rollbacks")
		if j.databaseLimit < 2 {
			t.Skipf("a switch's copy counts toward the plan's database limit, and this plan allows %d", j.databaseLimit)
		}
		j.switchKeepsRoles(t, switched)
	})
	s.step("delete_roles", func(t *testing.T) {
		j.detach(t, j.db)
		tg.ok(t, time.Minute, "postgres", "roles", "delete", j.db, "journey_admin", "--yes")
		tg.ok(t, time.Minute, "postgres", "roles", "delete", j.db, "journey_user", "--yes")
		j.waitRoles(t)
	})
	s.step("purge", func(t *testing.T) { j.purgeNow(t, j.db) })
}

// pgSwitchRoomWait is how long a switch waits for the account to have room
// for its copy.
const pgSwitchRoomWait = 10 * time.Minute

// switchKeepsRoles moves the app to a restored copy with `restore --switch`
// and reads through it as both roles. Before activating, the switch verifies
// the copy's staged logins: here a read_write login that starts as the
// BYPASSRLS default role, and a migration login. The probe refused logins
// with custom roles until #9110, so such an app's switch never completed. The
// copy is purged again, because its source cannot be deleted before it.
func (j *postgresJourney) switchKeepsRoles(t *testing.T, copyName string) {
	t.Helper()
	migration := j.bind(t, j.db, "MIGRATION_DATABASE_URL", "--access", "migration")
	point := time.Now().Add(-10 * time.Second).UTC().Format(time.RFC3339Nano)
	args := []string{"postgres", "restore", j.db, "--name", copyName, "--point-in-time", point,
		"--switch", j.app, "--yes", "--timeout", pgSwitchWait.String()}
	res := j.tg.run(t, pgSwitchWait+5*time.Minute, args...)
	// The copy cannot use the restore slot, and a full run's journeys may hold
	// every database the plan allows. The refusal creates nothing, so wait for
	// one of them to finish.
	for deadline := time.Now().Add(pgSwitchRoomWait); res.problemCode() == "managed_postgres_quota_exceeded"; {
		if time.Now().After(deadline) {
			j.unbind(t, j.db, migration)
			t.Skipf("no free database for the switch's copy after %s: %s", pgSwitchRoomWait, res.problem())
		}
		time.Sleep(30 * time.Second)
		res = j.tg.run(t, pgSwitchWait+5*time.Minute, args...)
	}
	if res.exit != 0 {
		t.Fatalf("restore --switch exited %d: %s", res.exit, res.problem())
	}
	sw := object(t, res.stdout)
	if str(sw, "phase") != "completed" || str(sw, "target_name") != copyName {
		t.Fatalf("the switch did not complete onto %s: %s", copyName, compact(sw))
	}
	j.waitRolesOn(t, copyName, "journey_admin", "journey_user")
	j.expectRole(t, "", "journey_admin", 2)
	j.expectRole(t, "journey_user", "journey_user", 1)
	moved := j.liveBindings(t, copyName)
	if len(moved) != 2 {
		t.Fatalf("%s has %d bindings after the switch, want DATABASE_URL and MIGRATION_DATABASE_URL", copyName, len(moved))
	}
	for _, name := range []string{copyName, j.db} {
		for _, id := range j.liveBindings(t, name) {
			j.unbind(t, name, id)
		}
	}
	delete(j.bindings, j.db)
	j.purgeNow(t, copyName)
}

// waitRoles waits until the database's custom roles are exactly want, all
// ready.
func (j *postgresJourney) waitRoles(t *testing.T, want ...string) {
	t.Helper()
	j.waitRolesOn(t, j.db, want...)
}

// waitRolesOn waits until database's custom roles are exactly want, all
// ready.
func (j *postgresJourney) waitRolesOn(t *testing.T, database string, want ...string) {
	t.Helper()
	eventually(t, "custom roles applied on "+database, 5*time.Minute, 5*time.Second, func() (bool, string) {
		list := object(t, j.tg.ok(t, time.Minute, "postgres", "roles", "list", database).stdout)
		items, _ := field(list, "items").([]any)
		if len(items) != len(want) {
			return false, compact(list)
		}
		for _, item := range items {
			if str(item, "state") != "ready" || !slices.Contains(want, str(item, "name")) {
				return false, compact(list)
			}
		}
		return true, ""
	})
}

// expectRole reads /roles as role ("" for the login's default) and checks
// the session's role, the function's answer and the rows visible to alice.
func (j *postgresJourney) expectRole(t *testing.T, role, wantUser string, wantRows int) {
	t.Helper()
	target := j.base + "/roles"
	if role != "" {
		target += "?role=" + role
	}
	var last httpResult
	eventually(t, "GET /roles "+role, 3*time.Minute, 5*time.Second, func() (bool, string) {
		last = send(http.MethodGet, target, nil, nil)
		return last.err == nil && last.status == http.StatusOK, last.String()
	})
	doc := jsonBody(t, last)
	if str(doc, "current_user") != wantUser || str(doc, "whoami") != wantUser || int(num(doc, "rows")) != wantRows {
		t.Fatalf("/roles as %q answered %s, want user %s and %d rows", role, compact(doc), wantUser, wantRows)
	}
}
