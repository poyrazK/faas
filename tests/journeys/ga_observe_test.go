package journeys

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// GA inventory section G (observability) journeys beyond the core
// lifecycle: live tail, request analytics, account metrics, the log
// archive of a parked instance, the wake timeline and per-app costs, and
// Gregale Observe: alerts and notification channels, custom metrics and
// OTLP ingest, SLOs and synthetic checks.

// TestTailAnalyticsAndMetrics follows `gregale logs --follow` while traffic flows to
// the shared probe, then reads request analytics and account metrics
// (rows 118, 121).
func TestTailAnalyticsAndMetrics(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	slug, base := tg.sharedProbe(t)
	s := newStory(t)

	s.check("tail", func(t *testing.T) {
		var wg sync.WaitGroup
		var res cliResult
		wg.Add(1)
		go func() {
			defer wg.Done()
			// The live log stream runs until interrupted; the timeout ends
			// it. `invocation watch` follows async invocations, not the
			// app's output, so it proved nothing about a log tail.
			res = tg.run(t, 45*time.Second, "logs", slug, "--follow")
		}()
		time.Sleep(5 * time.Second)
		marker := fmt.Sprintf("tail-%d", time.Now().UnixNano())
		for range 10 {
			get(base + "/log?marker=" + marker)
			time.Sleep(2 * time.Second)
		}
		wg.Wait()
		if !strings.Contains(string(res.stdout), "e2e-probe-marker "+marker) {
			t.Fatalf("gregale logs --follow did not stream the marker line logged by 10 requests: %s\n%s", res.problem(), tail(string(res.stdout), 400))
		}
		t.Logf("tail: %s", tail(string(res.stdout), 400))
	})
	s.check("request_analytics", func(t *testing.T) {
		// Non-empty JSON passed even when the pipeline counted nothing; the
		// tail step's 10 requests must show up once their minute is delivered.
		var last []byte
		eventually(t, "analytics counts the tail requests", 3*time.Minute, 10*time.Second, func() (bool, string) {
			res := tg.ok(t, time.Minute, "metric", "requests", slug, "--since", "1h", "--by", "status")
			last = res.stdout
			docs := objects(t, res.stdout)
			if len(docs) == 0 {
				return false, "gregale metric requests printed nothing"
			}
			requests, _ := docs[0]["requests"].(json.Number).Int64()
			return requests >= 10, fmt.Sprintf("requests=%d", requests)
		})
		t.Logf("analytics: %s", tail(string(last), 400))
	})
	s.check("account_metrics", func(t *testing.T) {
		res := tg.ok(t, time.Minute, "metric", "--account", "--range", "1h")
		if len(objects(t, res.stdout)) == 0 {
			t.Fatal("gregale metric --account printed nothing")
		}
	})
}

// TestRequestAnalyticsCountsExactly sends a known number of requests that
// answer a status nothing else sends (203) after a known delay, then reads
// request analytics for that status: the count must be exact (a lost or
// doubled telemetry row fails it) and the latency percentiles must fall
// between the app's delay and what the client measured end to end (a
// quantization floor or an overcounted time fails it). A few 410s and 501s
// then check the other views of the same traffic: the status filter, status
// classes, the series, the previous-period comparison, and that a quiet
// window reads complete. Row 121.
func TestRequestAnalyticsCountsExactly(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	slug, base := tg.deployProbe(t, "counts")
	const (
		n       = 30
		delayMS = 200
		status  = "203"
		gone    = 7 // requests that answer 410
		failed  = 4 // requests that answer 501
	)
	s := newStory(t)

	var slowestMS int
	// The traffic falls in [first, first+span), whole minutes.
	var first time.Time
	var span time.Duration
	s.step("traffic", func(t *testing.T) {
		// Wake the app first so a cold start is not inside the counted
		// requests' latency; the warm-up answers 200, not 203.
		if r := get(base + "/"); r.status != http.StatusOK {
			t.Fatalf("warm-up GET /: %s", r)
		}
		first = time.Now().UTC().Truncate(time.Minute)
		for i := range n {
			start := time.Now()
			r := get(fmt.Sprintf("%s/slow?ms=%d&code=%s", base, delayMS, status))
			if r.status != http.StatusNonAuthoritativeInfo {
				t.Fatalf("request %d: GET /slow: %s", i+1, r)
			}
			slowestMS = max(slowestMS, int(time.Since(start).Milliseconds()))
		}
		for code, count := range map[int]int{http.StatusGone: gone, http.StatusNotImplemented: failed} {
			for i := range count {
				if r := get(fmt.Sprintf("%s/slow?code=%d", base, code)); r.status != code {
					t.Fatalf("request %d: GET /slow answering %d: %s", i+1, code, r)
				}
			}
		}
		span = time.Now().UTC().Truncate(time.Minute).Sub(first) + 2*time.Minute
	})
	s.check("exact_count", func(t *testing.T) {
		var group map[string]any
		eventually(t, "analytics counts the 203 requests", 4*time.Minute, 10*time.Second, func() (bool, string) {
			var out string
			if group, out = statusAnalytics(t, tg, slug, status); group == nil {
				return false, "no status " + status + " group yet: " + out
			}
			got := int(num(group, "requests"))
			if got > n {
				t.Fatalf("analytics counts %d requests answering %s; the journey sent %d: %s", got, status, n, compact(group))
			}
			return got == n, fmt.Sprintf("requests=%d of %d", got, n)
		})
		// A request over a later minute could still arrive late; read once
		// more after a delivery interval so a doubled row is caught.
		time.Sleep(30 * time.Second)
		group, out := statusAnalytics(t, tg, slug, status)
		if got := int(num(group, "requests")); group == nil || got != n {
			t.Fatalf("analytics counted %d requests answering %s after settling; the journey sent %d: %s", got, status, n, out)
		}
		if errs := num(group, "error_requests"); errs != 0 {
			t.Fatalf("a %s is not an error, but analytics counts %v error requests: %s", status, errs, compact(group))
		}
		// The gateway measures from the request's arrival to the app's
		// answer: never less than the app's delay, never more than the
		// client saw end to end (plus one 10 ms latency bucket).
		for _, p := range []string{"p50_ms", "p95_ms", "p99_ms"} {
			if v := int(num(group, p)); v < delayMS || v > slowestMS+10 {
				t.Fatalf("analytics %s = %d ms; the app waited %d ms and the slowest request took %d ms at the client: %s",
					p, v, delayMS, slowestMS, compact(group))
			}
		}
		t.Logf("analytics: %s (slowest at the client %d ms)", compact(group), slowestMS)
	})
	s.check("status_filter", func(t *testing.T) {
		for _, tc := range []struct {
			filter       string
			want, errors int
		}{{status, n, 0}, {"410", gone, gone}, {"501", failed, failed}, {"5xx", failed, failed}} {
			eventually(t, "analytics filtered by "+tc.filter, 3*time.Minute, 10*time.Second, func() (bool, string) {
				doc := analyticsDoc(t, tg, slug, "--since", "1h", "--status", tc.filter)
				got, errs := int(num(doc, "requests")), int(num(doc, "error_requests"))
				if str(doc, "status") != tc.filter || got > tc.want {
					t.Fatalf("--status %s answers status %q with %d requests; the journey sent %d", tc.filter, str(doc, "status"), got, tc.want)
				}
				return got == tc.want && errs == tc.errors, fmt.Sprintf("requests=%d errors=%d, want %d and %d", got, errs, tc.want, tc.errors)
			})
		}
	})
	s.check("status_classes", func(t *testing.T) {
		doc := analyticsDoc(t, tg, slug, "--since", "1h", "--by", "status_class")
		classes := map[string]int{}
		groups, _ := field(doc, "groups").([]any)
		for _, g := range groups {
			classes[str(g, "value")] = int(num(g, "requests"))
		}
		// The warm-up is a 2xx, and a scanner can add a 404; nothing else
		// makes this app answer a 5xx.
		if classes["2xx"] <= n || classes["4xx"] < gone || classes["5xx"] != failed {
			t.Fatalf("status classes %v; the journey sent more than %d 2xx, at least %d 4xx and %d 5xx", classes, n, gone, failed)
		}
	})
	s.check("series", func(t *testing.T) {
		doc := analyticsDoc(t, tg, slug, "--series", "--since", "1h", "--status", status)
		if got := str(doc, "bucket"); got != "5m" {
			t.Fatalf("a one hour series has %q buckets, want 5m", got)
		}
		total := 0
		points, _ := field(doc, "points").([]any)
		for _, p := range points {
			total += int(num(p, "requests"))
		}
		if total != n {
			t.Fatalf("the series adds up to %d requests answering %s over %d buckets; the journey sent %d", total, status, len(points), n)
		}
	})
	// window reads [from, until) once it has passed; the traffic is over, so
	// it holds none of the journey's requests.
	window := func(t *testing.T, from, until time.Time, args ...string) map[string]any {
		t.Helper()
		if wait := time.Until(until.Add(5 * time.Second)); wait > 0 {
			time.Sleep(wait)
		}
		doc := analyticsDoc(t, tg, slug, append([]string{"--since", from.Format(time.RFC3339), "--until", until.Format(time.RFC3339), "--status", status}, args...)...)
		if got := int(num(doc, "requests")); got != 0 {
			t.Fatalf("the quiet window counts %d requests answering %s", got, status)
		}
		return doc
	}
	// Short, so a gateway restart elsewhere in the run seldom falls in it.
	s.check("completeness", func(t *testing.T) {
		from := first.Add(span)
		eventually(t, "a quiet window that reads complete", 6*time.Minute, 15*time.Second, func() (bool, string) {
			doc := window(t, from, from.Add(span))
			complete, known := field(doc, "telemetry_complete").(bool)
			return known && complete, fmt.Sprintf("complete=%v known=%v reasons=%s", complete, known, compact(field(doc, "telemetry_gaps")))
		})
	})
	// The previous period holds all of the traffic and starts before the app
	// was deployed: analytics leave out a comparison that starts in the first
	// minutes of an app's own traffic, because they cannot rule out a request
	// they missed there.
	s.check("previous_period", func(t *testing.T) {
		from := first.Add(span)
		before := deployedAt(t, tg, slug).Truncate(time.Minute).Add(-time.Minute)
		doc := window(t, from, from.Add(from.Sub(before)), "--compare")
		if got := int(num(doc, "previous.requests")); got != n {
			t.Fatalf("the previous period counts %d requests answering %s; the journey sent %d: %s (omitted %s)",
				got, status, n, compact(field(doc, "previous")), compact(field(doc, "omitted")))
		}
	})
}

// deployedAt is when the app's newest deployment was submitted. It is later
// than any wait for an app or deploy slot, and earlier than the app's traffic.
func deployedAt(t *testing.T, tg *target, slug string) time.Time {
	t.Helper()
	docs, err := tg.cliJSON("release", "list", "--app", slug, "--limit", "1")
	if err != nil || len(docs) == 0 {
		t.Fatalf("list the releases of %s: %d documents, %v", slug, len(docs), err)
	}
	created, err := time.Parse(time.RFC3339, str(field(docs[0], "items.0"), "created_at"))
	if err != nil {
		t.Fatalf("release of %s: created_at: %v", slug, err)
	}
	return created.UTC()
}

// analyticsDoc reads `gregale metric requests` for an app. It skips the check
// on a target whose CLI or API predates an option (#9262).
func analyticsDoc(t *testing.T, tg *target, slug string, args ...string) map[string]any {
	t.Helper()
	res := tg.run(t, time.Minute, append([]string{"metric", "requests", slug}, args...)...)
	if res.exit != 0 {
		msg := res.problem() + string(res.stdout)
		for _, old := range []string{"not defined: -series", "--by must be one of", "group_by must be one of"} {
			if strings.Contains(msg, old) {
				t.Skipf("this release has no `metric requests %s`", strings.Join(args, " "))
			}
		}
		t.Fatalf("metric requests %s: %s", strings.Join(args, " "), tg.redact(msg))
	}
	return object(t, res.stdout)
}

// statusAnalytics reads an app's request analytics for the last hour
// grouped by status and returns the group for one status (nil when there
// is none yet) with the tail of the output for a failure message.
func statusAnalytics(t *testing.T, tg *target, slug, status string) (map[string]any, string) {
	t.Helper()
	res := tg.ok(t, time.Minute, "metric", "requests", slug, "--since", "1h", "--by", "status")
	for _, doc := range objects(t, res.stdout) {
		groups, _ := field(doc, "groups").([]any)
		for _, g := range groups {
			if m, ok := g.(map[string]any); ok && str(m, "value") == status {
				return m, compact(m)
			}
		}
	}
	return nil, tail(string(res.stdout), 400)
}

// TestLogArchive writes a log line, parks the app and reads the line back
// from the parked instance's retained logs: first through the parked-app
// fallback of `gregale logs`, then from the durable archive (row 118).
func TestLogArchive(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	slug, base := tg.deployProbe(t, "archive")
	marker := "a-" + tg.runID + "-" + randomHex(t, 8)
	if r := get(base + "/log?marker=" + marker); r.status != http.StatusOK {
		t.Fatalf("GET /log: %s", r)
	}
	tg.ok(t, 2*time.Minute, "app", "park", slug)
	waitParked(t, tg, slug)
	s := newStory(t)

	s.check("parked_app_logs", func(t *testing.T) {
		eventually(t, "marker in a parked app's logs", 6*time.Minute, 15*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "logs", slug, "--grep", marker, "--since", "1h")
			if res.exit != 0 {
				return false, res.problem()
			}
			return strings.Contains(string(res.stdout), marker), "not yet: " + tail(string(res.stdout), 200)
		})
	})
	s.check("archive", func(t *testing.T) {
		rows := objects(t, tg.ok(t, time.Minute, "app", "instances", slug, "--all").stdout)
		if len(rows) == 0 {
			t.Fatal("ps --all lists no retained instance")
		}
		id, started := str(rows[0], "id"), str(rows[0], "started_at")
		day := time.Now().UTC().Format("2006-01-02")
		if len(started) >= 10 {
			day = started[:10]
		}
		eventually(t, "marker in the log archive", 6*time.Minute, 15*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "logs", slug, "--archive", "--instance", id, "--date", day)
			if res.exit != 0 {
				return false, res.problem()
			}
			return strings.Contains(string(res.stdout), marker), "not yet: " + tail(string(res.stdout), 200)
		})
	})
}

// TestWakeTimelineAndCosts wakes a parked app, reads the step-by-step
// timeline of that wake, and reads the app's attributed costs (rows 136,
// 140).
func TestWakeTimelineAndCosts(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	slug, base := tg.deployProbe(t, "timeline")
	s := newStory(t)

	var wakeID string
	s.step("wake", func(t *testing.T) {
		tg.ok(t, 2*time.Minute, "app", "park", slug)
		waitParked(t, tg, slug)
		r := get(base + "/")
		if r.status != http.StatusOK {
			t.Fatalf("wake request: %s", r)
		}
		wakeID = r.header.Get("x-faas-wake-id")
		eventually(t, "ps names the wake", 30*time.Second, 2*time.Second, func() (bool, string) {
			if wakeID != "" {
				return true, ""
			}
			for _, row := range objects(t, tg.ok(t, time.Minute, "app", "instances", slug).stdout) {
				wakeID = str(row, "wake_id")
			}
			return wakeID != "", "no wake_id yet"
		})
	})
	s.check("wake_timeline", func(t *testing.T) {
		eventually(t, "wake timeline has events", 2*time.Minute, 5*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "app", "wake-timeline", slug, wakeID, "--all")
			if res.exit != 0 {
				return false, res.problem()
			}
			n := len(strings.TrimSpace(string(res.stdout)))
			return n > 0, fmt.Sprintf("%d bytes", n)
		})
	})
	s.check("app_costs", func(t *testing.T) {
		res := tg.ok(t, time.Minute, "app", slug, "costs", "--json")
		doc := object(t, res.stdout)
		if len(doc) == 0 {
			t.Fatal("app costs printed an empty report")
		}
		t.Logf("costs: %s", tail(compact(doc), 400))
	})
}

// fakeSlackWebhook is a well-formed Slack incoming webhook no workspace
// owns: Slack refuses every post to it, so a journey's channel records its
// deliveries as failed without posting anywhere.
const fakeSlackWebhook = "https://hooks.slack.com/services/T00000000/B00000000/e2ejourneysnotarealhook"

// hiddenCapabilities is the account's hidden capabilities, read from
// `gregale capabilities`. A hidden capability's commands are unknown to
// the CLI and its API routes answer 404 (ADR-20261023115741), so a journey
// skips its steps instead of failing them.
func hiddenCapabilities(t *testing.T, tg *target) map[string]bool {
	t.Helper()
	doc := object(t, tg.ok(t, time.Minute, "feature", "list").stdout)
	ids, _ := field(doc, "hidden_capabilities").([]any)
	hidden := make(map[string]bool, len(ids))
	for _, id := range ids {
		if s, ok := id.(string); ok {
			hidden[s] = true
		}
	}
	return hidden
}

// skipHidden skips a step whose capability is hidden for the account.
func skipHidden(t *testing.T, hidden map[string]bool, capability string) {
	t.Helper()
	if hidden[capability] {
		t.Skipf("%s is not released to this account (`gregale capabilities` lists it hidden)", capability)
	}
}

// skipUnreleased skips a step whose capability is not released to the
// account, or whose operator switch is off on this installation: that is
// the documented answer, not a platform failure.
func skipUnreleased(t *testing.T, code, problem string) {
	t.Helper()
	switch code {
	case "capability_not_released", "custom_metric_history_unavailable":
		t.Skipf("not available to this account: %s", problem)
	}
}

// listOut decodes a CLI list that prints as one JSON array (`alerts
// deliveries`, `channels list`), or as one object per line.
func listOut(t *testing.T, out []byte) []map[string]any {
	t.Helper()
	if !bytes.HasPrefix(bytes.TrimSpace(out), []byte("[")) {
		return objects(t, out)
	}
	var docs []map[string]any
	if err := json.Unmarshal(out, &docs); err != nil {
		t.Fatalf("decode CLI JSON array: %v\noutput: %s", err, tail(string(out), 2000))
	}
	return docs
}

// httpProblemCode is the RFC 7807 code of an API response, if any.
func httpProblemCode(r httpResult) string {
	var p struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(r.body, &p)
	return p.Code
}

// TestAlertsAndChannels adds an alert rule that sends a signed webhook to
// the probe's /hook and notifies a Slack channel, drives traffic past its
// threshold, and reads the rule firing, the delivery the probe verified
// and the channel's delivery record; then sends a channel test (row 125).
func TestAlertsAndChannels(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	hidden := hiddenCapabilities(t, tg)
	skipHidden(t, hidden, "alerts")
	slug, base := tg.deployProbe(t, "alerts")
	secret := randomHex(t, 16)
	s := newStory(t)

	s.step("hook_secret", func(t *testing.T) {
		tg.ok(t, 5*time.Minute, "env", "set", "--app", slug, "E2E_HOOK_SECRET="+secret, "--restart")
		eventually(t, "the probe reads the hook secret", 2*time.Minute, 3*time.Second, func() (bool, string) {
			r := get(base + "/secret?key=E2E_HOOK_SECRET")
			return r.status == http.StatusOK && strings.Contains(string(r.body), `"present":true`), r.String()
		})
	})
	var channelID string
	// Registered on the journey: a step's cleanup would remove the
	// channel before the rule notifies it.
	t.Cleanup(func() {
		if channelID != "" {
			tg.run(t, time.Minute, "alert", "channel", "delete", channelID)
		}
	})
	s.step("add_channel", func(t *testing.T) {
		skipHidden(t, hidden, "notification-channels")
		res := tg.execStdin(t, fakeSlackWebhook+"\n", time.Minute, "channels", "add",
			"--name", tg.slug("slack"), "--kind", "slack", "--secret-stdin")
		skipUnreleased(t, res.problemCode(), res.problem())
		if res.exit != 0 {
			t.Fatalf("channels add: %s", res.problem())
		}
		if channelID = str(object(t, res.stdout), "id"); channelID == "" {
			t.Fatalf("channels add printed no id: %s", tail(string(res.stdout), 400))
		}
	})
	var ruleID string
	s.step("add_rule", func(t *testing.T) {
		// Each run names its own rule, so runs against a release that
		// still made names unique per account do not collide.
		args := []string{"alerts", "add", "--app", slug, "--name", tg.slug("requests"),
			"--metric", "request_count", "--comparison", "gt", "--threshold", "5", "--window-spec", "5m",
			"--webhook-url", base + "/hook", "--webhook-secret-stdin"}
		if channelID != "" {
			args = append(args, "--channel", channelID)
		}
		res := tg.execStdin(t, secret+"\n", time.Minute, args...)
		skipUnreleased(t, res.problemCode(), res.problem())
		if res.exit != 0 {
			t.Fatalf("alerts add: %s", res.problem())
		}
		if ruleID = str(object(t, res.stdout), "id"); ruleID == "" {
			t.Fatalf("alerts add printed no id: %s", tail(string(res.stdout), 400))
		}
	})
	s.step("rule_fires", func(t *testing.T) {
		if ruleID == "" {
			t.Skip("no rule: alerts are not released to this account")
		}
		// 20 requests inside the rule's 5-minute window: request_count > 5.
		for range 20 {
			if r := get(base + "/"); r.status != http.StatusOK {
				t.Logf("warning: GET /: %s", r)
			}
		}
		eventually(t, "the rule fires", 8*time.Minute, 15*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "alert", "get", "--app", slug, ruleID)
			if res.exit != 0 {
				return false, res.problem()
			}
			doc := object(t, res.stdout)
			return str(doc, "state") == "firing" || str(doc, "last_fired_at") != "", "state " + str(doc, "state")
		})
	})
	s.check("webhook_verified", func(t *testing.T) {
		if ruleID == "" {
			t.Skip("no rule: alerts are not released to this account")
		}
		// The probe answers 200 only when the signature verifies against
		// the rule's secret, 401 when it does not.
		eventually(t, "a delivery the probe verified", 5*time.Minute, 10*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "alert", "deliveries", "--app", slug, "--limit", "10", ruleID)
			if res.exit != 0 {
				return false, res.problem()
			}
			var seen []string
			for _, d := range listOut(t, res.stdout) {
				if str(d, "status") == "delivered" && num(d, "last_status_code") == http.StatusOK {
					return true, ""
				}
				seen = append(seen, fmt.Sprintf("%s (HTTP %s) %s", str(d, "status"), str(d, "last_status_code"), str(d, "last_error")))
			}
			return false, "deliveries: [" + strings.Join(seen, "; ") + "]"
		})
	})
	s.check("channel_notified", func(t *testing.T) {
		if channelID == "" || ruleID == "" {
			t.Skip("no channel or rule: not released to this account")
		}
		// Slack refuses the fake destination, so the fire is recorded on
		// the channel as a failed delivery.
		eventually(t, "the fire reaches the channel", 5*time.Minute, 10*time.Second, func() (bool, string) {
			ch, why := findChannel(t, tg, channelID)
			if ch == nil {
				return false, why
			}
			return str(ch, "last_error_at") != "" || str(ch, "last_delivered_at") != "", "no delivery recorded: " + compact(ch)
		})
	})
	s.check("channel_test_send", func(t *testing.T) {
		if channelID == "" {
			t.Skip("no channel: notification channels are not released to this account")
		}
		doc := object(t, tg.ok(t, time.Minute, "alert", "channel", "test", channelID).stdout)
		if field(doc, "delivered") != false || str(doc, "error") == "" {
			t.Fatalf("a test to a destination Slack refuses must report it undelivered, with Slack's reason: %s", compact(doc))
		}
		t.Logf("test send: %s", compact(doc))
	})
}

// findChannel reads one notification channel from `gregale channels list`.
func findChannel(t *testing.T, tg *target, id string) (map[string]any, string) {
	t.Helper()
	res := tg.run(t, time.Minute, "alert", "channel", "list")
	if res.exit != 0 {
		return nil, res.problem()
	}
	for _, ch := range listOut(t, res.stdout) {
		if str(ch, "id") == id {
			return ch, ""
		}
	}
	return nil, "channel " + id + " is not listed"
}

// TestCustomMetricsSLOsAndSynthetics pushes custom metrics through the API
// and over OTLP and reads them back, defines an availability SLO and reads
// its status, and schedules a synthetic check and reads its first run
// (rows 122, 128, 129). A capability not released to the account skips its
// step.
func TestCustomMetricsSLOsAndSynthetics(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	hidden := hiddenCapabilities(t, tg)
	if hidden["custom-metrics"] && hidden["custom-slos"] && hidden["synthetic-checks"] {
		t.Skip("custom metrics, SLOs and synthetic checks are all hidden for this account")
	}
	slug, base := tg.deployProbe(t, "observe")
	// Minted on the journey so it outlives the steps; revoked at the end.
	key := tg.scopedKey(t, "metrics", "metrics:write", "apps:read")
	s := newStory(t)

	s.check("custom_metric", func(t *testing.T) {
		skipHidden(t, hidden, "custom-metrics")
		r := tg.apiCall(http.MethodPut, "/v1/apps/"+slug+"/custom-metrics/e2e_queue_depth", map[string]float64{"value": 7}, key)
		skipUnreleased(t, httpProblemCode(r), r.String())
		if r.status != http.StatusNoContent {
			t.Fatalf("push a custom metric: %s", r)
		}
		m, why := customMetric(t, tg, slug, key, "e2e_queue_depth")
		if m == nil {
			t.Fatal(why)
		}
		if num(m, "value") != 7 || field(m, "stale") == true {
			t.Fatalf("e2e_queue_depth = %s, want a fresh 7", compact(m))
		}
	})
	s.check("otlp_metrics", func(t *testing.T) {
		skipHidden(t, hidden, "custom-metric-history")
		// An OTLP/HTTP JSON export of one gauge; the dotted name is stored
		// as e2e_otlp_gauge.
		export := map[string]any{"resourceMetrics": []any{map[string]any{
			"scopeMetrics": []any{map[string]any{"metrics": []any{map[string]any{
				"name": "e2e.otlp.gauge",
				"gauge": map[string]any{"dataPoints": []any{map[string]any{
					"asDouble":     3,
					"timeUnixNano": strconv.FormatInt(time.Now().UnixNano(), 10),
				}}},
			}}}},
		}}}
		r := tg.apiCall(http.MethodPost, "/v1/apps/"+slug+"/otlp/v1/metrics", export, key)
		skipUnreleased(t, httpProblemCode(r), r.String())
		if r.status != http.StatusOK || strings.Contains(string(r.body), "rejectedDataPoints") {
			t.Fatalf("OTLP export: %s", r)
		}
		m, why := customMetric(t, tg, slug, key, "e2e_otlp_gauge")
		if m == nil {
			t.Fatal(why)
		}
		if num(m, "value") != 3 || str(m, "kind") != "gauge" {
			t.Fatalf("e2e_otlp_gauge = %s, want gauge 3", compact(m))
		}
	})
	s.check("slo", func(t *testing.T) {
		skipHidden(t, hidden, "custom-slos")
		res := tg.run(t, time.Minute, "alert", "slo", "create", "--app", slug, "--name", "availability",
			"--objective", "99", "--sli", "availability", "--window-days", "7")
		skipUnreleased(t, res.problemCode(), res.problem())
		if res.exit != 0 {
			t.Fatalf("slos create: %s", res.problem())
		}
		id := str(object(t, res.stdout), "id")
		if id == "" {
			t.Fatalf("slos create printed no id: %s", tail(string(res.stdout), 400))
		}
		doc := object(t, tg.ok(t, time.Minute, "alert", "slo", "status", "--app", slug, id).stdout)
		if str(doc, "id") != id || num(doc, "objective_pct") != 99 || str(doc, "sli") != "availability" {
			t.Fatalf("slos status: %s", compact(doc))
		}
		t.Logf("slo status: %s", compact(field(doc, "status")))
	})
	s.check("synthetic_check", func(t *testing.T) {
		skipHidden(t, hidden, "synthetic-checks")
		res := tg.run(t, time.Minute, "alert", "check", "create", "--app", slug, "--name", "home",
			"--path", "/", "--expect-status", "200", "--every-minutes", "5")
		skipUnreleased(t, res.problemCode(), res.problem())
		if res.exit != 0 {
			t.Fatalf("synthetics create: %s", res.problem())
		}
		id := str(object(t, res.stdout), "id")
		if id == "" {
			t.Fatalf("synthetics create printed no id: %s", tail(string(res.stdout), 400))
		}
		// An always-on check on a test app must not outlive this step.
		t.Cleanup(func() { tg.run(t, time.Minute, "alert", "check", "delete", "--app", slug, "--yes", id) })
		eventually(t, "the check's first run", 6*time.Minute, 15*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "alert", "check", "status", "--app", slug, id)
			if res.exit != 0 {
				return false, res.problem()
			}
			recent, _ := field(object(t, res.stdout), "results.recent").([]any)
			if len(recent) == 0 {
				return false, "no run yet"
			}
			if field(recent[0], "ok") != true {
				t.Fatalf("the first run of GET %s/ failed: %s", base, compact(recent[0]))
			}
			return true, ""
		})
	})
}

// customMetric reads one of an app's custom metrics through the API.
func customMetric(t *testing.T, tg *target, slug, key, name string) (map[string]any, string) {
	t.Helper()
	r := tg.apiCall(http.MethodGet, "/v1/apps/"+slug+"/custom-metrics", nil, key)
	if r.status != http.StatusOK {
		return nil, "list custom metrics: " + r.String()
	}
	metrics, _ := field(jsonBody(t, r), "metrics").([]any)
	for _, m := range metrics {
		if doc, ok := m.(map[string]any); ok && str(doc, "name") == name {
			return doc, ""
		}
	}
	return nil, name + " is not listed: " + tail(string(r.body), 400)
}
