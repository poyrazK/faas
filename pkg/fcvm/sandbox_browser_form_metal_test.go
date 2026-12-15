//go:build metal

// adr: 20261211201414 §1–§5 — a browser session acts on a page's elements
// by CSS selector, double- and right-clicks, drags (HTML5 drag and drop and
// a pointer-driven slider), sets a checkbox and an ARIA switch, and waits
// for an element to appear and for the network to go quiet.
package fcvm

import (
	"encoding/base64"
	"encoding/json"
	"testing"
)

// sandboxFormServer serves, on 127.0.0.1:8771 in the guest, /form, whose
// elements write what happened to them into the page title, and /slow,
// which answers after a second.
const sandboxFormServer = `cat > /tmp/form-server.py <<'PY'
import http.server, time
PAGE = b"""<html><head><title>ready</title></head><body style='margin:0'>
<button id=target ondblclick="document.title='dbl'" oncontextmenu="event.preventDefault(); document.title='ctx:' + event.button">Target</button>
<div id=card draggable=true ondragstart="event.dataTransfer.setData('text/plain', 'card')" style='width:80px;height:40px;background:#ccc'>Card</div>
<div id=zone ondragover='event.preventDefault()' ondrop="event.preventDefault(); document.title='drop:' + event.dataTransfer.getData('text/plain')" style='width:200px;height:80px;border:1px solid #000'>Zone</div>
<div style='position:relative;width:300px;height:20px;background:#eee'><div id=knob style='position:absolute;left:0;width:20px;height:20px;background:#333'></div></div>
<div id=end style='width:20px;height:20px;margin-left:260px;background:#9c9'>end</div>
<input type=checkbox id=terms onchange="document.title='terms:' + this.checked"><label for=terms>Terms</label>
<div id=sw role=switch aria-checked=false tabindex=0 onclick="this.setAttribute('aria-checked', String(this.getAttribute('aria-checked') !== 'true')); document.title='sw:' + this.getAttribute('aria-checked')">Wifi</div>
<input id=name oninput="document.title='n:' + this.value">
<button id=later onclick="setTimeout(() => { const p = document.createElement('p'); p.id = 'late'; p.textContent = 'late'; document.body.appendChild(p); }, 800)">Later</button>
<button id=fetch onclick="fetch('/slow').then(r => r.text()).then(t => { document.title = 'f:' + t; })">Fetch</button>
<script>
const knob = document.getElementById('knob');
let down = false;
knob.addEventListener('mousedown', () => { down = true; });
document.addEventListener('mousemove', e => { if (down) knob.style.left = Math.max(0, e.clientX - 10) + 'px'; });
document.addEventListener('mouseup', () => { if (down) { down = false; document.title = 'knob:' + (parseInt(knob.style.left) > 100); } });
</script></body></html>"""
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/slow":
            time.sleep(1)
            body = b"slow"
        else:
            body = PAGE if self.path == "/form" else b"ok"
        self.send_response(200)
        self.send_header("Content-Type", "text/html")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *a):
        pass
http.server.ThreadingHTTPServer(("127.0.0.1", 8771), H).serve_forever()
PY
setsid nohup python3 /tmp/form-server.py >/tmp/form-server.log 2>&1 < /dev/null &
for i in $(seq 50); do wget -qO /dev/null http://127.0.0.1:8771/ && exit 0; sleep 0.2; done
cat /tmp/form-server.log; exit 1`

func metalSelector(css string) string { return base64.StdEncoding.EncodeToString([]byte(css)) }

func TestMetalSandboxBrowserFormActions(t *testing.T) {
	s := metalStorageStateSession(t, "sbx-web-form")
	s.exec(sandboxFormServer)
	s.act("navigate", "--timeout", "30", "--", "http://127.0.0.1:8771/form")

	title := func() string {
		t.Helper()
		var page struct {
			Title string `json:"title"`
		}
		if out := s.act("snapshot"); json.Unmarshal(out, &page) != nil {
			t.Fatalf("snapshot output: %s", out)
		}
		return page.Title
	}
	steps := []struct {
		name string
		args []string
		want string
	}{
		{"right click", []string{"click", "--selector-b64", metalSelector("#target"), "--button", "right"}, "ctx:2"},
		{"double click", []string{"click", "--selector-b64", metalSelector("#target"), "--clicks", "2"}, "dbl"},
		{"html5 drag", []string{"drag", "--selector-b64", metalSelector("#card"), "--to-selector-b64", metalSelector("#zone")}, "drop:card"},
		{"pointer drag", []string{"drag", "--selector-b64", metalSelector("#knob"), "--to-selector-b64", metalSelector("#end")}, "knob:true"},
		{"check a checkbox", []string{"check", "--selector-b64", metalSelector("#terms"), "--checked", "true"}, "terms:true"},
		// Already checked: left alone, so the title stays.
		{"check it again", []string{"check", "--selector-b64", metalSelector("#terms"), "--checked", "true"}, "terms:true"},
		{"uncheck it", []string{"check", "--selector-b64", metalSelector("#terms"), "--checked", "false"}, "terms:false"},
		{"switch on", []string{"check", "--selector-b64", metalSelector("#sw"), "--checked", "true"}, "sw:true"},
		{"type by selector", []string{"type", "--selector-b64", metalSelector("#name"), "--", "hello"}, "n:hello"},
	}
	for _, st := range steps {
		s.act(st.args...)
		if got := title(); got != st.want {
			t.Fatalf("%s: title %q, want %q", st.name, got, st.want)
		}
	}

	// wait selector: #late appears 800 ms after the click.
	s.act("click", "--selector-b64", metalSelector("#later"))
	s.act("wait", "--for", "selector", "--selector-b64", metalSelector("#late"), "--timeout", "10")
	// network_idle: /slow answers after a second and then sets the title.
	s.act("click", "--selector-b64", metalSelector("#fetch"))
	s.act("wait", "--for", "network_idle", "--timeout", "10")
	if got := title(); got != "f:slow" {
		t.Fatalf("after network_idle the title is %q, want f:slow", got)
	}
}
