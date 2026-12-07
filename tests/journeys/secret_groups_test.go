// adr: 20261130214124
package journeys

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestSecretGroups covers account secret groups (ADR-20261130214124): a
// group linked to an app reaches it, a rotation with --restart delivers the
// new value, history lists earlier values without printing them, and
// `rotate --undo` brings the previous value back everywhere.
func TestSecretGroups(t *testing.T) {
	tg := needs(t, tierSmoke, true)
	t.Parallel()
	group := tg.slug("grp")
	probe := tg.run(t, time.Minute, "secret-group", "list")
	if msg := strings.ToLower(probe.problem()); probe.exit != 0 && strings.Contains(msg, "unknown") && strings.Contains(msg, "command") {
		t.Skip("this CLI has no `secret-group` (a release before ADR-20261130214124)")
	}
	slug, base := tg.deployProbe(t, "groups")
	const key = "E2E_GROUP_KEY"
	first, second := randomHex(t, 32), randomHex(t, 32)
	tg.addSensitive(first)
	tg.addSensitive(second)
	t.Cleanup(func() {
		if tg.keep && t.Failed() {
			return
		}
		if res := tg.run(t, time.Minute, "secret-group", "delete", group, "--unlink", "--yes"); res.exit != 0 && res.problemCode() != "not_found" {
			t.Logf("warning: cleanup secret-group delete %s: %s", group, tg.redact(res.problem()))
		}
	})
	sees := func(t *testing.T, value string) {
		t.Helper()
		sum := sha256.Sum256([]byte(value))
		want := hex.EncodeToString(sum[:])
		eventually(t, "group value delivered to the app", 3*time.Minute, 3*time.Second, func() (bool, string) {
			r := get(base + "/env?key=" + key)
			if r.status != http.StatusOK {
				return false, r.String()
			}
			doc := jsonBody(t, r)
			return str(doc, "sha256") == want, "app sees " + compact(doc)
		})
	}
	s := newStory(t)

	if !s.step("create_and_link", func(t *testing.T) {
		tg.ok(t, time.Minute, "secret-group", "create", group)
		if res := tg.execStdin(t, key+"="+first+"\n", time.Minute, "secret-group", "set", group, "--from-stdin"); res.exit != 0 {
			t.Fatalf("secret-group set = exit %d, %s", res.exit, tg.redact(res.problem()))
		}
		tg.ok(t, time.Minute, "secret-group", "link", group, "--app", slug)
	}) {
		return
	}
	s.step("first_value_delivered", func(t *testing.T) {
		tg.ok(t, 12*time.Minute, "app", slug, "restart", "--fresh", "--wait", "--timeout", "10m")
		sees(t, first)
	})
	s.step("rotate_restart", func(t *testing.T) {
		res := tg.execStdin(t, key+"="+second+"\n", 5*time.Minute, "secret-group", "rotate", group, "--from-stdin", "--restart")
		if res.exit != 0 {
			t.Fatalf("secret-group rotate --restart = exit %d, %s", res.exit, tg.redact(res.problem()))
		}
		if !strings.Contains(string(res.stdout), slug) {
			t.Errorf("rotate receipt does not name %s: %s", slug, tail(tg.redact(string(res.stdout)), 400))
		}
		sees(t, second)
	})
	s.check("history_hides_values", func(t *testing.T) {
		// --json: a CLI whose saved preference is JSON prints JSON either way.
		res := tg.ok(t, time.Minute, "secret-group", "history", group, key, "--json")
		out := string(res.stdout)
		doc := object(t, res.stdout)
		versions, _ := doc["versions"].([]any)
		if num(doc, "current.version") != 2 || len(versions) == 0 || num(versions[0], "version") != 1 {
			t.Errorf("history does not list v1 under current v2: %s", tail(tg.redact(out), 400))
		}
		if strings.Contains(out, first) || strings.Contains(out, second) {
			t.Errorf("secret-group history printed a value")
		}
	})
	s.step("undo_restores_previous", func(t *testing.T) {
		tg.ok(t, 5*time.Minute, "secret-group", "rotate", group, "--undo", key, "--restart")
		sees(t, first)
	})
}
