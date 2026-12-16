package journeys

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// GA inventory rows 109 and 110: switching to the Data API from another
// Postgres host (ADR-20261208120000). The journey needs the PostgreSQL server
// and client programs (initdb, pg_ctl, psql, pg_dump, pg_restore) on PATH or
// in GREGALE_E2E_PG_BIN, and skips without them: it starts a throwaway
// PostgreSQL on the runner as the "old host", so no outside database or
// credential is involved, and the source URL never leaves the runner.

// switchingSeed is the old host's schema: a Supabase-style table that
// anonymous clients read through a policy for the anon role.
const switchingSeed = `
CREATE ROLE anon NOLOGIN;
CREATE TABLE public.switch_items (id integer PRIMARY KEY, name text NOT NULL, note text);
ALTER TABLE public.switch_items ENABLE ROW LEVEL SECURITY;
CREATE POLICY anon_reads ON public.switch_items FOR SELECT TO anon USING (true);
INSERT INTO public.switch_items VALUES (1, 'one', NULL), (2, 'two', ''), (3, 'three', 'a "quoted" note');
`

// dataAPISwitchingJourney is the state TestDataAPISwitching's steps share.
type dataAPISwitchingJourney struct {
	api    *dataAPIJourney
	bin    string
	source string // postgres:// URL of the throwaway old host
	state  string // the move's state file
	key    string // the API's publishable key
	// outer is the journey's own test: the old host must outlive the
	// step that starts it, so its directory and stop hook belong here.
	outer *testing.T
}

// TestDataAPISwitching moves a database from another Postgres host into a new
// Data API and keeps using it the way a supabase-js app does: copy the
// schema, policy and rows with data-api move, verify the copy, read it
// anonymously with the publishable key, merge a row written to the old host
// after the copy (--since) and verify again, then bulk-import a CSV file into
// the moved table.
func TestDataAPISwitching(t *testing.T) {
	tg := needs(t, tierFull, true)
	bin, err := switchingPGBin()
	if err != nil {
		t.Skip(err.Error())
	}
	t.Parallel()
	j := &dataAPISwitchingJourney{bin: bin, outer: t, api: &dataAPIJourney{tg: tg, note: "hello from run " + tg.runID}}
	j.api.app = tg.app(t, "data-switch")
	j.api.database = tg.slug("switch-db")
	j.state = filepath.Join(t.TempDir(), "move.json")
	t.Cleanup(func() { j.api.cleanupDatabase(t) })
	t.Cleanup(func() { j.api.cleanupAPI(t) })
	s := newStory(t)
	s.step("data_api_enabled", j.api.enabled)
	s.step("old_host_started", j.startSource)
	s.step("create_database", j.api.createDatabase)
	s.step("create_single_app_api", j.api.createAPI)
	s.step("move_copies_schema_policy_and_rows", j.move)
	s.check("verify_matches", j.verify)
	s.check("anonymous_read_with_publishable_key", j.anonymousRead)
	s.step("top_up_merges_later_writes", j.topUp)
	s.check("verify_matches_after_top_up", j.verify)
	s.step("csv_import", j.importCSV)
	s.step("data_api_delete", j.api.deleteAPI)
}

// switchingPGBin finds the directory holding the PostgreSQL programs.
func switchingPGBin() (string, error) {
	dir := os.Getenv("GREGALE_E2E_PG_BIN")
	var found string
	for _, tool := range []string{"initdb", "pg_ctl", "psql", "pg_dump", "pg_restore"} {
		path := tool
		if dir != "" {
			path = filepath.Join(dir, tool)
		}
		resolved, err := exec.LookPath(path)
		if err != nil {
			return "", fmt.Errorf("no %s: install the PostgreSQL programs or set GREGALE_E2E_PG_BIN", tool)
		}
		if found == "" {
			found = filepath.Dir(resolved)
		}
	}
	return found, nil
}

// startSource initialises a PostgreSQL cluster in a temp dir, listening only
// on loopback, and seeds it. The cluster lives until the journey ends, not
// the step: a step's cleanups run when the step returns.
func (j *dataAPISwitchingJourney) startSource(t *testing.T) {
	data := filepath.Join(j.outer.TempDir(), "pg")
	pgRun(t, filepath.Join(j.bin, "initdb"), "-D", data, "-U", "postgres", "--auth=trust", "-E", "UTF8", "--no-instructions")
	port := freePort(t)
	pgRun(t, filepath.Join(j.bin, "pg_ctl"), "-D", data, "-l", filepath.Join(data, "log"), "-w", "-o",
		fmt.Sprintf("-p %d -c listen_addresses=127.0.0.1 -c unix_socket_directories=''", port), "start")
	j.outer.Cleanup(func() {
		_ = exec.Command(filepath.Join(j.bin, "pg_ctl"), "-D", data, "-m", "immediate", "stop").Run()
	})
	j.source = fmt.Sprintf("postgres://postgres@127.0.0.1:%d/postgres", port)
	j.sql(t, switchingSeed)
}

func (j *dataAPISwitchingJourney) sql(t *testing.T, sql string) {
	t.Helper()
	pgRun(t, filepath.Join(j.bin, "psql"), "-v", "ON_ERROR_STOP=1", "-q", "-d", j.source, "-c", sql)
}

func (j *dataAPISwitchingJourney) moveArgs(extra ...string) []string {
	return append([]string{"data-api", "move", "postgres", j.api.app, "--pg-bin", j.bin}, extra...)
}

func (j *dataAPISwitchingJourney) runMove(t *testing.T, extra ...string) cliResult {
	t.Helper()
	return j.api.tg.runWithEnv(t, []string{"GREGALE_MOVE_SOURCE_URL=" + j.source}, 20*time.Minute, j.moveArgs(extra...)...)
}

func (j *dataAPISwitchingJourney) move(t *testing.T) {
	res := j.runMove(t, "--state", j.state)
	if res.exit != 0 {
		t.Fatalf("data-api move: %s", res.problem())
	}
	doc := object(t, res.stdout)
	if str(doc, "mode") != "copy" || str(doc, "rows") != "3" || str(doc, "policies") != "1" {
		t.Fatalf("move receipt = %s, want 3 rows and 1 policy", compact(doc))
	}
	// The API already allows anonymous reads of api.journey_notes, and the
	// stored list cannot be read back, so the move keeps it and names the
	// anon-readable table to add (ADR-20261208120000 amendment 2).
	if !strings.Contains(compact(field(doc, "problems")), "public-read allowlist") || !strings.Contains(compact(field(doc, "problems")), "api.switch_items") {
		t.Fatalf("the move should list api.switch_items for the public-read allowlist: %s", compact(doc))
	}
	j.api.tg.ok(t, 10*time.Minute, "data-api", "configure", j.api.app, "--public-read", "api.journey_notes,api.switch_items")
}

func (j *dataAPISwitchingJourney) verify(t *testing.T) {
	res := j.runMove(t, "--verify", "--state", j.state)
	doc := object(t, res.stdout)
	if res.exit != 0 || str(doc, "match") != "true" {
		t.Fatalf("data-api move --verify (exit %d): %s %s", res.exit, compact(field(doc, "checks")), res.problem())
	}
}

// anonymousRead reads the moved table the way supabase-js does: the
// publishable key as apikey, no user token. The old host's policy for anon
// decides the rows.
func (j *dataAPISwitchingJourney) anonymousRead(t *testing.T) {
	doc := object(t, j.api.tg.ok(t, time.Minute, "data-api", "keys", j.api.app).stdout)
	if j.key = str(doc, "publishable_key"); j.key == "" {
		t.Fatalf("data-api keys gave no publishable key: %s", compact(doc))
	}
	rows := j.readItems(t, 3)
	if rows[1]["note"] != "" || rows[0]["note"] != nil || rows[2]["note"] != `a "quoted" note` {
		t.Errorf("notes did not survive the move: %v", rows)
	}
}

// readItems waits until the API serves want rows of api.switch_items.
func (j *dataAPISwitchingJourney) readItems(t *testing.T, want int) []map[string]any {
	t.Helper()
	url := j.api.tg.appURL(j.api.app) + "/rest/v1/switch_items?select=id,name,note&order=id"
	var rows []map[string]any
	eventually(t, fmt.Sprintf("%d rows of api.switch_items", want), 3*time.Minute, 10*time.Second, func() (bool, string) {
		r := send(http.MethodGet, url, map[string]string{"apikey": j.key}, nil)
		if r.status != http.StatusOK {
			return false, r.String()
		}
		rows = nil
		if err := json.Unmarshal(r.body, &rows); err != nil {
			return false, r.String()
		}
		return len(rows) == want, r.String()
	})
	return rows
}

// topUp writes to the old host after the copy, sees verify report it, and
// merges it with --since.
func (j *dataAPISwitchingJourney) topUp(t *testing.T) {
	j.sql(t, "INSERT INTO public.switch_items VALUES (4, 'four', 'written after the copy'); UPDATE public.switch_items SET name = 'TWO' WHERE id = 2")
	if res := j.runMove(t, "--verify", "--state", j.state); res.exit == 0 {
		t.Errorf("verify passed although the old host changed after the copy: %s", res.stdout)
	}
	res := j.runMove(t, "--since", j.state)
	doc := object(t, res.stdout)
	if res.exit != 0 || !strings.Contains(compact(field(doc, "merged")), "switch_items") {
		t.Fatalf("data-api move --since (exit %d): %s %s", res.exit, compact(doc), res.problem())
	}
	rows := j.readItems(t, 4)
	if rows[1]["name"] != "TWO" {
		t.Errorf("the update was not merged: %v", rows[1])
	}
}

// importCSV loads rows with an empty string and an empty field (NULL).
func (j *dataAPISwitchingJourney) importCSV(t *testing.T) {
	file := filepath.Join(t.TempDir(), "items.csv")
	if err := os.WriteFile(file, []byte("id,name,note\n10,ten,\"\"\n11,eleven,\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := object(t, j.api.tg.ok(t, 10*time.Minute, "data-api", "import", j.api.app, "api.switch_items", file).stdout)
	if str(doc, "rows") != "2" || str(doc, "complete") != "true" {
		t.Fatalf("import receipt = %s, want 2 rows, complete", compact(doc))
	}
	rows := j.readItems(t, 6)
	if rows[4]["note"] != "" || rows[5]["note"] != nil {
		t.Errorf(`imported notes = %v, %v; want "" and null`, rows[4]["note"], rows[5]["note"])
	}
}

func pgRun(t *testing.T, name string, args ...string) {
	t.Helper()
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s %s: %v: %s", filepath.Base(name), strings.Join(args, " "), err, tail(string(out), 2000))
	}
}
