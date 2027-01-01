package journeys

import (
	"net/http"
	"testing"
	"time"
)

// Two public time servers that answer on UDP port 123: the published
// addresses of time.cloudflare.com.
const (
	udpServerA = "162.159.200.1"
	udpServerB = "162.159.200.123"
)

// askUDP asks the time server $1 for the time, three times over six seconds,
// and succeeds once it answers.
const askUDP = `node -e 'const s=require("dgram").createSocket("udp4"),b=Buffer.alloc(48);b[0]=0x1b;` +
	`s.on("message",m=>{console.log("answered "+m.length);process.exit(0)});let n=0;` +
	`const ask=()=>{if(++n>3)process.exit(1);s.send(b,123,process.argv[1])};ask();setInterval(ask,2000)' `

// Sandbox UDP (ADR-20261226104500): a sandbox reaches no UDP server until its
// owner lists the address and port, then reaches that one only, and loses it
// again when the rule goes, all while it runs.
func TestSandboxUDP(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sbxudp")}
	j.key = tg.scopedKey(t, "sandbox-udp", "sandboxes:write")
	id := j.createSession(t, map[string]any{"preset": "codex", "network": map[string]any{"mode": "web"}})
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key) })
	token := j.waitReady(t, id)

	// allow replaces the session's rules; example.com stays so that its TCP
	// can be checked beside the UDP.
	allow := func(rules ...string) {
		t.Helper()
		args := []string{"sandbox", "session", "network", "update", id, "--json", "--allow", "example.com"}
		for _, r := range rules {
			args = append(args, "--allow", r)
		}
		res := j.tg.run(t, time.Minute, args...)
		j.skipCLIUnavailable(t, res, "UDP rules", "SandboxEgressAddressRules")
		if res.exit != 0 {
			t.Fatalf("network update %v: exit %d: %s", rules, res.exit, j.tg.redact(tail(string(res.stderr), 500)))
		}
	}
	// want checks which of the two servers answer the sandbox.
	want := func(when string, a, b bool) {
		t.Helper()
		for _, s := range []struct {
			addr string
			open bool
		}{{udpServerA, a}, {udpServerB, b}} {
			out := j.run(t, id, token, "user", askUDP+s.addr)
			if got := out.ExitCode == 0; got != s.open {
				t.Fatalf("%s, %s:123 answers over UDP = %v, want %v (exit %d: %s)", when, s.addr, got, s.open, out.ExitCode, tail(out.Stderr, 300))
			}
		}
		if out := j.run(t, id, token, "user", "curl -sS -o /dev/null --max-time 30 https://example.com/"); out.ExitCode != 0 {
			t.Fatalf("%s, example.com does not answer: %s", when, tail(out.Stderr, 300))
		}
	}

	// The first rule set skips the journey where UDP is off. Each server
	// answers once it is listed, so a refusal is the rule's doing and not the
	// server's.
	allow(udpServerA + ":123/udp")
	want("with the first server listed", true, false)
	allow(udpServerB + ":123/udp")
	want("with the second server listed instead", false, true)
	allow()
	want("with no UDP rule", false, false)

	// A name cannot open UDP.
	res := j.tg.run(t, time.Minute, "sandbox", "session", "network", "update", id, "--json", "--allow", "time.cloudflare.com:123/udp")
	if res.exit == 0 {
		t.Error("a UDP rule for a name was accepted")
	}
}
