//go:build metal

// adr: 20261208072512 §1–§2 — a browser session prints the page it is on to
// a PDF in /workspace, and captures the whole of a page taller than its
// viewport as one JPEG (cut at the maximum side, and saying so).
package fcvm

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// sandboxPDFServer serves, on 127.0.0.1:8769 in the guest, /tall (3000 CSS
// pixels high, two print pages) and /huge (20000, past the full-page cap).
const sandboxPDFServer = `cat > /tmp/pdf-server.py <<'PY'
import http.server
def page(h):
    return ("<html><head><title>tall</title><style>body{margin:0}</style></head><body>"
            "<div style='height:%dpx;background:linear-gradient(red,blue)'>top</div>"
            "<p style='page-break-before:always'>second page</p></body></html>" % h).encode()
PAGES = {"/tall": page(3000), "/huge": page(20000)}
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = PAGES.get(self.path, b"ok")
        self.send_response(200)
        self.send_header("Content-Type", "text/html")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *a):
        pass
http.server.ThreadingHTTPServer(("127.0.0.1", 8769), H).serve_forever()
PY
setsid nohup python3 /tmp/pdf-server.py >/tmp/pdf-server.log 2>&1 < /dev/null &
for i in $(seq 50); do wget -qO /dev/null http://127.0.0.1:8769/ && exit 0; sleep 0.2; done
cat /tmp/pdf-server.log; exit 1`

// jpegSize prints a JPEG's width and height, read from its SOF marker.
const jpegSize = `python3 - "$1" <<'PY'
import struct, sys
b = open(sys.argv[1], "rb").read()
i = 2
while i < len(b):
    m, n = b[i + 1], struct.unpack(">H", b[i + 2:i + 4])[0]
    if m in (0xC0, 0xC1, 0xC2):
        h, w = struct.unpack(">HH", b[i + 5:i + 9])
        print(w, h)
        break
    i += 2 + n
PY`

// pdfPages prints the number of page objects in a PDF, looking inside its
// Flate streams too (Chromium keeps them in compressed object streams).
const pdfPages = `python3 - "$1" <<'PY'
import re, sys, zlib
b = open(sys.argv[1], "rb").read()
parts = [b]
for m in re.finditer(rb"stream\r?\n", b):
    try:
        parts.append(zlib.decompressobj().decompress(b[m.end():]))
    except zlib.error:
        pass
print(sum(len(re.findall(rb"/Type\s*/Page\b", x)) for x in parts))
PY`

func TestMetalSandboxBrowserPDFAndFullPage(t *testing.T) {
	s := metalStorageStateSession(t, "sbx-web-pdf")
	s.exec(sandboxPDFServer)
	s.act("navigate", "--timeout", "30", "--", "http://127.0.0.1:8769/tall")

	var printed struct {
		Path  string `json:"path"`
		Bytes int64  `json:"bytes"`
	}
	opts := `{"format":"A4","landscape":true,"print_background":true,"margin":{"top":"1cm","bottom":"1cm"},"page_ranges":"1-2","outline":true}`
	if err := json.Unmarshal(s.act("pdf", "--path", "/workspace/out/page.pdf", "--", opts), &printed); err != nil {
		t.Fatalf("pdf output: %v", err)
	}
	if printed.Path != "/workspace/out/page.pdf" || printed.Bytes < 1000 {
		t.Fatalf("pdf %+v", printed)
	}
	got := strings.Fields(s.exec("head -c 5 /workspace/out/page.pdf; echo; stat -c '%s %a' /workspace/out/page.pdf; set -- /workspace/out/page.pdf\n" + pdfPages))
	if len(got) < 4 || got[0] != "%PDF-" || got[1] != strconv.FormatInt(printed.Bytes, 10) || got[2] != "600" {
		t.Fatalf("pdf file: %q (reported %d bytes)", got, printed.Bytes)
	}
	if pages, _ := strconv.Atoi(got[3]); pages != 2 {
		t.Fatalf("pdf has %d pages, want 2 (page_ranges 1-2)", pages)
	}

	var shot struct {
		ScreenshotBytes   int64 `json:"screenshot_bytes"`
		ScreenshotClipped bool  `json:"screenshot_clipped"`
	}
	if err := json.Unmarshal(s.act("navigate", "--timeout", "30", "--screenshot", "/workspace/.gregale-screenshot-11111111-1111-4111-8111-111111111111.jpg", "--full-page", "--", "http://127.0.0.1:8769/tall"), &shot); err != nil {
		t.Fatalf("full-page output: %v", err)
	}
	if shot.ScreenshotBytes < 1 || shot.ScreenshotBytes > 1<<20 || shot.ScreenshotClipped {
		t.Fatalf("full page %+v", shot)
	}
	size := strings.Fields(s.exec("set -- /workspace/.gregale-screenshot-11111111-1111-4111-8111-111111111111.jpg\n" + jpegSize))
	if len(size) != 2 {
		t.Fatalf("jpeg size: %q", size)
	}
	if h, _ := strconv.Atoi(size[1]); h < 3000 {
		t.Fatalf("full-page image is %sx%s, want at least 3000 high", size[0], size[1])
	}

	shot.ScreenshotClipped = false
	if err := json.Unmarshal(s.act("navigate", "--timeout", "30", "--screenshot", "/workspace/.gregale-screenshot-22222222-2222-4222-8222-222222222222.jpg", "--full-page", "--", "http://127.0.0.1:8769/huge"), &shot); err != nil {
		t.Fatalf("huge output: %v", err)
	}
	if !shot.ScreenshotClipped {
		t.Fatalf("a 20000 px page was not reported clipped: %+v", shot)
	}
	if shot.ScreenshotBytes > 0 {
		size = strings.Fields(s.exec("set -- /workspace/.gregale-screenshot-22222222-2222-4222-8222-222222222222.jpg\n" + jpegSize))
		if h, _ := strconv.Atoi(size[len(size)-1]); h > 16384 {
			t.Fatalf("clipped image is %v high, over the 16384 cap", size)
		}
	}
}
