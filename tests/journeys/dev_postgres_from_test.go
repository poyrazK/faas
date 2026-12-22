package journeys

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestDevPostgresFrom is `gregale dev --postgres-from` (ADR-20261222125255):
// a database whose previews setting is off refuses to be copied; set to copy,
// the developer environment starts with its rows, writes stay in the copy,
// and `--stop` purges the copy while the source keeps its data.
func TestDevPostgresFrom(t *testing.T) {
	tg := needs(t, tierFull, true)
	hidden := hiddenCapabilities(t, tg)
	skipHidden(t, hidden, "dev-database-copies")
	skipHidden(t, hidden, "release-commands")
	t.Parallel()
	j := &previewDatabaseJourney{postgresJourney: &postgresJourney{tg: tg, bindings: map[string]string{}}}
	j.app, j.db = tg.app(t, "pgdev"), tg.slug("pgdev")
	t.Cleanup(func() { j.purge(t, j.db) })
	name := tg.slug("devfrom")
	src := postgresProbeSource(t, "create")
	port := strconv.Itoa(freePort(t))
	proxy := "http://localhost:" + port
	stopArgs := []string{"dev", "--path", src, "--name", name, "--stop", "--yes"}
	t.Cleanup(func() { tg.run(t, 3*time.Minute, stopArgs...) })

	s := newStory(t)
	s.step("postgres_available", j.available)
	s.step("create_database", func(t *testing.T) {
		tg.ok(t, time.Minute, "postgres", "create", j.db, "--region", j.region)
		j.sourceID = str(j.waitReady(t, j.db), "id")
	})
	s.step("deploy_app", func(t *testing.T) {
		receipt := tg.deploy(t, j.app, "--path", postgresProbeSource(t, ""))
		j.base = strings.TrimRight(str(receipt, "app_url"), "/")
		if j.base == "" {
			j.base = tg.appURL(j.app)
		}
	})
	s.step("attach_database", func(t *testing.T) { j.attach(t, j.db, "DATABASE_URL") })
	s.step("migrate_production", j.migrateProduction)
	s.step("copy_refused_while_off", func(t *testing.T) {
		r := tg.run(t, 3*time.Minute, "dev", "--path", src, "--name", name, "--postgres-from", j.db, "--once", "--no-logs")
		if r.exit == 0 || !strings.Contains(string(r.stdout)+string(r.stderr), "dev_postgres_copy_not_allowed") {
			t.Fatalf("dev --postgres-from with previews off = %d: %s%s", r.exit, r.stdout, r.stderr)
		}
	})
	s.step("allow_copies", func(t *testing.T) {
		tg.ok(t, time.Minute, "postgres", "previews", "set", j.db, "copy")
	})

	var devURL string
	devRows := func(want ...string) func() (bool, string) {
		return func() (bool, string) {
			read := tg.devSend(http.MethodGet, devURL, proxy, "/notes?env=DATABASE_URL")
			if read.status != http.StatusOK {
				return false, read.String()
			}
			list, _ := field(jsonBody(t, read), "bodies").([]any)
			got := make([]string, 0, len(list))
			for _, row := range list {
				body, _ := row.(string)
				got = append(got, body)
			}
			return strings.Join(got, ",") == strings.Join(want, ","), read.String()
		}
	}
	stop := func() {}
	t.Cleanup(func() { stop() })
	s.step("dev_starts_with_production_rows", func(t *testing.T) {
		stop = tg.startDev(t, src, "dev", "--path", src, "--name", name, "--postgres-from", j.db, "--no-logs", "--ttl", "1h", "--proxy-port", port)
		eventually(t, "the developer environment serving", 15*time.Minute, 10*time.Second, func() (bool, string) {
			if devURL = tg.devSessionURL(t, name); devURL == "" {
				return false, "not listed by gregale dev list yet"
			}
			r := tg.devSend(http.MethodGet, devURL, proxy, "/healthz")
			return r.status == http.StatusOK, r.String()
		})
		eventually(t, "production's row in the copy", 5*time.Minute, 5*time.Second, devRows("production"))
	})
	s.step("writes_stay_in_the_copy", func(t *testing.T) {
		if r := tg.devSend(http.MethodPost, devURL, proxy, "/notes?env=DATABASE_URL&body=dev-row"); r.status != http.StatusOK {
			t.Fatalf("write to the copy: %s", r.String())
		}
		eventually(t, "both rows in the copy", time.Minute, 5*time.Second, devRows("production", "dev-row"))
		j.expectRows(t, "DATABASE_URL", "production")
	})
	s.step("stop_purges_the_copy", func(t *testing.T) {
		stop()
		tg.ok(t, 3*time.Minute, stopArgs...)
		eventually(t, "no copy of the source left", 5*time.Minute, 10*time.Second, func() (bool, string) {
			for _, item := range items(object(t, tg.ok(t, time.Minute, "postgres", "list").stdout), "items") {
				if str(item, "preview.source_database_id") == j.sourceID && str(item, "state") != "deleted" {
					return false, compact(item)
				}
			}
			return true, ""
		})
		j.expectRows(t, "DATABASE_URL", "production")
	})
}
