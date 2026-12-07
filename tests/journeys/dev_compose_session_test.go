package journeys

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestDevComposeDataOnlySession is `gregale dev --postgres` in a Compose
// project (ADR-20261203140817): the directory gets a developer session with
// a database and deploys nothing, and `--stop` removes both.
func TestDevComposeDataOnlySession(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	s := newStory(t)
	name := tg.slug("devcmp")
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		"compose.yaml":   "services:\n  web:\n    build: ./web\n    ports: [\"8080:8080\"]\n    depends_on: [db]\n  db:\n    image: postgres:16\n",
		"web/Dockerfile": "FROM busybox:1.36\nCMD [\"httpd\", \"-f\", \"-p\", \"8080\"]\n",
	} {
		if err := os.WriteFile(filepath.Join(src, path), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { tg.run(t, 3*time.Minute, "dev", "--path", src, "--name", name, "--stop", "--yes") })

	var database string
	if !s.step("session", func(t *testing.T) {
		tg.ok(t, 3*time.Minute, "dev", "--path", src, "--name", name, "--postgres", "--ttl", "1h")
		eventually(t, "the session listed", 2*time.Minute, 5*time.Second, func() (bool, string) {
			url := tg.devSessionURL(t, name)
			if url == "" {
				return false, "not listed by gregale dev list yet"
			}
			database = devAppSlug(t, url)
			return true, ""
		})
		eventually(t, "the session's database", 5*time.Minute, 10*time.Second, func() (bool, string) {
			for _, item := range items(object(t, tg.ok(t, time.Minute, "postgres", "list").stdout), "items") {
				if str(item, "name") == database {
					return true, ""
				}
			}
			return false, "no database " + database
		})
	}) {
		return
	}
	s.step("stop", func(t *testing.T) {
		tg.ok(t, 3*time.Minute, "dev", "--path", src, "--name", name, "--stop", "--yes")
		eventually(t, "the session and its database gone", 5*time.Minute, 10*time.Second, func() (bool, string) {
			if tg.devSessionURL(t, name) != "" {
				return false, "still listed by gregale dev list"
			}
			for _, item := range items(object(t, tg.ok(t, time.Minute, "postgres", "list").stdout), "items") {
				if str(item, "name") == database && str(item, "state") != "deleted" {
					return false, "database " + database + " is " + str(item, "state")
				}
			}
			return true, ""
		})
	})
}
