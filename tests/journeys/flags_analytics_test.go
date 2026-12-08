package journeys

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestFlagsAndExperiments' analytics steps beyond the event series:
// funnels and retention (ADR 20261117084505), cohorts as flag targets
// (ADR 20261119102741) and event sources and export (ADR 20261205221000).

// buyers counts the customers that converted.
func (j *flagsJourney) buyers() int {
	n := 0
	for _, c := range j.customers {
		if c.converted {
			n++
		}
	}
	return n
}

// insight runs an insight command in JSON, skipping when product analytics
// is off for the account (403) or everywhere (404 no such route).
func (j *flagsJourney) insight(t *testing.T, args ...string) (map[string]any, string) {
	t.Helper()
	res := j.tg.run(t, time.Minute, append(append([]string{"--json", "insight"}, args...), "--project", j.project)...)
	if res.exit != 0 {
		if strings.Contains(res.problem(), "product analytics") || strings.Contains(res.problem(), "no such API route") {
			t.Skipf("product analytics is not enabled for this account: %s", res.problem())
		}
		return nil, res.problem()
	}
	return object(t, res.stdout), ""
}

// funnelAndRetention checks a two-step funnel (every customer viewed the
// checkout, the buyers then ordered) and a retention cohort of every
// customer. A short run ends no retention period, so only the cohort size
// is checked.
func (j *flagsJourney) funnelAndRetention(t *testing.T) {
	buyers := j.buyers()
	eventually(t, "the funnel counts viewers and buyers", 5*time.Minute, 15*time.Second, func() (bool, string) {
		doc, problem := j.insight(t, "funnel", "get", "checkout_viewed", "order_completed", "--from", "1d")
		if doc == nil {
			return false, problem
		}
		steps, _ := field(doc, "steps").([]any)
		if len(steps) != 2 {
			return false, compact(doc)
		}
		return int(num(steps[0], "units")) == len(j.customers) && int(num(steps[1], "units")) == buyers, compact(doc)
	})
	eventually(t, "retention's cohort holds every customer", 5*time.Minute, 15*time.Second, func() (bool, string) {
		doc, problem := j.insight(t, "retention", "get", "checkout_viewed", "order_completed", "--from", "1d")
		if doc == nil {
			return false, problem
		}
		return int(num(field(doc, "overall"), "units")) == len(j.customers), compact(doc)
	})
}

// cohortTargetsRule saves the buyers as a cohort and targets a checkout
// rule at it: buyers are served legacy by that rule, everyone else keeps
// the promoted variant.
func (j *flagsJourney) cohortTargetsRule(t *testing.T) {
	buyers := j.buyers()
	if _, problem := j.insight(t, "cohort", "create", "buyers", "--kind", "did", "--event", "order_completed", "--days", "1"); problem != "" {
		t.Fatalf("create cohort: %s", problem)
	}
	t.Cleanup(func() { j.tg.run(t, time.Minute, "insight", "cohort", "delete", "buyers", "--project", j.project) })
	eventually(t, "the cohort holds every buyer", 10*time.Minute, 20*time.Second, func() (bool, string) {
		j.tg.run(t, time.Minute, "insight", "cohort", "refresh", "buyers", "--project", j.project)
		doc, problem := j.insight(t, "cohort", "get", "buyers")
		if doc == nil {
			return false, problem
		}
		return int(num(doc, "members")) == buyers, compact(doc)
	})
	j.flag(t, "rule", "create", "checkout", "--id", "buyers", "--attr", "cohort=buyers", "--value", "legacy")
	t.Cleanup(func() {
		j.tg.run(t, time.Minute, "flag", "rule", "delete", "checkout", "buyers", "--project", j.project)
	})
	for _, c := range j.customers {
		want := func(d map[string]any) bool { return str(d, "variant") == "new" }
		if c.converted {
			want = func(d map[string]any) bool { return str(d, "variant") == "legacy" && str(d, "rule_id") == "buyers" }
		}
		eventually(t, "the cohort rule decides for "+c.tenant, 10*time.Minute, 10*time.Second, func() (bool, string) {
			r := j.call(c, "/checkout")
			if r.status != http.StatusOK {
				return false, r.String()
			}
			doc := jsonBody(t, r)
			return want(doc), compact(doc)
		})
	}
}

// ingestAndExport sends an event from outside Gregale with a server ingest
// key and downloads it again. It skips where event sources are not
// released.
func (j *flagsJourney) ingestAndExport(t *testing.T) {
	res := j.tg.run(t, time.Minute, "--json", "insight", "key", "create", "e2e-backend", "--project", j.project)
	if res.exit != 0 {
		p := res.problem()
		if strings.Contains(p, "no such API route") || strings.Contains(p, "unknown") || strings.Contains(p, "product analytics") {
			t.Skipf("event sources are not available: %s", p)
		}
		t.Fatalf("create ingest key: %s", p)
	}
	created := object(t, res.stdout)
	key := str(created, "key")
	if key != "" {
		j.tg.addSensitive(key)
	}
	if !strings.HasPrefix(key, "gik_s_") {
		t.Fatalf("ingest key = %s, want a gik_s_ server key", j.tg.redact(compact(created)))
	}
	t.Cleanup(func() {
		j.tg.run(t, time.Minute, "insight", "key", "delete", str(created, "id"), "--project", j.project)
	})

	c := j.customers[0]
	body, _ := json.Marshal(map[string]any{"events": []map[string]any{{"name": "order_refunded", "customer_id": c.tenant, "value": 1200}}})
	r := send(http.MethodPost, j.tg.api+"/v1/events", map[string]string{"Authorization": "Bearer " + key, "Content-Type": "application/json"}, body)
	if r.status != http.StatusOK && r.status != http.StatusAccepted {
		t.Fatalf("POST /v1/events = %s", j.tg.redact(r.String()))
	}
	if accepted := num(jsonBody(t, r), "accepted"); accepted != 1 {
		t.Fatalf("POST /v1/events accepted %v events, want 1: %s", accepted, j.tg.redact(r.String()))
	}
	eventually(t, "the ingested event is queryable", 5*time.Minute, 15*time.Second, func() (bool, string) {
		doc, problem := j.insight(t, "event", "list", "order_refunded")
		if doc == nil {
			return false, problem
		}
		units := 0.0
		points, _ := field(doc, "points").([]any)
		for _, p := range points {
			units += num(p, "units")
		}
		return units == 1, compact(doc)
	})
	export := j.tg.run(t, 2*time.Minute, "insight", "export", "--event", "order_refunded", "--project", j.project)
	if export.exit != 0 {
		t.Fatalf("export: %s", export.problem())
	}
	lines := objects(t, export.stdout)
	if len(lines) != 1 || str(lines[0], "source") != "server" || str(lines[0], "customer_id") != c.tenant {
		t.Fatalf("export = %s, want the one order_refunded event from the server source", tail(string(export.stdout), 2000))
	}
}
