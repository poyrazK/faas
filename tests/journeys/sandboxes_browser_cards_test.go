package journeys

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Card details in a real Stripe field, end to end against a deployed
// Gregale (ADR-20261128180713 §4): a session that may type into payment
// frames loads a page with Stripe's card number Element, types one of
// Stripe's test numbers, and takes a screenshot, a Playwright MCP
// screenshot, a PDF and a recording. Then it does the same with another
// test number of the same length and brand.
//
// Covered, both numbers draw the same dots, so the field's pixels match; the
// page's own field below it, typed with the same numbers and never covered,
// shows that two numbers do differ. Nothing is charged: the page uses the
// publishable sample key of Stripe's public docs and submits nothing.
//
// The page is a mocked answer for example.com, so the journey needs request
// rules, and egress to js.stripe.com. The guest change ships with the
// agent-base image; an older image fails these checks.
func TestSandboxBrowserCardDetails(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sbxc"), top: t}
	c := &browserCards{r: &browserRecording{b: &browserFeatures{j: j}}, shots: map[string]image.Image{}}
	s := newStory(t)
	if !s.step("create_checkout_session", c.create) {
		return
	}
	if j.id == "" {
		t.Skip("recorded browser sessions with request rules are not offered here")
	}
	if !s.step("type_card_numbers", c.typeNumbers) {
		return
	}
	s.check("screenshots_hide_the_number", func(t *testing.T) { c.hidden(t, "snapshot") })
	s.check("playwright_mcp_hides_the_number", func(t *testing.T) { c.hidden(t, "mcp") })
	s.check("snapshot_text_leaves_it_out", c.textLeavesItOut)
	s.check("pdf_prints", c.pdf)
	if s.step("recording_finished", c.finish) {
		s.check("recording_hides_the_number", c.recordingHides)
	}
}

const cardPageURL = "https://example.com/gregale-e2e-card"

// cardNumbers are two of Stripe's Visa test numbers, 16 digits each.
var cardNumbers = []string{"4242424242424242", "4000056655665556"}

// The page's two fields, inside their borders, at the session's 1280x800.
var (
	cardFieldBox = image.Rect(44, 44, 536, 78)
	ownFieldBox  = image.Rect(44, 124, 536, 158)
)

const cardPage = `<!doctype html><title>loading</title><style>body{margin:0}#n,#own{position:absolute;left:40px;width:500px;height:40px;` +
	`box-sizing:border-box;border:1px solid #888}#n{top:40px}#own{top:120px;font-size:28px}</style>` +
	`<div id=n></div><input id=own aria-label="Own field"><button id=done style="position:absolute;top:220px;left:40px">Done</button>` +
	`<script src="https://js.stripe.com/v3/"></script><script>` +
	`const n=Stripe('pk_test_TYooMQauvdEDq54NiTphI7jx').elements().create('cardNumber',{style:{base:{fontSize:'28px'}}});` +
	`n.on('ready',()=>{document.title='ready'});n.on('change',(e)=>{document.title=e.complete?'complete':'typing'});n.mount('#n');</script>`

type browserCards struct {
	r *browserRecording
	// shots are the pictures, by "<how>/<number>"; text is the snapshots'.
	shots map[string]image.Image
	text  string
}

func (c *browserCards) create(t *testing.T) {
	j := c.r.b.j
	j.key, _ = j.tg.scopedKeyWithID(t, j.cleanupOwner(t), "sandbox", "deploy:write", "sandboxes:write")
	res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes", map[string]any{"browser": true, "ram_mb": 2048, "record": true,
		"network": map[string]any{"mode": "web"}, "allow_payment_frames": true, "preset": "codex",
		"labels": map[string]string{"e2ej": j.label},
		"request_rules": []map[string]any{{"id": "page", "url": cardPageURL, "action": "mock", "status": 200,
			"headers": map[string]string{"Content-Type": "text/html"}, "body": cardPage}}}, j.key)
	if res.err != nil || res.status/100 != 2 {
		j.skipUnavailable(t, res)
		if code := problemCode(res.body); code == "sandbox_browser_request_rules_unavailable" || code == "sandbox_unsupported" ||
			code == "agent_limit" || notReleased(code, res.body) {
			t.Skipf("not offered here: %s", tail(string(res.body), 300))
		}
		t.Fatalf("create the checkout session: %s", j.tg.redact(res.String()))
	}
	var v sandboxView
	if json.Unmarshal(res.body, &v) != nil || v.ID == "" {
		t.Fatalf("create answered no id: %s", tail(string(res.body), 500))
	}
	j.id = v.ID
	key, id := j.key, v.ID
	j.cleanupOwner(t).Cleanup(func() {
		j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id+"/recording", nil, key)
		j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, key)
	})
	j.token = j.waitReady(t, j.id)
}

// typeNumbers takes the pictures of the empty field, then of each number
// typed into Stripe's field and the page's own.
func (c *browserCards) typeNumbers(t *testing.T) {
	b := c.r.b
	for i, number := range cardNumbers {
		b.mustAct(t, map[string]any{"kind": "navigate", "url": cardPageURL})
		c.waitTitle(t, "ready")
		if i == 0 {
			c.shoot(t, "empty")
		}
		b.mustAct(t, map[string]any{"kind": "type", "ref": b.ref(t, "textbox", "Credit or debit card number"), "text": number})
		c.waitTitle(t, "complete")
		b.mustAct(t, map[string]any{"kind": "type", "ref": b.ref(t, "textbox", "Own field"), "text": number})
		// No caret blinks in either field.
		b.mustAct(t, map[string]any{"kind": "click", "ref": b.ref(t, "button", "Done")})
		c.shoot(t, number)
	}
	// The recorder keeps the page as it now is.
	b.mustAct(t, map[string]any{"kind": "wait", "wait_for": "ms", "wait_ms": 4000})
}

func (c *browserCards) waitTitle(t *testing.T, want string) {
	t.Helper()
	got := ""
	for range 20 {
		if got = c.r.b.title(t); got == want {
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("the page's title is %q, want %q: Stripe's field did not get there", got, want)
}

// shoot keeps a screenshot of the browser's own and one of Playwright MCP's.
func (c *browserCards) shoot(t *testing.T, name string) {
	t.Helper()
	b := c.r.b
	for how, body := range map[string]map[string]any{
		"snapshot": {"kind": "snapshot", "screenshot": true},
		"mcp":      {"kind": "mcp", "tool": "browser_take_screenshot", "arguments": map[string]any{}},
	} {
		end := b.mustAct(t, body)
		if end.ScreenshotURL == "" {
			t.Fatalf("%s kept no screenshot: %s", how, tail(string(end.Result)+end.Output, 300))
		}
		img, err := jpeg.Decode(bytes.NewReader(b.download(t, end.ScreenshotURL)))
		if err != nil {
			t.Fatalf("%s: the screenshot is not a JPEG: %v", how, err)
		}
		c.shots[how+"/"+name] = img
		if how == "snapshot" {
			c.text += string(end.Result)
		}
	}
}

// pixelsApart counts the pixels of box whose brightness differs between a
// and b by more than JPEG noise.
func pixelsApart(a, b image.Image, box image.Rectangle) int {
	n := 0
	for y := box.Min.Y; y < box.Max.Y; y++ {
		for x := box.Min.X; x < box.Max.X; x++ {
			if d := brightness(a, x, y) - brightness(b, x, y); d > 80 || d < -80 {
				n++
			}
		}
	}
	return n
}

func brightness(m image.Image, x, y int) int {
	r, g, b, _ := m.At(m.Bounds().Min.X+x, m.Bounds().Min.Y+y).RGBA()
	return int((r*299 + g*587 + b*114) / 1000 >> 8)
}

// Digits of a 28 px number change hundreds of pixels; the same dots change
// next to none.
const (
	cardPixelsSame   = 25
	cardPixelsDiffer = 150
)

// hidden: the two numbers' pictures match in Stripe's field, where dots are
// drawn, and differ in the page's own.
func (c *browserCards) hidden(t *testing.T, how string) {
	a, b, empty := c.shots[how+"/"+cardNumbers[0]], c.shots[how+"/"+cardNumbers[1]], c.shots[how+"/empty"]
	if own := pixelsApart(a, b, ownFieldBox); own < cardPixelsDiffer {
		t.Fatalf("the page's own field differs in only %d pixels, so the pictures prove nothing", own)
	}
	if n := pixelsApart(a, b, cardFieldBox); n > cardPixelsSame {
		t.Errorf("Stripe's field differs in %d pixels between two card numbers: the number shows", n)
	}
	if n := pixelsApart(a, empty, cardFieldBox); n <= cardPixelsSame {
		t.Errorf("Stripe's field looks empty (%d pixels): the number was not typed, or no dots were drawn", n)
	}
}

// textLeavesItOut: the numbers are in the snapshots once each, as the page's
// own field's value.
func (c *browserCards) textLeavesItOut(t *testing.T) {
	for _, number := range cardNumbers {
		if n := strings.Count(strings.ReplaceAll(c.text, " ", ""), number); n != 1 {
			t.Errorf("a card number is in the snapshots %d times, want once, from the page's own field", n)
		}
	}
}

// pdf: the page still prints with a filled payment field. What it draws is
// covered by the guest's own tests.
func (c *browserCards) pdf(t *testing.T) {
	if end := c.r.b.mustAct(t, map[string]any{"kind": "pdf"}); end.PDFURL == "" {
		t.Errorf("the page was not printed: %s", tail(string(end.Result)+end.Output, 300))
	}
}

func (c *browserCards) finish(t *testing.T) {
	j := c.r.b.j
	if res := j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+j.id, nil, j.key); res.err != nil || res.status/100 != 2 {
		t.Fatalf("close the session: %s", j.tg.redact(res.String()))
	}
	c.r.waitFinished(t)
}

// recordingHides: in every recorded frame where the page's own field shows a
// typed number, Stripe's field shows dots or nothing. A frame caught
// mid-typing matches no picture of the own field and is not judged.
func (c *browserCards) recordingHides(t *testing.T) {
	judged := 0
	for _, seg := range c.r.rec.Segments {
		for name, frame := range segmentFrames(t, c.r.b.download(t, seg.URL)) {
			if frame.Bounds().Dx() != 1280 {
				t.Fatalf("frame %s is %v, want 1280 wide", name, frame.Bounds())
			}
			for _, number := range cardNumbers {
				shot := c.shots["snapshot/"+number]
				if pixelsApart(frame, shot, ownFieldBox) > cardPixelsSame {
					continue
				}
				judged++
				if n := pixelsApart(frame, shot, cardFieldBox); n > cardPixelsSame {
					t.Errorf("segment %d frame %s: Stripe's field differs from its dots in %d pixels", seg.N, name, n)
				}
			}
		}
	}
	if judged == 0 {
		t.Error("no recorded frame shows a filled page, so the recording proves nothing")
	}
	t.Logf("judged %d recorded frames", judged)
}

// segmentFrames are the JPEG frames of a recording segment's tar.gz.
func segmentFrames(t *testing.T, raw []byte) map[string]image.Image {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("the segment is not gzip: %v", err)
	}
	frames := map[string]image.Image{}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return frames
		}
		if err != nil {
			t.Fatalf("read the segment: %v", err)
		}
		if !strings.HasSuffix(h.Name, ".jpg") {
			continue
		}
		img, err := jpeg.Decode(tr)
		if err != nil {
			t.Fatalf("frame %s is not a JPEG: %v", h.Name, err)
		}
		frames[h.Name] = img
	}
}
