// adr: 20261218082208
package journeys

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// Fixtures for the secret sync journeys: a Doppler config made for the
// tests (doppler:<project>/<config>) with one read and one read/write
// service token, and a 1Password item with a service account token that can
// read only its vault. See tests/journeys/README.md.
const (
	dopplerSourceEnv     = "GREGALE_E2E_DOPPLER_SOURCE"
	dopplerTokenEnv      = "GREGALE_E2E_DOPPLER_TOKEN"
	dopplerWriteTokenEnv = "GREGALE_E2E_DOPPLER_WRITE_TOKEN"
	onePasswordSourceEnv = "GREGALE_E2E_ONEPASSWORD_SOURCE"
	onePasswordTokenEnv  = "GREGALE_E2E_ONEPASSWORD_TOKEN"
)

// dopplerConfig edits the fixture config the way a person would in Doppler.
// Gregale itself only ever gets the read token.
type dopplerConfig struct {
	base, project, config, token string
}

func newDopplerConfig(source, token string) (dopplerConfig, error) {
	project, config, ok := strings.Cut(strings.TrimPrefix(source, "doppler:"), "/")
	if !strings.HasPrefix(source, "doppler:") || !ok || project == "" || config == "" {
		return dopplerConfig{}, fmt.Errorf("%s must be doppler:<project>/<config>", dopplerSourceEnv)
	}
	return dopplerConfig{base: "https://api.doppler.com", project: project, config: config, token: token}, nil
}

// set writes keys and leaves every other key of the config alone.
func (d dopplerConfig) set(values map[string]string) error {
	body, err := json.Marshal(map[string]any{"project": d.project, "config": d.config, "secrets": values})
	if err != nil {
		return err
	}
	return d.call(http.MethodPost, "/v3/configs/config/secrets", body)
}

func (d dopplerConfig) remove(key string) error {
	query := url.Values{"project": {d.project}, "config": {d.config}, "name": {key}}
	return d.call(http.MethodDelete, "/v3/configs/config/secret?"+query.Encode(), nil)
}

// call never reports the response body: Doppler answers a write with the
// config's values.
func (d dopplerConfig) call(method, path string, body []byte) error {
	r := send(method, d.base+path, map[string]string{
		"Authorization": "Bearer " + d.token, "Content-Type": "application/json", "Accept": "application/json",
	}, body)
	if r.err != nil {
		return fmt.Errorf("doppler %s: %w", method, r.err)
	}
	if r.status < 200 || r.status > 299 {
		return fmt.Errorf("doppler %s answered HTTP %d (does %s have write access?)", method, r.status, dopplerWriteTokenEnv)
	}
	return nil
}

// syncList reads a list of names (sync.keys, plan.create) from a response.
func syncList(doc map[string]any, path string) []string {
	out := []string{}
	for _, v := range asSlice(field(doc, path)) {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// syncCreate pipes the provider token to `env sync create`.
func (tg *target) syncCreate(t *testing.T, token string, args ...string) cliResult {
	t.Helper()
	return tg.execStdin(t, token+"\n", 2*time.Minute, append([]string{"env", "sync", "create"}, args...)...)
}

// syncRun runs a sync now, waiting out a scheduled run that holds it.
func (tg *target) syncRun(t *testing.T, id string) map[string]any {
	t.Helper()
	var doc map[string]any
	eventually(t, "sync run", 3*time.Minute, 5*time.Second, func() (bool, string) {
		res := tg.run(t, 2*time.Minute, "env", "sync", "run", id)
		if res.exit == 0 {
			doc = object(t, res.stdout)
			return true, ""
		}
		if res.problemCode() != "secret_sync_run_in_progress" {
			t.Fatalf("env sync run = exit %d, %s", res.exit, tg.redact(res.problem()))
		}
		return false, "another run holds the sync"
	})
	return doc
}

func (tg *target) syncGet(t *testing.T, id string) map[string]any {
	t.Helper()
	return object(t, tg.ok(t, time.Minute, "env", "sync", "get", id).stdout)
}

// syncDelete is the cleanup for a sync the journey may have deleted itself.
func (tg *target) syncDelete(t *testing.T, id string) {
	t.Helper()
	if id == "" {
		return
	}
	if res := tg.run(t, time.Minute, "env", "sync", "delete", id); res.exit != 0 && res.problemCode() != "not_found" {
		t.Logf("warning: cleanup env sync delete %s: %s", id, tg.redact(res.problem()))
	}
}

// syncedBy returns the source `env list` names for key, and whether the key
// is listed at all.
func (tg *target) syncedBy(t *testing.T, slug, key string) (source string, listed bool) {
	t.Helper()
	doc := object(t, tg.ok(t, time.Minute, "env", "list", "--app", slug).stdout)
	for _, row := range asSlice(field(doc, "secrets")) {
		if str(row, "key") == key {
			return str(row, "synced_by"), true
		}
	}
	return "", false
}

// callSyncWebhook sends the change notification Doppler sends, signed with
// secret. The body is never read for values, so its content is arbitrary.
func callSyncWebhook(hookURL, secret string) httpResult {
	body := []byte(`{"type":"config.secrets.update"}`)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return send(http.MethodPost, hookURL, map[string]string{
		"Content-Type": "application/json", "X-Doppler-Signature": "sha256=" + hex.EncodeToString(mac.Sum(nil)),
	}, body)
}

// waitSyncApplied waits for a run after before (an earlier `env sync get`)
// that changed key, and returns when it ran.
func (tg *target) waitSyncApplied(t *testing.T, id, key string, before map[string]any, timeout time.Duration) time.Time {
	t.Helper()
	var ran time.Time
	eventually(t, "the sync applied the change on its own", timeout, 10*time.Second, func() (bool, string) {
		doc := tg.syncGet(t, id)
		at := str(doc, "sync.last_run_at")
		if at == str(before, "sync.last_run_at") || !slices.Contains(syncList(doc, "sync.last_changed_keys"), key) {
			return false, tg.redact(compact(doc))
		}
		ran = syncTime(t, at)
		return true, ""
	})
	return ran
}

func syncTime(t *testing.T, value string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		t.Fatalf("time %q: %v", value, err)
	}
	return at
}

// TestSecretSync is the production gate for ongoing Doppler sync
// (ADR-20261218082208). It edits its own keys in a fixture Doppler config
// and checks that they reach a running app: at create, on a manual run,
// after a signed webhook and on the schedule. It also checks that synced
// keys refuse hand edits, that a key removed in Doppler goes, that a run
// removing every key is held, and that detach and delete keep values.
//
// Every run syncs only its own keys (--only), so runs can share the config.
func TestSecretSync(t *testing.T) {
	tg := needs(t, tierFull, true)
	source, token, writeToken := os.Getenv(dopplerSourceEnv), os.Getenv(dopplerTokenEnv), os.Getenv(dopplerWriteTokenEnv)
	if source == "" || token == "" || writeToken == "" {
		t.Skipf("needs %s, %s and %s: a Doppler config for tests and its read and read/write service tokens (see tests/journeys/README.md)",
			dopplerSourceEnv, dopplerTokenEnv, dopplerWriteTokenEnv)
	}
	t.Parallel()
	skipHidden(t, hiddenCapabilities(t, tg), "secret-sync")
	tg.addSensitive(token)
	tg.addSensitive(writeToken)
	doppler, err := newDopplerConfig(source, writeToken)
	if err != nil {
		t.Fatal(err)
	}
	prefix := "E2E_SYNC_" + strings.ToUpper(tg.runID) + "_"
	keep, rotate, drop := prefix+"KEEP", prefix+"ROTATE", prefix+"DROP"
	keys := []string{drop, keep, rotate} // sorted, as the API lists them
	only := strings.Join(keys, ",")
	fresh := func(t *testing.T) string {
		value := randomHex(t, 32)
		tg.addSensitive(value)
		return value
	}
	write := func(t *testing.T, values map[string]string) {
		t.Helper()
		if err := doppler.set(values); err != nil {
			t.Fatal(err)
		}
	}
	keepValue, rotateValue, dropValue := fresh(t), fresh(t), fresh(t)

	var id, hookURL, hookSecret string
	t.Cleanup(func() {
		for _, key := range keys {
			if err := doppler.remove(key); err != nil {
				t.Logf("cleanup: %s in Doppler: %v (fine if the journey removed it)", key, err)
			}
		}
	})
	write(t, map[string]string{keep: keepValue, rotate: rotateValue, drop: dropValue})
	slug, base := tg.deployProbe(t, "secretsync")
	t.Cleanup(func() { tg.syncDelete(t, id) })

	sees := func(t *testing.T, key, value string) {
		t.Helper()
		sum := sha256.Sum256([]byte(value))
		want := hex.EncodeToString(sum[:])
		eventually(t, key+" delivered to the app", 3*time.Minute, 3*time.Second, func() (bool, string) {
			r := get(base + "/env?key=" + key)
			if r.status != http.StatusOK {
				return false, r.String()
			}
			doc := jsonBody(t, r)
			return str(doc, "sha256") == want, "app sees " + compact(doc)
		})
	}
	s := newStory(t)

	s.check("wide_token_refused", func(t *testing.T) {
		// A Doppler personal token reaches every project; it is refused by
		// its prefix, so a made-up one is enough.
		res := tg.syncCreate(t, "dp.pt."+randomHex(t, 40), source, "--app", slug, "--dry-run")
		if res.exit == 0 || res.problemCode() != "secret_sync_token_refused" {
			t.Fatalf("create with a personal token = exit %d, %s; want secret_sync_token_refused", res.exit, tg.redact(res.problem()))
		}
	})
	s.check("other_config_refused", func(t *testing.T) {
		// The token names its own config, so another label must not stick.
		res := tg.syncCreate(t, token, source+"x", "--app", slug, "--dry-run")
		if res.exit == 0 || res.problemCode() != "secret_sync_source_unreadable" {
			t.Fatalf("create for a config the token is not for = exit %d, %s; want secret_sync_source_unreadable", res.exit, tg.redact(res.problem()))
		}
	})
	s.step("dry_run_writes_nothing", func(t *testing.T) {
		res := tg.syncCreate(t, token, source, "--app", slug, "--only", only, "--dry-run")
		if res.exit != 0 {
			t.Fatalf("env sync create --dry-run = exit %d, %s", res.exit, tg.redact(res.problem()))
		}
		if got := syncList(object(t, res.stdout), "plan.create"); !slices.Equal(got, keys) {
			t.Fatalf("dry run would create %v; want %v", got, keys)
		}
		if _, listed := tg.syncedBy(t, slug, keep); listed {
			t.Fatalf("a dry run wrote %s", keep)
		}
	})
	if !s.step("create", func(t *testing.T) {
		res := tg.syncCreate(t, token, source, "--app", slug, "--only", only, "--restart-on-change")
		if res.exit != 0 {
			t.Fatalf("env sync create = exit %d, %s", res.exit, tg.redact(res.problem()))
		}
		doc := object(t, res.stdout)
		id, hookURL, hookSecret = str(doc, "sync.id"), str(doc, "webhook.url"), str(doc, "webhook.secret")
		if hookSecret != "" {
			tg.addSensitive(hookSecret)
		}
		if id == "" || str(doc, "sync.status") != "active" || !slices.Equal(syncList(doc, "sync.keys"), keys) {
			t.Fatalf("created sync = %s; want it active with %v", tg.redact(compact(doc)), keys)
		}
		if hookURL == "" || hookSecret == "" {
			t.Fatalf("create returned no Doppler webhook: %s", tg.redact(compact(doc)))
		}
		for _, secret := range []string{token, keepValue, rotateValue, dropValue} {
			if bytes.Contains(res.stdout, []byte(secret)) {
				t.Fatal("env sync create printed the token or a value")
			}
		}
	}) {
		return
	}
	s.step("values_delivered", func(t *testing.T) {
		sees(t, keep, keepValue)
		sees(t, rotate, rotateValue)
	})
	s.check("reads_name_source_and_hide_secrets", func(t *testing.T) {
		if got, _ := tg.syncedBy(t, slug, keep); got != source {
			t.Errorf("env list: %s synced_by = %q; want %q", keep, got, source)
		}
		for _, args := range [][]string{{"env", "sync", "get", id}, {"env", "sync", "list"}, {"env", "list", "--app", slug}} {
			out := tg.ok(t, time.Minute, args...).stdout
			if !bytes.Contains(out, []byte(source)) {
				t.Errorf("%s does not name %s", strings.Join(args, " "), source)
			}
			for _, secret := range []string{token, hookSecret, keepValue, rotateValue, dropValue} {
				if bytes.Contains(out, []byte(secret)) {
					t.Errorf("%s printed a secret", strings.Join(args, " "))
				}
			}
		}
	})
	s.check("hand_edits_refused", func(t *testing.T) {
		for _, args := range [][]string{{"env", "set", "--app", slug, keep + "=by-hand"}, {"env", "unset", "--app", slug, keep}} {
			if res := tg.run(t, time.Minute, args...); res.exit == 0 || res.problemCode() != "secret_key_synced" {
				t.Errorf("env %s of a synced key = exit %d, %s; want secret_key_synced", args[1], res.exit, tg.redact(res.problem()))
			}
		}
	})
	s.step("manual_run_applies_change", func(t *testing.T) {
		rotateValue = fresh(t)
		write(t, map[string]string{rotate: rotateValue})
		tg.syncRun(t, id)
		sees(t, rotate, rotateValue)
	})
	s.check("forged_webhook_refused", func(t *testing.T) {
		if r := callSyncWebhook(hookURL, randomHex(t, 64)); r.status != http.StatusUnauthorized {
			t.Fatalf("webhook with a wrong signature = %s; want 401", r)
		}
	})
	s.step("webhook_applies_change", func(t *testing.T) {
		// A run now puts the next scheduled one a full interval away, so a
		// run before that time can only come from the webhook.
		before := tg.syncRun(t, id)
		scheduled := syncTime(t, str(before, "sync.next_run_at"))
		rotateValue = fresh(t)
		write(t, map[string]string{rotate: rotateValue})
		if r := callSyncWebhook(hookURL, hookSecret); r.status != http.StatusAccepted {
			t.Fatalf("signed webhook = %s; want 202", r)
		}
		if ran := tg.waitSyncApplied(t, id, rotate, before, 3*time.Minute); !ran.Before(scheduled) {
			t.Fatalf("the change was applied at %s, not before the scheduled run at %s", ran, scheduled)
		}
		sees(t, rotate, rotateValue)
	})
	s.check("rotated_webhook_secret_replaces_old", func(t *testing.T) {
		doc := object(t, tg.ok(t, time.Minute, "env", "sync", "webhook", id).stdout)
		next := str(doc, "webhook.secret")
		if next == "" || next == hookSecret {
			t.Fatal("env sync webhook returned no new secret")
		}
		tg.addSensitive(next)
		if r := callSyncWebhook(hookURL, hookSecret); r.status != http.StatusUnauthorized {
			t.Errorf("webhook signed with the old secret = %s; want 401", r)
		}
		if r := callSyncWebhook(str(doc, "webhook.url"), next); r.status != http.StatusAccepted {
			t.Errorf("webhook signed with the new secret = %s; want 202", r)
		}
	})
	s.check("scheduled_run_applies_change", func(t *testing.T) {
		before := tg.syncRun(t, id)
		wait := time.Until(syncTime(t, str(before, "sync.next_run_at")))
		if wait > 10*time.Minute {
			t.Skipf("the target runs syncs every %s; too long to wait for", wait.Round(time.Minute))
		}
		rotateValue = fresh(t)
		write(t, map[string]string{rotate: rotateValue})
		tg.waitSyncApplied(t, id, rotate, before, max(wait, 0)+3*time.Minute)
		sees(t, rotate, rotateValue)
	})
	s.step("key_removed_at_source_goes", func(t *testing.T) {
		if err := doppler.remove(drop); err != nil {
			t.Fatal(err)
		}
		doc := tg.syncRun(t, id)
		if got := syncList(doc, "sync.keys"); slices.Contains(got, drop) || !slices.Contains(got, keep) {
			t.Fatalf("after removing %s in Doppler the sync manages %v", drop, got)
		}
		if _, listed := tg.syncedBy(t, slug, drop); listed {
			t.Fatalf("%s is still set on the app", drop)
		}
		eventually(t, drop+" gone from the app", 3*time.Minute, 3*time.Second, func() (bool, string) {
			r := get(base + "/env?key=" + drop)
			if r.status != http.StatusOK {
				return false, r.String()
			}
			doc := jsonBody(t, r)
			return field(doc, "present") == false, "app sees " + compact(doc)
		})
	})
	s.step("detached_key_is_ordinary", func(t *testing.T) {
		tg.ok(t, time.Minute, "env", "sync", "detach", id, "--key", rotate)
		if got, listed := tg.syncedBy(t, slug, rotate); !listed || got != "" {
			t.Fatalf("detached %s: listed=%v synced_by=%q; want it kept and not synced", rotate, listed, got)
		}
		tg.ok(t, 2*time.Minute, "env", "set", "--app", slug, rotate+"=by-hand")
		doc := tg.syncRun(t, id)
		if slices.Contains(syncList(doc, "sync.keys"), rotate) {
			t.Fatalf("a run took %s back after detach: %s", rotate, tg.redact(compact(doc)))
		}
	})
	s.step("removing_every_key_is_held", func(t *testing.T) {
		if err := doppler.remove(keep); err != nil {
			t.Fatal(err)
		}
		if doc := tg.syncRun(t, id); str(doc, "sync.status") != "paused_large_removal" {
			t.Fatalf("a run removing every key = %s; want paused_large_removal", tg.redact(compact(doc)))
		}
		if _, listed := tg.syncedBy(t, slug, keep); !listed {
			t.Fatalf("the held run removed %s", keep)
		}
		write(t, map[string]string{keep: keepValue})
		if doc := tg.syncRun(t, id); str(doc, "sync.status") != "active" {
			t.Fatalf("after the key came back the sync = %s; want active", tg.redact(compact(doc)))
		}
	})
	s.step("delete_keeps_values", func(t *testing.T) {
		tg.ok(t, time.Minute, "env", "sync", "delete", id)
		if got, listed := tg.syncedBy(t, slug, keep); !listed || got != "" {
			t.Fatalf("after delete %s: listed=%v synced_by=%q; want it kept and not synced", keep, listed, got)
		}
		sees(t, keep, keepValue)
	})
}

// TestSecretSyncOnePassword syncs a 1Password item into a secret group
// (ADR-20261218082208 amendment 1). It only reads the item: a service
// account needs no write access, so changes at the source are covered by
// TestSecretSync, which shares the runner.
func TestSecretSyncOnePassword(t *testing.T) {
	tg := needs(t, tierFull, true)
	source, token := os.Getenv(onePasswordSourceEnv), os.Getenv(onePasswordTokenEnv)
	if source == "" || token == "" {
		t.Skipf("needs %s and %s: op://<vault>/<item> and a service account token that reads only that vault (see tests/journeys/README.md)",
			onePasswordSourceEnv, onePasswordTokenEnv)
	}
	t.Parallel()
	skipHidden(t, hiddenCapabilities(t, tg), "secret-sync")
	tg.addSensitive(token)
	group := tg.slug("opsync")
	var id string
	t.Cleanup(func() {
		tg.syncDelete(t, id)
		if res := tg.run(t, time.Minute, "secret-group", "delete", group, "--unlink", "--yes"); res.exit != 0 && res.problemCode() != "not_found" {
			t.Logf("warning: cleanup secret-group delete %s: %s", group, tg.redact(res.problem()))
		}
	})
	var planned []string
	s := newStory(t)

	s.step("dry_run", func(t *testing.T) {
		tg.ok(t, time.Minute, "secret-group", "create", group)
		res := tg.syncCreate(t, token, source, "--secret-group", group, "--dry-run")
		if res.exit != 0 {
			t.Fatalf("env sync create --dry-run = exit %d, %s", res.exit, tg.redact(res.problem()))
		}
		if planned = syncList(object(t, res.stdout), "plan.create"); len(planned) == 0 {
			t.Fatal("the item has no field Gregale can sync; give it a labelled field with a value")
		}
	})
	s.step("create", func(t *testing.T) {
		res := tg.syncCreate(t, token, source, "--secret-group", group)
		if res.exit != 0 {
			t.Fatalf("env sync create = exit %d, %s", res.exit, tg.redact(res.problem()))
		}
		doc := object(t, res.stdout)
		id = str(doc, "sync.id")
		got := syncList(doc, "sync.keys")
		slices.Sort(got)
		slices.Sort(planned)
		if id == "" || str(doc, "sync.status") != "active" || !slices.Equal(got, planned) {
			t.Fatalf("created sync = %s; want it active with %v", tg.redact(compact(doc)), planned)
		}
	})
	s.check("group_names_source", func(t *testing.T) {
		out := tg.ok(t, time.Minute, "secret-group", "get", group).stdout
		if !bytes.Contains(out, []byte(source)) || bytes.Contains(out, []byte(token)) {
			t.Errorf("secret-group get does not name %s, or printed the token", source)
		}
	})
	s.check("no_webhook", func(t *testing.T) {
		if res := tg.run(t, time.Minute, "env", "sync", "webhook", id); res.exit == 0 || res.problemCode() != "secret_sync_webhook_unsupported" {
			t.Errorf("env sync webhook = exit %d, %s; want secret_sync_webhook_unsupported", res.exit, tg.redact(res.problem()))
		}
	})
	s.step("delete_keeps_values", func(t *testing.T) {
		tg.ok(t, time.Minute, "env", "sync", "delete", id)
		out := tg.ok(t, time.Minute, "secret-group", "get", group).stdout
		if !bytes.Contains(out, []byte(planned[0])) || bytes.Contains(out, []byte(source)) {
			t.Errorf("after delete the group lost %s or still names %s", planned[0], source)
		}
	})
}
