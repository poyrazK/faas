package journeys

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestServeAndObserve serves, streams and observes the shared probe app:
// HTTP, server-sent events, runtime and HTTP request logs, and metrics
// (inventory rows 2, 3, 64, 118, 121).
func TestServeAndObserve(t *testing.T) {
	tg := needs(t, tierSmoke, true)
	t.Parallel()
	slug, base := tg.sharedProbe(t)
	s := newStory(t)

	s.step("serve", func(t *testing.T) {
		expectVersion(t, base, "v1", time.Minute)
		if r := get(base + "/healthz"); r.status != http.StatusOK {
			t.Fatalf("GET /healthz: %s", r)
		}
	})
	s.check("server_sent_events", func(t *testing.T) {
		r := fetch(http.MethodGet, base+"/sse", map[string]string{"Accept": "text/event-stream"})
		if r.status != http.StatusOK || !strings.HasPrefix(r.header.Get("Content-Type"), "text/event-stream") ||
			!strings.Contains(string(r.body), "data: tick 3") {
			t.Fatalf("GET /sse: %s (content-type %q)", r, r.header.Get("Content-Type"))
		}
	})
	marker := "m-" + tg.runID + "-" + randomHex(t, 8)
	s.check("runtime_logs", func(t *testing.T) {
		if r := get(base + "/log?marker=" + marker); r.status != http.StatusOK {
			t.Fatalf("GET /log: %s", r)
		}
		eventually(t, "log line in `gregale logs`", 3*time.Minute, 5*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "logs", slug, "--grep", marker, "--since", "15m")
			if res.exit != 0 {
				return false, res.problem()
			}
			return strings.Contains(string(res.stdout), marker), "marker not in output: " + tail(string(res.stdout), 300)
		})
	})
	s.check("deployment_log_explanation", func(t *testing.T) {
		if r := get(base + "/healthz"); r.status != http.StatusOK {
			t.Fatalf("GET /healthz: %s", r)
		}
		res := tg.run(t, time.Minute, "logs", slug, "--deployment", tg.sharedDeployID, "--explain", "--json")
		var report struct {
			Type          string `json:"type"`
			App           string `json:"app_slug"`
			Deployment    string `json:"deployment_id"`
			Complete      bool   `json:"complete"`
			ReadErrorCode string `json:"read_error_code"`
		}
		if err := json.Unmarshal(res.stdout, &report); err != nil {
			t.Fatal(err)
		}
		if report.ReadErrorCode == "plan_deployment_filter_not_allowed" {
			t.Skip("deployment-filtered runtime logs require Hobby or above")
		}
		if (res.exit != 0 && res.exit != 3) || report.Type != "explanation" || report.App != slug || report.Deployment != tg.sharedDeployID || report.Complete != (res.exit == 0) {
			t.Fatalf("deployment explanation has inconsistent coverage: %s", res.problem())
		}
	})
	s.check("http_request_logs", func(t *testing.T) {
		eventually(t, "request in `gregale logs --source http`", 3*time.Minute, 5*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "logs", slug, "--source", "http", "--since", "15m", "--limit", "50")
			// HTTP request logs belong to the production debugger (ADR-127).
			// While it is not released for the account, the CLI says so
			// instead of failing; that is the documented answer (#5709).
			if res.exit != 0 && strings.Contains(string(res.stderr), "part of the production debugger") {
				t.Skip("the production debugger is not released for this account: " + res.problem())
			}
			if res.exit != 0 {
				return false, res.problem()
			}
			return strings.Contains(string(res.stdout), "/log"), "no /log request in output: " + tail(string(res.stdout), 300)
		})
	})
	if tg.tier == tierFull {
		s.check("metrics", func(t *testing.T) {
			res := tg.ok(t, time.Minute, "metric", slug, "--range", "15m")
			if len(objects(t, res.stdout)) == 0 {
				t.Fatal("gregale metrics printed nothing")
			}
		})
	}
}

// TestCronDelivery runs a cron on the shared probe app by hand and on its
// schedule, and checks both reach the app; the manual run is followed to
// its outcome, since `crons run` alone exits 0 once the run is queued. The
// trigger inventory must send cron users to the cron commands rather than
// answer an empty list (inventory row 92, issue #2757).
func TestCronDelivery(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	jt := t
	slug, base := tg.sharedProbe(t)
	hits := func(t *testing.T) (float64, string) {
		r := get(base + "/cron-hits")
		if r.status != http.StatusOK {
			return -1, r.String()
		}
		doc := jsonBody(t, r)
		return num(doc, "hits"), "app counted " + compact(doc)
	}
	s := newStory(t)
	var id string
	var seen float64

	s.step("create", func(t *testing.T) {
		created := object(t, tg.ok(t, 2*time.Minute, "cron", "create", "--app", slug,
			"--schedule", "0 0 1 1 *", "--path", "/cron").stdout)
		id = str(created, "id")
		if id == "" {
			t.Fatalf("crons add printed no id: %s", compact(created))
		}
		jt.Cleanup(func() { tg.run(jt, time.Minute, "cron", "delete", id) })
		seen, _ = hits(t)
	})
	s.step("manual_run", func(t *testing.T) {
		queued := object(t, tg.ok(t, 2*time.Minute, "cron", "run", id, "--json").stdout)
		request := str(queued, "request_id")
		if request == "" {
			t.Fatalf("crons run printed no request id: %s", compact(queued))
		}
		followed := tg.run(t, 4*time.Minute, "cron", "fire-now", request, "--wait", "--timeout", "3m", "--json")
		receipt := object(t, followed.stdout)
		if followed.exit != 0 || str(receipt, "wait_result") != "succeeded" {
			t.Fatalf("manual run did not succeed (exit %d): %s", followed.exit, compact(receipt))
		}
		before := seen
		eventually(t, "manual cron run reaches the app", 2*time.Minute, 3*time.Second, func() (bool, string) {
			n, why := hits(t)
			seen = n
			return n >= before+1, why
		})
	})
	s.check("scheduled_fire", func(t *testing.T) {
		tg.ok(t, 2*time.Minute, "cron", "update", id, "--schedule", "* * * * *")
		before := seen
		eventually(t, "a scheduled cron fire reaches the app", 3*time.Minute, 5*time.Second, func() (bool, string) {
			n, why := hits(t)
			return n >= before+1, why
		})
		runs := tg.run(t, time.Minute, "cron", "runs", id)
		t.Logf("crons runs: %s", tail(string(runs.stdout), 600))
	})
	s.check("trigger_inventory", func(t *testing.T) {
		// With event triggers hidden the CLI has no trigger command at all,
		// so there is no inventory to send cron users away from.
		skipHidden(t, hiddenCapabilities(t, tg), "event-triggers")
		res := tg.run(t, time.Minute, "trigger", "list", "--app", slug, "--kind", "cron")
		out := string(res.stdout) + string(res.stderr)
		// The CLI hides `triggers` from accounts the capability is not
		// released to; crons are then outside any trigger inventory anyway.
		if res.exit != 0 && strings.Contains(out, "unknown command") && strings.Contains(out, "triggers list") {
			t.Skip("gregale triggers is not released to this account")
		}
		if res.exit == 0 || !strings.Contains(out, "cron list") && !strings.Contains(out, "/v1/crons") {
			t.Fatalf("triggers list --kind cron (exit %d) did not point at the cron commands: %s", res.exit, tail(out, 400))
		}
	})
}

// TestSecrets seals a secret, delivers it with a restart and checks the
// app sees it while no CLI listing prints its value (rows 60, 61).
func TestSecrets(t *testing.T) {
	tg := needs(t, tierSmoke, true)
	t.Parallel()
	slug, base := tg.deployProbe(t, "secrets")
	value := randomHex(t, 32)
	sum := sha256.Sum256([]byte(value))
	want := hex.EncodeToString(sum[:])
	s := newStory(t)

	s.step("set_and_deliver", func(t *testing.T) {
		tg.ok(t, 5*time.Minute, "env", "set", "--app", slug, "E2E_SECRET="+value, "--restart")
		eventually(t, "secret delivered to the app", 3*time.Minute, 3*time.Second, func() (bool, string) {
			r := get(base + "/env?key=E2E_SECRET")
			if r.status != http.StatusOK {
				return false, r.String()
			}
			doc := jsonBody(t, r)
			return str(doc, "sha256") == want, "app sees " + compact(doc)
		})
	})
	s.check("list_hides_value", func(t *testing.T) {
		listed := tg.ok(t, time.Minute, "env", "list", "--app", slug)
		if !strings.Contains(string(listed.stdout), "E2E_SECRET") {
			t.Errorf("secrets list does not show E2E_SECRET: %s", tail(string(listed.stdout), 300))
		}
		if strings.Contains(string(listed.stdout), value) {
			t.Errorf("secrets list printed the secret value")
		}
	})
	// A sealed key with lower-case letters (ADR-20261128195037) reaches the
	// app under its exact name. A platform that has not switched on
	// mixed_case_secret_keys_enabled refuses new ones; that is a skip.
	s.step("mixed_case_key_delivered", func(t *testing.T) {
		const key = "E2E_mixedSecret"
		mixed := randomHex(t, 32)
		tg.addSensitive(mixed)
		res := tg.run(t, 5*time.Minute, "env", "set", "--app", slug, key+"="+mixed, "--restart")
		if res.exit != 0 && strings.Contains(res.problem(), "not enabled on this platform") {
			t.Skip("lower-case sealed keys are not enabled on this platform")
		}
		if res.exit != 0 {
			t.Fatalf("env set %s = exit %d, %s", key, res.exit, tg.redact(res.problem()))
		}
		sum := sha256.Sum256([]byte(mixed))
		wantMixed := hex.EncodeToString(sum[:])
		eventually(t, "lower-case sealed key delivered to the app", 3*time.Minute, 3*time.Second, func() (bool, string) {
			r := get(base + "/env?key=" + key)
			if r.status != http.StatusOK {
				return false, r.String()
			}
			doc := jsonBody(t, r)
			return str(doc, "sha256") == wantMixed, "app sees " + compact(doc)
		})
	})
	if tg.tier == tierFull {
		s.check("env_history", func(t *testing.T) {
			res := tg.ok(t, time.Minute, "env", "history", "--app", slug)
			if !strings.Contains(string(res.stdout), "E2E_SECRET") {
				t.Errorf("env history does not mention E2E_SECRET: %s", tail(string(res.stdout), 400))
			}
			if strings.Contains(string(res.stdout), value) {
				t.Errorf("env history printed the secret value")
			}
		})
		s.check("version_purge", func(t *testing.T) {
			// ADR-20261128195037 amendment 2026-12-07: `env version purge`
			// destroys a key's earlier values and keeps the live one, so
			// rotate --undo has nothing left to restore.
			second := randomHex(t, 32)
			secondSum := sha256.Sum256([]byte(second))
			tg.ok(t, 5*time.Minute, "env", "set", "--app", slug, "E2E_SECRET="+second, "--restart")
			doc := object(t, tg.ok(t, time.Minute, "env", "version", "purge", "E2E_SECRET", "--app", slug, "--yes").stdout)
			purged := asSlice(field(doc, "purged"))
			if len(purged) != 1 || str(purged[0], "key") != "E2E_SECRET" || num(purged[0], "purged") < 1 {
				t.Fatalf("version purge = %s; want E2E_SECRET with at least one earlier value purged", compact(doc))
			}
			if strings.Contains(compact(doc), value) || strings.Contains(compact(doc), second) {
				t.Errorf("version purge printed a secret value")
			}
			if undo := tg.run(t, time.Minute, "env", "rotate", "E2E_SECRET", "--app", slug, "--undo"); undo.exit == 0 {
				t.Errorf("rotate --undo after a purge succeeded; want nothing left to restore: %s", tg.redact(tail(string(undo.stdout), 300)))
			}
			want := hex.EncodeToString(secondSum[:])
			eventually(t, "the app keeps the live value after the purge", 3*time.Minute, 3*time.Second, func() (bool, string) {
				r := get(base + "/env?key=E2E_SECRET")
				if r.status != http.StatusOK {
					return false, r.String()
				}
				got := jsonBody(t, r)
				return str(got, "sha256") == want, "app sees " + compact(got)
			})
		})
	}
}

// TestScaleToZero parks an app and wakes it by request and by command,
// checks `gregale ps` agrees, and exercises min instances and a fresh
// restart (rows 38, 42, 43, 46).
func TestScaleToZero(t *testing.T) {
	tg := needs(t, tierSmoke, true)
	t.Parallel()
	slug, base := tg.deployProbe(t, "scale")
	s := newStory(t)

	s.step("park_and_wake_on_request", func(t *testing.T) {
		tg.ok(t, 2*time.Minute, "app", "park", slug)
		waitParked(t, tg, slug)
		r := get(base + "/")
		if r.status != http.StatusOK || str(jsonBody(t, r), "version") != "v1" {
			t.Fatalf("first request after park: %s", r)
		}
		t.Logf("metric wake_first_request_ms=%d", r.elapsed.Milliseconds())
	})
	s.check("ps_shows_woken_instance", func(t *testing.T) {
		eventually(t, "`gregale ps` lists the woken instance", 30*time.Second, 2*time.Second, func() (bool, string) {
			if get(base+"/").status != http.StatusOK {
				return false, "app stopped answering"
			}
			n := liveInstances(t, tg, slug)
			return n > 0, fmt.Sprintf("app answers but ps lists %d live instance(s)", n)
		})
	})
	if tg.tier != tierFull {
		return
	}
	s.check("manual_wake", func(t *testing.T) {
		tg.ok(t, 2*time.Minute, "app", "park", slug)
		waitParked(t, tg, slug)
		tg.ok(t, 3*time.Minute, "app", "wake", slug, "--wait", "--timeout", "2m")
		eventually(t, "`gregale ps` lists the woken instance", 30*time.Second, 2*time.Second, func() (bool, string) {
			n := liveInstances(t, tg, slug)
			return n > 0, fmt.Sprintf("`wake --wait` returned but ps lists %d live instance(s)", n)
		})
	})
	s.check("min_instances", func(t *testing.T) {
		shown := object(t, tg.ok(t, time.Minute, "app", slug, "--min", "1").stdout)
		t.Cleanup(func() { tg.run(t, time.Minute, "app", slug, "--min", "0") })
		if num(shown, "min_instances") != 1 {
			t.Fatalf("--min 1 reads back as %s", compact(field(shown, "min_instances")))
		}
		eventually(t, "a warm instance under min 1", 2*time.Minute, 3*time.Second, func() (bool, string) {
			n := liveInstances(t, tg, slug)
			return n > 0, fmt.Sprintf("ps lists %d live instance(s)", n)
		})
		if back := object(t, tg.ok(t, time.Minute, "app", slug, "--min", "0").stdout); num(back, "min_instances") != 0 {
			t.Fatalf("--min 0 reads back as %s", compact(field(back, "min_instances")))
		}
	})
	s.check("fresh_restart", func(t *testing.T) {
		tg.ok(t, 12*time.Minute, "app", slug, "restart", "--fresh", "--wait", "--timeout", "10m")
		expectVersion(t, base, "v1", 2*time.Minute)
	})
}

// TestMaintenanceAndAccess turns on maintenance mode, per-app token
// authentication, basic auth and an IP allowlist, checks the edge enforces
// each, and turns them off again (row 77).
func TestMaintenanceAndAccess(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	slug, base := tg.deployProbe(t, "access")
	t.Cleanup(func() {
		tg.run(t, time.Minute, "app", slug, "--no-maintenance", "--no-require-authn", "--public-auth", "open")
	})
	s := newStory(t)

	s.check("maintenance_mode", func(t *testing.T) {
		tg.ok(t, time.Minute, "app", slug, "--maintenance")
		eventually(t, "maintenance 503", time.Minute, 2*time.Second, func() (bool, string) {
			r := get(base + "/")
			return r.status == http.StatusServiceUnavailable && strings.Contains(string(r.body), "app_maintenance_mode"), r.String()
		})
		tg.ok(t, time.Minute, "app", slug, "--no-maintenance")
		expectVersion(t, base, "v1", time.Minute)
	})
	s.check("require_authn", func(t *testing.T) {
		tg.ok(t, time.Minute, "app", slug, "--require-authn")
		eventually(t, "anonymous request refused", time.Minute, 2*time.Second, func() (bool, string) {
			r := get(base + "/")
			return r.status == http.StatusUnauthorized, r.String()
		})
		tg.ok(t, time.Minute, "app", slug, "--no-require-authn")
		expectVersion(t, base, "v1", time.Minute)
	})
	s.check("basic_auth", func(t *testing.T) {
		user, pass := "e2e", randomHex(t, 16)
		tg.ok(t, time.Minute, "app", slug, "--public-auth", "basic", "--basic-user", user, "--basic-pass", pass)
		eventually(t, "anonymous request refused", time.Minute, 2*time.Second, func() (bool, string) {
			r := get(base + "/")
			return r.status == http.StatusUnauthorized, r.String()
		})
		creds := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
		eventually(t, "basic credentials admitted", time.Minute, 2*time.Second, func() (bool, string) {
			r := fetch(http.MethodGet, base+"/", map[string]string{"Authorization": "Basic " + creds})
			return r.status == http.StatusOK, r.String()
		})
		tg.ok(t, time.Minute, "app", slug, "--public-auth", "open")
		expectVersion(t, base, "v1", time.Minute)
	})
	s.check("ip_allowlist", func(t *testing.T) {
		// TEST-NET-1 (RFC 5737) never contains this machine, so the edge
		// must refuse it; the halves of both address families must admit
		// it again (a /0 is refused as a default route).
		tg.ok(t, time.Minute, "app", slug, "--public-auth", "ip_allowlist", "--ip-allowlist", "192.0.2.0/24")
		eventually(t, "request from outside the allowlist refused", time.Minute, 2*time.Second, func() (bool, string) {
			r := get(base + "/")
			return r.status == http.StatusForbidden || r.status == http.StatusUnauthorized, r.String()
		})
		tg.ok(t, time.Minute, "app", slug, "--public-auth", "ip_allowlist",
			"--ip-allowlist", "0.0.0.0/1", "--ip-allowlist", "128.0.0.0/1",
			"--ip-allowlist", "::/1", "--ip-allowlist", "8000::/1")
		expectVersion(t, base, "v1", time.Minute)
		tg.ok(t, time.Minute, "app", slug, "--public-auth", "open")
		expectVersion(t, base, "v1", time.Minute)
	})
}

// probeImage is a digest-pinned public image with a known-good deployment
// on production (an unprivileged nginx listening on 8080).
const probeImage = "docker.io/nginxinc/nginx-unprivileged@sha256:65e3e85dbaed8ba248841d9d58a899b6197106c23cb0ff1a132b7bfe0547e4c0"

// deployProbe creates an app of its own for a journey that changes it and
// deploys probe v1, returning its slug and base URL.
func (tg *target) deployProbe(t *testing.T, name string) (slug, base string) {
	t.Helper()
	slug = tg.app(t, name)
	receipt := tg.deployVersion(t, slug, "v1")
	base = strings.TrimRight(str(receipt, "app_url"), "/")
	if base == "" {
		base = tg.appURL(slug)
	}
	return slug, base
}

// currentVersion reads the version an app serves, riding out transient
// edge errors.
func currentVersion(t *testing.T, base string) string {
	t.Helper()
	version := ""
	eventually(t, "read the serving version", time.Minute, 2*time.Second, func() (bool, string) {
		r := get(base + "/")
		if r.status != http.StatusOK {
			return false, r.String()
		}
		version = str(jsonBody(t, r), "version")
		return version != "", "no version in " + r.String()
	})
	return version
}

func expectVersion(t *testing.T, base, version string, timeout time.Duration) {
	t.Helper()
	eventually(t, "GET / serves "+version, timeout, 2*time.Second, func() (bool, string) {
		r := get(base + "/")
		if r.status != http.StatusOK {
			return false, r.String()
		}
		doc := jsonBody(t, r)
		return str(doc, "version") == version, "serving " + compact(doc)
	})
}

// liveInstances counts `gregale ps` rows in a live state. ps lists only
// live instances, so a row without a recognised state still counts.
func liveInstances(t *testing.T, tg *target, slug string) int {
	t.Helper()
	return countLiveInstances(t, tg.ok(t, time.Minute, "app", "instances", slug).stdout)
}

// countLiveInstances counts the live rows in `app instances` output.
func countLiveInstances(t *testing.T, stdout []byte) int {
	t.Helper()
	live := 0
	for _, row := range objects(t, stdout) {
		state := strings.ToLower(str(row, "state") + str(row, "status"))
		switch {
		case state == "", strings.Contains(state, "running"), strings.Contains(state, "waking"),
			strings.Contains(state, "cold_booting"), strings.Contains(state, "ready"):
			live++
		}
	}
	return live
}

func waitParked(t *testing.T, tg *target, slug string) {
	t.Helper()
	eventually(t, "no live instance after park", 2*time.Minute, 3*time.Second, func() (bool, string) {
		n := liveInstances(t, tg, slug)
		return n == 0, fmt.Sprintf("%d live instance(s)", n)
	})
}

// continuity polls a URL once a second and records every non-200 answer.
type continuity struct {
	mu      sync.Mutex
	probes  int
	failed  int
	local   int            // probes lost to this machine's DNS
	byCode  map[string]int // problem code (or HTTP status) -> count
	samples []string       // the first few failures, verbatim
	done    chan struct{}
	stopped sync.Once
	wg      sync.WaitGroup
}

func watchContinuity(target string) *continuity {
	c := &continuity{done: make(chan struct{}), byCode: map[string]int{}}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-c.done:
				return
			case <-tick.C:
				r := get(target)
				c.mu.Lock()
				c.probes++
				switch {
				case r.status == http.StatusOK:
				case localNetworkError(r):
					// The probe could not resolve the app's host: the
					// laptop's resolver, not the platform.
					c.local++
				default:
					c.failed++
					c.byCode[failureCode(r)]++
					if len(c.samples) < 5 {
						c.samples = append(c.samples, time.Now().UTC().Format("15:04:05")+" "+r.String())
					}
				}
				c.mu.Unlock()
			}
		}
	}()
	return c
}

func (c *continuity) stop() {
	c.stopped.Do(func() { close(c.done) })
	c.wg.Wait()
}

// result reports failed and total probes, failures by code, and samples.
// A nil continuity (the redeploy never started) reports nothing.
func (c *continuity) result() (failed, total int, byCode map[string]int, samples []string) {
	if c == nil {
		return 0, 0, nil, nil
	}
	c.stop()
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.failed, c.probes - c.local, c.byCode, c.samples
}

// localFailures is how many probes this machine's DNS lost; they count
// neither as failures nor toward the total.
func (c *continuity) localFailures() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.local
}

// localNetworkError reports a probe that never left this machine: its DNS
// lookup failed.
func localNetworkError(r httpResult) bool {
	if r.err == nil {
		return false
	}
	var dnsErr *net.DNSError
	return errors.As(r.err, &dnsErr)
}

// failureCode names a failed probe by its RFC 7807 code, else its status.
func failureCode(r httpResult) string {
	if r.err != nil {
		return "transport_error"
	}
	var p struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(r.body, &p) == nil && p.Code != "" {
		return p.Code
	}
	return fmt.Sprintf("http_%d", r.status)
}
