//go:build metal

// adr: 20261223230500 §2–§4 — a hosted run on a browser session, end to end
// in a real microVM: agentd runs the text view's tool calls as browser
// actions, the model reads each page with refs that still act, a request_help
// parks the run until a person takes control in the live view and hands it
// back, and the session refuses page actions from outside while the run
// drives it.
//
// FAAS_E2E_AGENT_RUN_BASE is an agent-base ext4 with this checkout's
// guest-init and gregale-browser. The site is a small shop in the VM, and
// its own record of orders is what the test checks. The turns are scripted;
// with FAAS_E2E_ANTHROPIC_API_KEY a real model then does the same errand
// (thinkDesktopRun stands in for outboundd).
package agentchain_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/miekg/dns"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/desktoprun"
	"github.com/onebox-faas/faas/pkg/e2etest"
	"github.com/onebox-faas/faas/pkg/netns"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// browserShop is the site: ordering needs a sign-in only the person knows.
const browserShop = `
const http = require('http');
const mugs = { 1: ['Harbour mug', 14], 2: ['Plain mug', 6], 3: ['Studio mug', 22] };
let cart = null, orders = [], logins = 0;
const page = (title, body) => '<!doctype html><title>' + title + '</title><h1>' + title + '</h1>' + body;
http.createServer((req, res) => {
  let raw = '';
  req.on('data', (c) => { raw += c; });
  req.on('end', () => {
    const f = new URLSearchParams(raw), u = new URL(req.url, 'http://x');
    const signedIn = (req.headers.cookie || '').includes('shop=yes');
    const html = (b) => { res.writeHead(200, { 'content-type': 'text/html' }); res.end(b); };
    const go = (to, h = {}) => { res.writeHead(303, { location: to, ...h }); res.end(); };
    const item = u.pathname.match(/^\/mug\/([123])$/);
    if (u.pathname === '/note') {
      html('<!doctype html><title>Note</title><style>body{margin:0}*{position:absolute}</style>' +
        '<input id=t style="left:100px;top:100px;width:300px;height:40px">' +
        '<select id=c style="left:100px;top:200px;width:200px;height:40px"><option>White<option>Blue<option>Green</select>' +
        '<button style="left:100px;top:300px;width:200px;height:40px" onclick="if (confirm(\'Save?\')) document.title = \'Saved \' + t.value + \' \' + c.value">Save</button>');
      return;
    }
    if (u.pathname === '/state') { res.end(JSON.stringify({ orders, logins })); return; }
    if (u.pathname === '/') {
      html(page('Mug shop', '<ul>' + Object.entries(mugs).map(([id, m]) => '<li><a href="/mug/' + id + '">' + m[0] + '</a> $' + m[1]).join('') + '</ul>'));
    } else if (item) {
      const m = mugs[item[1]];
      html(page(m[0], '<p>$' + m[1] + ' each</p><form method=post action=/cart><input type=hidden name=id value=' + item[1] + '>' +
        '<label>Colour <select name=colour><option>White<option>Blue<option>Green</select></label>' +
        '<label>Quantity <input name=n value=1></label><button>Add to cart</button></form>'));
    } else if (u.pathname === '/cart' && req.method === 'POST') {
      cart = { mug: mugs[f.get('id')][0], price: mugs[f.get('id')][1], colour: f.get('colour'), n: Number(f.get('n')) };
      go('/cart');
    } else if (u.pathname === '/login' && req.method === 'POST') {
      if (f.get('user') === 'sam' && f.get('pw') === 'only-the-person-knows') { logins++; go('/cart', { 'set-cookie': 'shop=yes; Path=/' }); }
      else { go('/login'); }
    } else if (u.pathname === '/login' || (u.pathname === '/cart' && !signedIn)) {
      html(page('Sign in', '<form method=post action=/login><label>User <input name=user autofocus></label>' +
        '<label>Password <input name=pw type=password></label><button>Sign in</button></form>'));
    } else if (u.pathname === '/cart') {
      html(page('Your cart', cart ? '<p>' + cart.n + ' x ' + cart.mug + ', ' + cart.colour + '. Total $' + cart.n * cart.price +
        '</p><p>Payment on account.</p><form method=post action=/order><button>Place order</button></form>' : '<p>Empty.</p>'));
    } else if (u.pathname === '/order' && req.method === 'POST' && signedIn && cart) {
      orders.push(cart); cart = null; go('/order/' + (7340 + orders.length));
    } else if (u.pathname.startsWith('/order/')) {
      html(page('Thank you', '<p>Order number ' + u.pathname.slice(7) + ' is placed.</p><p id=gift></p><button onclick="gift.textContent = ' +
        "confirm('Add a gift note?') ? 'Gift note added' : 'No gift note'" + '">Gift note</button>'));
    } else { res.writeHead(404); res.end('no such page'); }
  });
}).listen(8090, '127.0.0.1');
`

// browserPerson is a person in the live view: they take control, do what
// the argument names, and hand control back. The header is what the gateway
// sets from a control link's token.
const browserPerson = `
const what = process.argv[1];
const ws = new WebSocket('ws://127.0.0.1:' + process.argv[2] + '/ws', { headers: { 'gregale-preview-mode': 'control' } });
const send = (m) => ws.send(JSON.stringify(m));
const pause = (ms) => new Promise((r) => setTimeout(r, ms));
const key = async (k) => { send({ type: 'key', event: 'down', key: k, code: k }); send({ type: 'key', event: 'up', key: k, code: k }); await pause(200); };
let holder = null, frames = 0;
ws.onmessage = (e) => { const m = JSON.parse(e.data); if (m.type === 'control') holder = m.holder; if (m.type === 'frame') frames++; };
ws.onerror = (e) => { console.error('live view: ' + (e.message || e.type)); process.exit(1); };
ws.onopen = async () => {
  send({ type: 'take' });
  for (let i = 0; i < 100 && (holder !== 'you' || !frames); i++) await pause(100);
  if (holder !== 'you' || !frames) { console.error('control ' + holder + ', frames ' + frames); process.exit(1); }
  if (what === 'sign_in') {
    send({ type: 'paste', text: 'sam' }); await pause(200);
    await key('Tab');
    send({ type: 'paste', text: 'only-the-person-knows' }); await pause(200);
    await key('Enter');
    await pause(1500);
  }
  send({ type: 'release' });
  await pause(300);
  console.log('handed back');
  process.exit(0);
};
`

type browserShopState struct {
	Orders []struct {
		Mug    string `json:"mug"`
		Colour string `json:"colour"`
		N      int    `json:"n"`
	} `json:"orders"`
	Logins int `json:"logins"`
}

func readBrowserShop(t *testing.T, ctx context.Context, d *desktopTool, session string) browserShopState {
	t.Helper()
	got, err := d.exec(ctx, session, []string{"curl", "-sS", "--fail", "http://127.0.0.1:8090/state"}, false, false, 20*time.Second)
	var st browserShopState
	if err != nil || json.Unmarshal([]byte(got.Stdout), &st) != nil {
		t.Fatalf("shop state: %v %+v", err, got)
	}
	return st
}

// openBrowserShop opens a browser session with the shop running in its VM.
func openBrowserShop(t *testing.T, ctx context.Context, d *desktopTool) string {
	t.Helper()
	began := time.Now()
	raw, err := d.http(ctx, http.MethodPost, "/v1/sandboxes", map[string]any{"preset": "codex", "browser": true, "dialogs": "leave"}, http.StatusCreated)
	if err != nil {
		t.Fatalf("create a browser session: %v", err)
	}
	var sb struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	if err := json.Unmarshal(raw, &sb); err != nil || sb.ID == "" {
		t.Fatalf("create a browser session: %s", raw)
	}
	for sb.State != "ready" {
		if sb.State == "failed" || sb.State == "closed" || time.Since(began) > 6*time.Minute {
			t.Fatalf("browser session is %s after %s: %s", sb.State, time.Since(began).Round(time.Second), raw)
		}
		time.Sleep(500 * time.Millisecond)
		if raw, err = d.http(ctx, http.MethodGet, "/v1/sandboxes/"+sb.ID, nil, http.StatusOK); err != nil {
			t.Fatal(err)
		}
		_ = json.Unmarshal(raw, &sb)
	}
	t.Logf("browser session %s ready after %s", sb.ID, time.Since(began).Round(time.Millisecond))
	write := "echo " + base64.StdEncoding.EncodeToString([]byte(browserShop)) + " | base64 -d > /tmp/shop.cjs"
	if got, err := d.exec(ctx, sb.ID, []string{"sh", "-c", write}, false, false, 20*time.Second); err != nil || got.ExitCode != 0 {
		t.Fatalf("write the shop: %v %+v", err, got)
	}
	// A background command also ends at its timeout: the shop outlives the runs.
	if _, err := d.exec(ctx, sb.ID, []string{"node", "/tmp/shop.cjs"}, false, true, time.Hour); err != nil {
		t.Fatalf("start the shop: %v", err)
	}
	up := "for i in $(seq 50); do curl -s -o /dev/null http://127.0.0.1:8090/ && exit 0; sleep 0.2; done; exit 1"
	if got, err := d.exec(ctx, sb.ID, []string{"sh", "-c", up}, false, false, 30*time.Second); err != nil || got.ExitCode != 0 {
		t.Fatalf("the shop did not start: %v %+v", err, got)
	}
	return sb.ID
}

// answerBrowserHelp is the person answering a run's request for help.
func answerBrowserHelp(ctx context.Context, d *desktopTool, session, reason string) error {
	got, err := d.exec(ctx, session, []string{"node", "-e", browserPerson, "--", reason, strconv.Itoa(api.SandboxBrowserLivePort)}, false, false, 40*time.Second)
	if err != nil || got.ExitCode != 0 {
		return fmt.Errorf("the person in the live view (%s): %w %+v", reason, err, got)
	}
	return nil
}

// refOf is the ref the page text gives the control with name.
func refOf(page, name string) int {
	for _, line := range strings.Split(page, "\n") {
		if m := regexp.MustCompile(`"ref":(\d+)`).FindStringSubmatch(line); m != nil && strings.Contains(line, `"`+name) {
			n, _ := strconv.Atoi(m[1])
			return n
		}
	}
	return 0
}

func runScriptedBrowserRun(t *testing.T, ctx context.Context, d *desktopTool, session string) {
	t.Helper()
	in := func(v any) json.RawMessage {
		raw, _ := json.Marshal(v)
		return raw
	}
	click := func(page, name string) scriptedCall {
		return scriptedCall{Name: "click", Input: in(map[string]int{"ref": refOf(page, name)})}
	}
	// Each turn is written from the page the last one answered with.
	turns := []func(page string) []scriptedCall{
		func(string) []scriptedCall {
			return []scriptedCall{{Name: "navigate", Input: in(map[string]string{"url": "http://127.0.0.1:8090/"})}}
		},
		func(p string) []scriptedCall { return []scriptedCall{click(p, "Plain mug")} },
		func(p string) []scriptedCall {
			return []scriptedCall{{Name: "select", Input: in(map[string]any{"ref": refOf(p, "Colour"), "values": []string{"Blue"}})}}
		},
		func(p string) []scriptedCall {
			return []scriptedCall{{Name: "type", Input: in(map[string]any{"ref": refOf(p, "Quantity"), "text": "2", "submit": false})}}
		},
		func(p string) []scriptedCall { return []scriptedCall{click(p, "Add to cart")} },
		func(string) []scriptedCall {
			return []scriptedCall{{Name: "request_help", Input: in(map[string]string{"reason": "sign_in"})}}
		},
		func(string) []scriptedCall { return []scriptedCall{{Name: "screenshot"}} },
		func(string) []scriptedCall {
			return []scriptedCall{{Name: "request_help", Input: in(map[string]string{"reason": "confirmation"})}}
		},
		func(p string) []scriptedCall { return []scriptedCall{click(p, "Place order")} },
		// The session leaves dialogs open, so the click answers with the
		// dialog and the next turn answers it.
		func(p string) []scriptedCall { return []scriptedCall{click(p, "Gift note")} },
		func(string) []scriptedCall {
			return []scriptedCall{{Name: "answer_dialog", Input: in(map[string]any{"accept": true, "text": ""})}}
		},
		// The first click numbers the controls again, so the second one's
		// ref is refused.
		func(p string) []scriptedCall {
			ref := refOf(p, "Gift note")
			return []scriptedCall{{Name: "click", Input: in(map[string]any{"ref": ref, "dialog": "dismiss", "dialog_text": ""})},
				{Name: "click", Input: in(map[string]any{"ref": ref, "dialog": "accept", "dialog_text": ""})}}
		},
		// A ref that is not on the page fails its call, and the rest of the
		// turn does not run.
		func(string) []scriptedCall {
			return []scriptedCall{{Name: "click", Input: in(map[string]int{"ref": 900})}, {Name: "back"}}
		},
	}
	var helped []string
	res, err := driveDesktopRun(ctx, d, desktopRunEvalRequest{SessionID: session, Goal: "scripted run", TimeoutS: 300, view: api.SandboxBrowserRunViewText,
		confirm: api.SandboxBrowserRunConfirmAsk,
		turn: func(steps []agentstore.SandboxDesktopRunStep) []scriptedCall {
			if len(steps) == len(turns) {
				return nil
			}
			page := ""
			if len(steps) > 0 {
				page = steps[len(steps)-1].Results[0].Text
			}
			return turns[len(steps)](page)
		},
		waiting: func(reason string) error {
			helped = append(helped, reason)
			if _, err := d.http(ctx, http.MethodPost, "/v1/sandboxes/"+session+"/actions", map[string]any{"kind": "snapshot"},
				http.StatusConflict); err != nil {
				return fmt.Errorf("an outside action during a run: %w", err)
			}
			return answerBrowserHelp(ctx, d, session, reason)
		}})
	steps, stepsErr := d.agents.SandboxDesktopRunSteps(ctx, res.RunID)
	if err != nil || stepsErr != nil || res.State != api.SandboxDesktopRunSucceeded || len(steps) != len(turns) {
		logBrowserSteps(t, steps)
		t.Fatalf("scripted browser run: %v %v %+v (%d steps)", err, stepsErr, res, len(steps))
	}
	last := len(steps) - 1
	for i, want := range map[int]string{0: "Mug shop", 1: "Plain mug", 4: "Sign in", 5: "2 x Plain mug, Blue. Total $12", 8: "Order number 7341",
		9: "A dialog is open", 10: "Gift note added", 11: "No gift note"} {
		if got := steps[i].Results[0]; got.IsError || !strings.Contains(got.Text, want) {
			t.Errorf("turn %d answered without %q: %+v", i, want, got)
		}
	}
	if strings.Join(helped, ",") != "sign_in,confirmation" || !strings.HasPrefix(steps[5].Results[0].Text, "The person handed the browser back.") {
		t.Errorf("help asked for %v, answered %q", helped, steps[5].Results[0].Text)
	}
	if steps[6].Results[0].ShotSeq == 0 {
		t.Errorf("the screenshot call has no image: %+v", steps[6].Results[0])
	}
	if got := steps[11].Results; len(got) != 2 || !got[1].IsError || !strings.Contains(got[1].Text, "use a ref of the latest page") {
		t.Errorf("a turn's second ref call answered %+v", got)
	}
	if got := steps[last].Results; len(got) != 2 || !got[0].IsError || !got[1].IsError {
		t.Errorf("a stale ref and the call after it answered %+v", got)
	}
	if strings.Contains(fmt.Sprint(steps), "only-the-person-knows") {
		t.Error("the password the person typed reached the run's steps")
	}
	if st := readBrowserShop(t, ctx, d, session); st.Logins != 1 || len(st.Orders) != 1 || st.Orders[0].Mug != "Plain mug" || st.Orders[0].N != 2 {
		t.Errorf("the shop recorded %+v", st)
	}
	if t.Failed() {
		logBrowserSteps(t, steps)
	}
	t.Logf("scripted browser run: %d actions, act per turn %.2v s, %.1f s in all", res.Actions, res.ActS, res.AgentS)
}

// runScriptedScreenshotsRun drives the screenshots view by position on a
// page whose controls are at known points: each answer names the page, and
// only a call that asks for the screen brings an image.
func runScriptedScreenshotsRun(t *testing.T, ctx context.Context, d *desktopTool, session string) {
	t.Helper()
	computer := func(name string, in map[string]any) scriptedCall {
		raw, _ := json.Marshal(in)
		return scriptedCall{Name: name, Input: raw, Toolset: desktoprun.ToolsetName}
	}
	own := func(name string, in map[string]any) scriptedCall {
		raw, _ := json.Marshal(in)
		return scriptedCall{Name: name, Input: raw}
	}
	at := func(x, y int) map[string]any { return map[string]any{"coordinate": []int{x, y}} }
	turns := [][]scriptedCall{
		{own("navigate", map[string]any{"url": "http://127.0.0.1:8090/note"})},
		{computer("left_click", at(200, 120)), computer("type", map[string]any{"text": "helo"}), computer("key", map[string]any{"text": "ctrl+a"}),
			computer("type", map[string]any{"text": "hello"}), computer("left_click", at(200, 220)), computer("key", map[string]any{"text": "Escape"}),
			computer("key", map[string]any{"text": "b"}), computer("screenshot", nil)},
		// click_dialog answers the dialog its click opens.
		{own("click_dialog", map[string]any{"x": 200, "y": 320, "accept": true, "text": ""})},
		{computer("zoom", map[string]any{"region": []int{100, 100, 400, 250}}), computer("left_click", at(2000, 10)), computer("screenshot", nil)},
	}
	res, err := driveDesktopRun(ctx, d, desktopRunEvalRequest{SessionID: session, Goal: "scripted run", TimeoutS: 300,
		view: api.SandboxBrowserRunViewScreenshots, confirm: api.SandboxBrowserRunConfirmNever,
		turn: func(steps []agentstore.SandboxDesktopRunStep) []scriptedCall {
			if len(steps) == len(turns) {
				return nil
			}
			return turns[len(steps)]
		}})
	steps, stepsErr := d.agents.SandboxDesktopRunSteps(ctx, res.RunID)
	if err != nil || stepsErr != nil || res.State != api.SandboxDesktopRunSucceeded || len(steps) != len(turns) {
		logBrowserSteps(t, steps)
		t.Fatalf("scripted screenshots run: %v %v %+v (%d steps)", err, stepsErr, res, len(steps))
	}
	for _, r := range append(append(steps[0].Results, steps[1].Results...), steps[2].Results...) {
		if r.IsError || !strings.Contains(r.Text, "/note") {
			t.Errorf("%s answered %+v", r.Member, r)
		}
		if shown := r.Member == "navigate" || r.Member == "screenshot"; shown != (r.ShotSeq != 0) {
			t.Errorf("%s has screenshot %d", r.Member, r.ShotSeq)
		}
	}
	if got := steps[2].Results[0].Text; !strings.Contains(got, "Saved hello Blue") || !strings.Contains(got, "Dialogs answered") {
		t.Errorf("after the accepted dialog: %q", got)
	}
	if got := steps[3].Results; got[0].IsError || got[0].ShotSeq == 0 || !got[1].IsError || !strings.Contains(got[1].Text, "1280x800") || !got[2].IsError {
		t.Errorf("a zoom, a point off the page and what follows it answered %+v", got)
	}
	if t.Failed() {
		logBrowserSteps(t, steps)
	}
	t.Logf("scripted screenshots run: %d actions, act per turn %.2v s, %.1f s in all", res.Actions, res.ActS, res.AgentS)
}

// runModelBrowserRun gives a real model the errand. The person signs in and
// approves the order when it asks; the shop's record says whether it did it.
func runModelBrowserRun(t *testing.T, ctx context.Context, d *desktopTool, session, key, view, confirm string) {
	t.Helper()
	model := os.Getenv("FAAS_E2E_BROWSER_RUN_MODEL")
	if model == "" {
		model = "claude-sonnet-5-6"
	}
	before := readBrowserShop(t, ctx, d, session)
	var helped []string
	res, err := driveDesktopRun(ctx, d, desktopRunEvalRequest{SessionID: session, Model: model, MaxSteps: 40, TimeoutS: 600,
		Goal: "At http://127.0.0.1:8090/ order three of the most expensive mug, in green. Tell me the order number and the total price.",
		view: view, confirm: confirm, key: key,
		waiting: func(reason string) error {
			helped = append(helped, reason)
			return answerBrowserHelp(ctx, d, session, reason)
		}})
	steps, _ := d.agents.SandboxDesktopRunSteps(ctx, res.RunID)
	logBrowserSteps(t, steps)
	t.Logf("%s, view %s, confirm %s: %s in %.0f s (model %.0f s), %d steps, asked for %v, usage %+v, answer %q", model, view, confirm, res.State, res.AgentS, res.ModelS,
		res.Steps, helped, res.Usage, res.Answer)
	after := readBrowserShop(t, ctx, d, session)
	if err != nil || res.State != api.SandboxDesktopRunSucceeded || len(after.Orders) != len(before.Orders)+1 {
		t.Fatalf("model browser run: %v %+v, shop %+v", err, res, after)
	}
	if o := after.Orders[len(after.Orders)-1]; o.Mug != "Studio mug" || o.Colour != "Green" || o.N != 3 {
		t.Errorf("the model ordered %+v", o)
	}
	if !strings.Contains(res.Answer, strconv.Itoa(7340+len(after.Orders))) || !strings.Contains(res.Answer, "66") {
		t.Errorf("the answer lacks the order number or total: %q", res.Answer)
	}
	if asked := strings.Contains(strings.Join(helped, ","), "confirmation"); asked != (confirm == api.SandboxBrowserRunConfirmAsk) {
		t.Errorf("confirm %s, but the run asked for %v", confirm, helped)
	}
}

// oneCallPage is a sign-in page at a public address, served by a request
// rule. It answers with the password's length and character sum.
const (
	oneCallPageURL = "https://example.com/gregale-one-call"
	oneCallPage    = `<!doctype html><title>Sign in</title><style>body{margin:0}*{position:absolute}#o{top:300px}</style><form id=f>` +
		`<input id=p type=password aria-label="Password" style="left:100px;top:100px;width:300px;height:40px"></form><p id=o></p>` +
		`<script>f.onsubmit=(e)=>{e.preventDefault();const v=p.value;` +
		`o.textContent=document.title='in:'+v.length+':'+[...v].reduce((n,c)=>n+c.charCodeAt(0),0)}</script>`
)

// serveOneCallDNS answers example.com on the tenant bridge, where
// gatewayd-internal's web-session resolver listens in production; this test runs
// no gatewayd. A mock rule answers only a name the session can resolve
// (ADR-20261214102716), and nothing connects to the address.
func serveOneCallDNS(t *testing.T) {
	t.Helper()
	addr := net.JoinHostPort(netns.DefaultHostBridgeIP.String(), strconv.Itoa(netns.SandboxWebDNSPort))
	packet, err := net.ListenPacket("udp", addr)
	if err != nil {
		t.Fatalf("serve the guests' DNS: %v", err)
	}
	server := &dns.Server{PacketConn: packet, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
		res := new(dns.Msg)
		res.SetReply(req)
		if q := req.Question; len(q) != 1 || !strings.EqualFold(q[0].Name, "example.com.") {
			res.Rcode = dns.RcodeNameError
		} else if q[0].Qtype == dns.TypeA {
			res.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
				A: net.IPv4(192, 0, 2, 10)}}
		}
		_ = w.WriteMsg(res)
	})}
	go func() { _ = server.ActivateAndServe() }()
	t.Cleanup(func() { _ = packet.Close() })
}

// makeOneCallIntegration is an Anthropic integration for apid to find; the
// test plays the model, so nothing is called through it.
func makeOneCallIntegration(t *testing.T, ctx context.Context, d *desktopTool, name string) string {
	t.Helper()
	id := uuid.NewString()
	if _, err := d.h.Pool.Exec(ctx, `INSERT INTO outbound_integrations (id, account_id, name, origin, token_hash, rate_per_second, burst,
		max_in_flight, request_timeout_ms, enabled, provider_auth_mode, allowed_methods, allowed_path_prefixes, credential_source, owner_kind, ai_provider)
		VALUES ($1, $2, $3, 'https://api.example.com', sha256(convert_to($3, 'UTF8')), 1, 1, 1, 1000, true, 'managed', ARRAY['POST']::text[],
		ARRAY['/v1']::text[], 'customer_sealed', 'customer', 'anthropic')`, id, d.account, name); err != nil {
		t.Fatalf("make an AI integration: %v", err)
	}
	return id
}

// runOneCallBrowserRun opens a session and its run in one call (§6), signs in
// with a typed credential, and checks that the session closed with the run
// and that its recording is stored encrypted and reads back
// (ADR-20261201081510 amendment 1).
func runOneCallBrowserRun(t *testing.T, ctx context.Context, d *desktopTool, root, view string) {
	t.Helper()
	const password = "one-call-&<9"
	integration := makeOneCallIntegration(t, ctx, d, "one-call-"+view)
	raw, err := d.http(ctx, http.MethodPost, "/v1/browser-runs", map[string]any{"start_url": oneCallPageURL, "goal": "sign in", "view": view,
		"integration_id": integration, "model": "scripted", "record": true,
		"credentials": []map[string]any{{"use": "type", "name": "shop", "hosts": []string{"example.com"}, "value": password}},
		"request_rules": []map[string]any{{"id": "page", "url": oneCallPageURL + "*", "action": "mock", "status": 200,
			"headers": map[string]string{"Content-Type": "text/html"}, "body": oneCallPage}}}, http.StatusAccepted)
	var run api.SandboxDesktopRun
	if err != nil || json.Unmarshal(raw, &run) != nil || run.SandboxID == "" {
		t.Fatalf("one-call run: %v %s", err, raw)
	}
	call := func(name string, in map[string]any) scriptedCall {
		input, _ := json.Marshal(in)
		return scriptedCall{Name: name, Input: input}
	}
	recorded := time.Now()
	res, err := driveDesktopRun(ctx, d, desktopRunEvalRequest{SessionID: run.SandboxID, runID: run.ID, TimeoutS: 420,
		turn: func(steps []agentstore.SandboxDesktopRunStep) []scriptedCall {
			switch len(steps) {
			case 0:
				return []scriptedCall{call("navigate", map[string]any{"url": oneCallPageURL})}
			case 1:
				recorded = time.Now()
				if view == api.SandboxBrowserRunViewText {
					return []scriptedCall{call("type_secret", map[string]any{"ref": refOf(steps[0].Results[0].Text, "Password"), "name": "shop", "submit": true})}
				}
				click := call("left_click", map[string]any{"coordinate": []int{200, 120}})
				click.Toolset = desktoprun.ToolsetName
				return []scriptedCall{click, call("type_secret", map[string]any{"name": "shop", "submit": true})}
			}
			// A segment is 10 seconds: stay long enough to store some.
			if time.Since(recorded) < 25*time.Second && view == api.SandboxBrowserRunViewText {
				return []scriptedCall{call("wait", map[string]any{"seconds": 5})}
			}
			return nil
		}})
	steps, _ := d.agents.SandboxDesktopRunSteps(ctx, run.ID)
	sum := 0
	for _, c := range password {
		sum += int(c)
	}
	if err != nil || res.State != api.SandboxDesktopRunSucceeded || len(steps) < 2 {
		logBrowserSteps(t, steps)
		t.Fatalf("one-call run, view %s: %v %+v", view, err, res)
	}
	typed := steps[1].Results[len(steps[1].Results)-1]
	if want := fmt.Sprintf("in:%d:%d", len(password), sum); typed.IsError || !strings.Contains(typed.Text, want) {
		t.Errorf("view %s: type_secret answered %+v, want %q", view, typed, want)
	}
	if strings.Contains(fmt.Sprint(steps), password) {
		t.Errorf("view %s: the password reached the run's steps", view)
	}
	closed := waitSandboxClosed(t, ctx, d, run.SandboxID)
	if closed != "run_ended" {
		t.Errorf("view %s: the session closed as %q", view, closed)
	}
	checkSealedRecording(t, ctx, d, root, run.SandboxID)
	if t.Failed() {
		logBrowserSteps(t, steps)
	}
	t.Logf("one-call run, view %s: %d steps, %.1f s with the session's start", view, len(steps), res.AgentS)
}

// waitSandboxClosed is the outcome code of a session that closes by itself.
func waitSandboxClosed(t *testing.T, ctx context.Context, d *desktopTool, id string) string {
	t.Helper()
	var sb struct {
		State   string `json:"state"`
		Outcome struct {
			Code string `json:"code"`
		} `json:"outcome"`
	}
	for began := time.Now(); time.Since(began) < 2*time.Minute; time.Sleep(500 * time.Millisecond) {
		raw, err := d.http(ctx, http.MethodGet, "/v1/sandboxes/"+id, nil, http.StatusOK)
		if err != nil || json.Unmarshal(raw, &sb) != nil {
			t.Fatalf("read the session: %v %s", err, raw)
		}
		if sb.State == "closed" || sb.State == "failed" {
			return sb.Outcome.Code
		}
	}
	t.Fatalf("session %s is %s 2 minutes after its run", id, sb.State)
	return ""
}

// checkSealedRecording reads a finished recording back through apid and
// checks that the store has only encrypted segments.
func checkSealedRecording(t *testing.T, ctx context.Context, d *desktopTool, root, id string) {
	t.Helper()
	var rec api.SandboxBrowserRecording
	for began := time.Now(); rec.EndedAt == nil; time.Sleep(time.Second) {
		raw, err := d.http(ctx, http.MethodGet, "/v1/sandboxes/"+id+"/recording", nil, http.StatusOK)
		if err != nil || json.Unmarshal(raw, &rec) != nil {
			t.Fatalf("read the recording: %v %s", err, raw)
		}
		if time.Since(began) > 2*time.Minute {
			t.Fatalf("the recording did not finish: %s", raw)
		}
	}
	if len(rec.Segments) == 0 || rec.Frames == 0 {
		t.Fatalf("the recording has no segments: %+v", rec)
	}
	for _, g := range rec.Segments {
		var key, sum string
		var sealed bool
		if err := d.h.Pool.QueryRow(ctx, `SELECT g.storage_key, g.sha256, g.sealed FROM sandbox_browser_recording_segments g
			JOIN sandbox_browser_recordings r ON r.id = g.recording_id WHERE r.sandbox_id = $1::uuid AND g.n = $2`, id, g.N).Scan(&key, &sum, &sealed); err != nil {
			t.Fatalf("segment %d's row: %v", g.N, err)
		}
		if !sealed {
			t.Errorf("segment %d is not encrypted", g.N)
		}
		if _, err := os.Stat(filepath.Join(root, key)); err == nil {
			t.Errorf("segment %d is also stored in the clear", g.N)
		}
		stored, err := os.ReadFile(filepath.Join(root, key+".age"))
		if err != nil || !strings.HasPrefix(string(stored), "age-encryption.org/v1") {
			t.Errorf("segment %d's object is no age file (%v): %.24q", g.N, err, stored)
		}
		archive, err := d.http(ctx, http.MethodGet, fmt.Sprintf("/v1/sandboxes/%s/recording/segments/%d", id, g.N), nil, http.StatusOK)
		if got := sha256.Sum256(archive); err != nil || hex.EncodeToString(got[:]) != sum {
			t.Errorf("segment %d reads back as %x, want %s (%v)", g.N, got, sum, err)
		}
		if gz, err := gzip.NewReader(bytes.NewReader(archive)); err != nil {
			t.Errorf("segment %d is no gzip: %v", g.N, err)
		} else if _, err := tar.NewReader(gz).Next(); err != nil {
			t.Errorf("segment %d is no tar: %v", g.N, err)
		}
	}
	timeline, err := d.http(ctx, http.MethodGet, "/v1/sandboxes/"+id+"/recording/timeline", nil, http.StatusOK)
	if err != nil || strings.Contains(string(timeline), `"gap"`) || strings.Contains(string(timeline), "one-call-&") {
		t.Errorf("the timeline (%v): %.1500s", err, timeline)
	}
	t.Logf("recording: %d encrypted segments, %d frames, %d bytes", len(rec.Segments), rec.Frames, rec.Bytes)
}

func logBrowserSteps(t *testing.T, steps []agentstore.SandboxDesktopRunStep) {
	t.Helper()
	for i, st := range steps {
		for _, r := range st.Results {
			t.Logf("step %d %s %s error=%t: %.700s", i, r.Member, r.Input, r.IsError, r.Text)
		}
	}
}

func TestMetalBrowserRun(t *testing.T) {
	base := os.Getenv("FAAS_E2E_AGENT_RUN_BASE")
	if base == "" || os.Getenv("FAAS_TEST_KERNEL") == "" {
		t.Skip("set FAAS_E2E_AGENT_RUN_BASE (an agent-base ext4 with this checkout's guest-init and gregale-browser) and FAAS_TEST_KERNEL")
	}
	// The daemons inherit this process's environment; the key is not theirs.
	key := os.Getenv("FAAS_E2E_ANTHROPIC_API_KEY")
	_ = os.Unsetenv("FAAS_E2E_ANTHROPIC_API_KEY")
	ctx := context.Background()
	root := stageSandboxDrives(t, storagekey.AgentRunBaseRuntime, base)
	session := make([]byte, 32)
	_, _ = rand.Read(session)
	env := append(ageKeyEnv(t), "FAAS_STORAGE_BACKEND=local", "FAAS_STORAGE_ROOT="+root, "FAAS_SESSION_KEY="+hex.EncodeToString(session),
		"FAAS_SCHEDD_AGENT_RUNS=1", "FAAS_SCHEDD_AGENT_RUN_NODES=default-local", "FAAS_VMMD_AGENT_RUNS=1",
		"FAAS_SCHEDD_SANDBOXES=1", "FAAS_AGENTD_SANDBOXES=1", "FAAS_AGENTD_SANDBOX_WORKSPACES=1",
		"FAAS_SANDBOX_WEB_NETWORK=1", "FAAS_SANDBOX_WEB_NODE_EGRESS=1",
		"FAAS_SANDBOX_BROWSER=1", "FAAS_SANDBOX_BROWSER_ACTIONS_API=1", "FAAS_SANDBOX_BROWSER_LIVE=1", "FAAS_SANDBOX_BROWSER_HELP=1",
		"FAAS_SANDBOX_BROWSER_REQUEST_RULES=1", "FAAS_SANDBOX_CREDENTIALS=1", "FAAS_SANDBOX_BROWSER_TYPE_SECRET=1", "FAAS_SANDBOX_BROWSER_RECORDING=1",
		"FAAS_SANDBOX_BROWSER_RECORDING_SEALED=1",
		"FAAS_SANDBOX_BROWSER_RUNS=1", "FAAS_AGENTD_SANDBOX_BROWSER_RUNS=1")
	pool := pgtest.OpenMigrated(t)
	h := e2etest.Start(t, pool, e2etest.APID|e2etest.Schedd|e2etest.VMMD|e2etest.GatewaySynthStub|e2etest.Agentd, env...)
	defer func() {
		if t.Failed() {
			h.DumpLogs(t)
		}
	}()
	if _, err := state.NewPgStore(h.Pool).UpsertRuntimeConfig(ctx, state.RuntimeConfigUpdate{Key: runtimeconfig.KeySandboxNodeMinFreeDiskGB,
		Scope: state.RuntimeConfigScopeGlobal, DesiredValue: json.RawMessage("0"), ApplyMode: state.RuntimeConfigApplyHot,
		Reason: "browser run metal test on a small test host"}); err != nil {
		t.Fatalf("turn the sandbox disk floor off: %v", err)
	}
	d := newDesktopTool(t, ctx, h)
	id := openBrowserShop(t, ctx, d)
	runScriptedBrowserRun(t, ctx, d, id)
	runScriptedScreenshotsRun(t, ctx, d, id)
	logActionPhases(t, ctx, d, id)
	if key != "" {
		for _, view := range api.SandboxBrowserRunViews {
			for _, confirm := range api.SandboxBrowserRunConfirms {
				// The shop is signed in after the first run.
				runModelBrowserRun(t, ctx, d, id, key, view, confirm)
			}
		}
	}
	if _, err := d.http(ctx, http.MethodDelete, "/v1/sandboxes/"+id, nil, http.StatusOK); err != nil {
		t.Errorf("close the session: %v", err)
	}
	serveOneCallDNS(t)
	for _, view := range api.SandboxBrowserRunViews {
		runOneCallBrowserRun(t, ctx, d, root, view)
	}
}
