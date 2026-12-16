//go:build metal

// adr: 20261210083758 §2 — a browser session reads the page it is on as
// compact Markdown for an extraction: the whole page, or every element a
// CSS selector matches. The model call is outboundd's and is not made here.
package fcvm

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

// sandboxExtractServer serves, on 127.0.0.1:8770 in the guest, /shop: a
// heading, two products, a hidden element and a script.
const sandboxExtractServer = `cat > /tmp/extract-server.py <<'PY'
import http.server
PAGE = (b"<html><head><title>Shop</title><script>var secret='do-not-read'</script></head><body>"
        b"<nav><a href='/'>Home</a></nav><h1>Kettles</h1>"
        b"<div class='item'><h2>Blue kettle</h2><p>Price: <b>19.99</b></p></div>"
        b"<p>between the items</p>"
        b"<div class='item'><h2>Red kettle</h2><p>Price: <b>24.50</b></p></div>"
        b"<div style='display:none'>hidden text</div></body></html>")
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = PAGE if self.path == "/shop" else b"ok"
        self.send_response(200)
        self.send_header("Content-Type", "text/html")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *a):
        pass
http.server.ThreadingHTTPServer(("127.0.0.1", 8770), H).serve_forever()
PY
setsid nohup python3 /tmp/extract-server.py >/tmp/extract-server.log 2>&1 < /dev/null &
for i in $(seq 50); do wget -qO /dev/null http://127.0.0.1:8770/ && exit 0; sleep 0.2; done
cat /tmp/extract-server.log; exit 1`

func TestMetalSandboxBrowserExtractReadsThePage(t *testing.T) {
	s := metalStorageStateSession(t, "sbx-web-extract")
	s.exec(sandboxExtractServer)
	s.act("navigate", "--timeout", "30", "--", "http://127.0.0.1:8770/shop")

	type page struct {
		URL       string `json:"url"`
		Title     string `json:"title"`
		Text      string `json:"text"`
		Truncated bool   `json:"truncated"`
	}
	var whole page
	if err := json.Unmarshal(s.act("extract", "--timeout", "30"), &whole); err != nil {
		t.Fatalf("extract output: %v", err)
	}
	if whole.URL != "http://127.0.0.1:8770/shop" || whole.Title != "Shop" || whole.Truncated {
		t.Fatalf("extract page = %+v", whole)
	}
	for _, want := range []string{"# Kettles", "## Blue kettle", "19.99", "## Red kettle", "24.50", "between the items", "[Home](http://127.0.0.1:8770/)"} {
		if !strings.Contains(whole.Text, want) {
			t.Errorf("the page text lacks %q:\n%s", want, whole.Text)
		}
	}
	for _, gone := range []string{"hidden text", "do-not-read"} {
		if strings.Contains(whole.Text, gone) {
			t.Errorf("%q leaked into the page text:\n%s", gone, whole.Text)
		}
	}

	var items page
	sel := base64.StdEncoding.EncodeToString([]byte(".item"))
	if err := json.Unmarshal(s.act("extract", "--selector-b64", sel, "--timeout", "30"), &items); err != nil {
		t.Fatalf("extract --selector output: %v", err)
	}
	if !strings.Contains(items.Text, "## Blue kettle") || !strings.Contains(items.Text, "## Red kettle") ||
		strings.Contains(items.Text, "between the items") || strings.Contains(items.Text, "# Kettles") {
		t.Fatalf("a selector should read every .item and nothing else:\n%s", items.Text)
	}
}
