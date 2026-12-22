package journeys

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestManagedPostgresAppRehearsal qualifies hosted rehearsal on an explicitly
// selected native staging target with the APID rehearsal flag enabled.
func TestManagedPostgresAppRehearsal(t *testing.T) {
	tg := needs(t, tierFull, true)
	selected := strings.TrimRight(os.Getenv("GREGALE_E2E_POSTGRES_REHEARSAL_TARGET"), "/")
	if selected == "" || selected != strings.TrimRight(tg.api, "/") {
		t.Skip("set GREGALE_E2E_POSTGRES_REHEARSAL_TARGET to the enabled native staging API")
	}
	j := &postgresJourney{tg: tg, bindings: map[string]string{}}
	j.available(t)
	j.needRoomForAllJourneys(t)
	j.app = tg.app(t, "pg-rehearsal")
	j.db = tg.slug("pg-rehearsal")
	t.Cleanup(func() { j.purge(t, j.db) })

	tg.ok(t, time.Minute, "postgres", "create", j.db, "--region", j.region)
	j.waitReady(t, j.db)
	tg.deploy(t, j.app, "--path", postgresProbeSource(t, ""))
	j.base = tg.appURL(j.app)
	j.bindings[j.db] = j.bind(t, j.db, "DATABASE_URL")
	j.bind(t, j.db, "MIGRATION_DATABASE_URL", "--access", "migration")
	tg.deploy(t, j.app, "--path", postgresProbeSource(t, "create"), "--rollout", "immediate")
	tg.ok(t, time.Minute, "env", "set", "--app", j.app, "--plain", "REHEARSAL_SOURCE_ONLY=1")
	// The retained release used by the run has already been initialized.
	tg.deploy(t, j.app, "--path", postgresProbeSource(t, ""), "--rollout", "immediate")

	before, err := time.Parse(time.RFC3339Nano, j.write(t, "DATABASE_URL", "before"))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(max(0, time.Until(before.Add(5*time.Second))))
	j.write(t, "DATABASE_URL", "after")
	j.expectRows(t, "DATABASE_URL", "before", "after")
	point := before.Add(time.Second).UTC().Format(time.RFC3339Nano)
	// The fixed response proves the private guest read the selected history,
	// used a credential without table write privileges and lacked app secrets.
	expected := fmt.Sprintf("%x", sha256.Sum256([]byte("{\"bodies\":[\"before\"],\"can_write\":false,\"inherited_config\":false}\n")))
	eventually(t, "reported restore history covers the rehearsal point", 5*time.Minute, 5*time.Second, func() (bool, string) {
		result := tg.run(t, time.Minute, "postgres", "restore-drill-plan", j.db, "--point-in-time", point)
		return result.exit == 0 && strings.Contains(string(result.stdout), "\"ready\""), result.problem()
	})

	for _, tc := range []struct {
		name, digest, status string
		exit                 int
	}{
		{"passes_with_read_only_copy", expected, "passed", 0},
		{"hash_mismatch_still_cleans_up", strings.Repeat("0", 64), "failed", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := tg.ok(t, time.Minute, "postgres", "rehearsal", "plan", j.db, "--app", j.app,
				"--scope", "default", "--point-in-time", point, "--path", "/recovery-proof", "--expect-sha256", tc.digest)
			if doc := object(t, plan.stdout); str(doc, "status") != "ready" ||
				str(doc, "execution_status") != "requires_approval" || str(doc, "admission.code") != "rehearsal_admission_ready" ||
				num(doc, "admission.app_capacity.available") < 1 {
				t.Fatalf("rehearsal plan did not confirm hosted admission for the native fixture: %s", compact(doc))
			}
			planFile := filepath.Join(t.TempDir(), "rehearsal.json")
			if err := os.WriteFile(planFile, plan.stdout, 0600); err != nil {
				t.Fatal(err)
			}
			result := tg.run(t, 30*time.Minute, "postgres", "rehearsal", "run", "--plan", planFile, "--yes", "--wait", "--timeout", "25m")
			receipt := object(t, result.stdout)
			if result.exit != tc.exit || str(receipt, "id") == "" || str(receipt, "wait_status") != "complete" ||
				str(receipt, "status") != tc.status || str(receipt, "cleanup") != "complete" ||
				num(receipt, "http_status") != http.StatusOK || field(receipt, "body_matched") != (tc.exit == 0) {
				t.Fatalf("native rehearsal exit=%d receipt=%s error=%s", result.exit, compact(receipt), result.problem())
			}
			if tc.exit != 0 && str(receipt, "failure_code") != "rehearsal_http_body_mismatch" {
				t.Fatalf("wrong checksum did not produce the expected failure: %s", compact(receipt))
			}
			evidence := tg.run(t, time.Minute, "postgres", "rehearsal", "check", j.db, "--app", j.app, "--scope", "default", "--max-age", "24h")
			check := object(t, evidence.stdout)
			if str(check, "latest_attempt.id") != str(receipt, "id") || field(check, "passed") != (tc.exit == 0) ||
				tc.exit == 0 && (evidence.exit != 0 || str(check, "evidence_run_id") != str(receipt, "id")) ||
				tc.exit != 0 && (evidence.exit != 1 || str(check, "status") != "failed" || str(check, "last_success.id") == "") {
				t.Fatalf("unexpected rehearsal evidence exit=%d receipt=%s error=%s", evidence.exit, compact(check), evidence.problem())
			}
			j.expectRows(t, "DATABASE_URL", "before", "after")
		})
	}
}
