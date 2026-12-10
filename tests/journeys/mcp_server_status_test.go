package journeys

// adr: 20261209184217 — a sold MCP server's status from its customers' real
// calls: the seller's uptime view counts the journey's calls, the public
// listing shows no status block until the seller opts in and then shows one
// without call counts, and the seller turns consumer email on and off.
// These steps skip while the mcp_server_status platform flag is off for the
// account.

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// statusReleased skips a step the mcp_server_status flag has not released.
func statusReleased(t *testing.T, res cliResult) {
	t.Helper()
	if res.exit != 0 && res.problemCode() == "forbidden" {
		t.Skip("MCP server status is not released to this account (platform flag mcp_server_status)")
	}
}

// serverUptime: the customer's greet calls show up in the seller's uptime,
// with latency. Status rows are flushed every minute.
func (j *mcpSellerJourney) serverUptime(t *testing.T) {
	deadline := time.Now().Add(4 * time.Minute)
	for {
		res := j.cli(t, time.Minute, "mcp", "server", "uptime", "--app", j.app, "--days", "1")
		statusReleased(t, res)
		if res.exit != 0 {
			t.Fatalf("mcp server uptime: exit %d: %s", res.exit, res.problem())
		}
		up := object(t, res.stdout)
		if num(up, "window.calls") >= mcpSellerToolCap && num(up, "window.latency_max_ms") > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("uptime never counted the customer's %d calls: %s", mcpSellerToolCap, compact(up))
		}
		time.Sleep(15 * time.Second)
	}
}

// listingStatus fetches the public listing's status block (nil when absent).
func (j *mcpSellerJourney) listingStatus(t *testing.T) json.RawMessage {
	t.Helper()
	r := get(strings.TrimRight(j.tg.api, "/") + "/v1/consumer-signup/" + j.app + "/listing")
	if r.err != nil || r.status != http.StatusOK {
		t.Fatalf("public listing = %s", r)
	}
	var l struct {
		Status json.RawMessage `json:"status"`
	}
	if err := json.Unmarshal(r.body, &l); err != nil {
		t.Fatalf("public listing is not JSON: %v", err)
	}
	return l.Status
}

// listingStatusOptIn: no status block until the seller opts in; then a
// 90-day strip and a 30-day window, never call counts.
func (j *mcpSellerJourney) listingStatusOptIn(t *testing.T) {
	if s := j.listingStatus(t); len(s) > 0 && string(s) != "null" {
		t.Fatalf("status block shown before opt-in: %s", s)
	}
	res := j.tg.execInEnv(t, j.tg.token, j.tg.home, "", append(mcpSellerEnv, "MCP_TOKEN="+j.token(t, "seller-listing")),
		2*time.Minute, "mcp", "server", "listing", "publish", "--app", j.app, "--path", j.source, "--token-env", "MCP_TOKEN", "--show-status")
	statusReleased(t, res)
	if res.exit != 0 {
		t.Fatalf("listing publish --show-status: exit %d: %s", res.exit, res.problem())
	}
	if l := object(t, res.stdout); field(l, "show_status") != true {
		t.Fatalf("listing after --show-status = %s", compact(l))
	}
	s := j.listingStatus(t)
	var block map[string]any
	if err := json.Unmarshal(s, &block); err != nil || block == nil {
		t.Fatalf("status block after opt-in = %s (%v)", s, err)
	}
	if days := asList(field(block, "days")); len(days) != 90 || num(block, "window.days") != 30 {
		t.Errorf("status block = %s", compact(block))
	}
	if strings.Contains(string(s), `"calls"`) || strings.Contains(string(s), `"counted"`) {
		t.Errorf("public status block leaks call counts: %s", s)
	}
}

// consumerEmailToggled: the seller turns consumer email on, reads it back,
// and turns it off again.
func (j *mcpSellerJourney) consumerEmailToggled(t *testing.T) {
	res := j.cli(t, time.Minute, "mcp", "server", "email", "set", "--app", j.app, "on")
	statusReleased(t, res)
	if res.exit != 0 {
		t.Fatalf("mcp server email set on: exit %d: %s", res.exit, res.problem())
	}
	got := object(t, j.cliOK(t, time.Minute, "mcp", "server", "email", "get", "--app", j.app).stdout)
	if field(got, "enabled") != true {
		t.Fatalf("consumer email after set on = %s", compact(got))
	}
	off := object(t, j.cliOK(t, time.Minute, "mcp", "server", "email", "set", "--app", j.app, "off").stdout)
	if field(off, "enabled") != false {
		t.Fatalf("consumer email after set off = %s", compact(off))
	}
}
