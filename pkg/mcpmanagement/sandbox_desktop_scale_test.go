// adr: 20261124075005
package mcpmanagement

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestDesktopFit(t *testing.T) {
	for _, c := range []struct{ w, h, iw, ih int }{
		{1024, 768, 1024, 768}, {1280, 800, 1280, 800}, {1920, 1080, 1280, 720},
		{1440, 900, 1280, 800}, {1280, 1024, 1000, 800}, {1600, 1200, 1067, 800},
	} {
		if iw, ih, _ := desktopFit(c.w, c.h); iw != c.iw || ih != c.ih {
			t.Errorf("desktopFit(%d, %d) = %dx%d, want %dx%d", c.w, c.h, iw, ih, c.iw, c.ih)
		}
	}
}

func TestDesktopScalePoint(t *testing.T) {
	n := func(v int) *int { return &v }
	for _, c := range []struct{ x, y, sx, sy int }{{0, 0, 0, 0}, {640, 360, 960, 540}, {1279, 719, 1919, 1079}} {
		x, y, err := desktopScalePoint(n(c.x), n(c.y), 1920, 1080, "x and y")
		if err != nil || *x != c.sx || *y != c.sy {
			t.Errorf("(%d,%d) -> (%v,%v) %v, want (%d,%d)", c.x, c.y, deref(x), deref(y), err, c.sx, c.sy)
		}
	}
	if _, _, err := desktopScalePoint(n(1280), n(5), 1920, 1080, "x and y"); err == nil || !strings.Contains(err.Error(), "1280x720 screenshot") {
		t.Fatalf("off the screenshot: %v", err)
	}
	// A screen that fits is not scaled: points are screen pixels.
	if x, y, err := desktopScalePoint(n(1000), n(700), 1024, 768, "x and y"); err != nil || *x != 1000 || *y != 700 {
		t.Fatalf("unscaled = %v %v %v", deref(x), deref(y), err)
	}
}

func deref(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestBoxDownscaleAverages(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 4, 2))
	for x := range 4 {
		for y := range 2 {
			v := uint8(0)
			if x%2 == 1 {
				v = 200
			}
			src.Set(x, y, color.RGBA{v, v, v, 255})
		}
	}
	dst := boxDownscale(src, 2, 1)
	if got := dst.RGBAAt(0, 0); got != (color.RGBA{100, 100, 100, 255}) {
		t.Fatalf("pixel = %v", got)
	}
}

func TestScaleDesktopTree(t *testing.T) {
	tree := "screen 1920x1080, 2 elements\n[1] frame \"Page\" @0,0 1920x1080\n  [2] button \"Go\" @960,540 90x30 actions=press\n"
	want := "screen 1280x720, 2 elements\n[1] frame \"Page\" @0,0 1280x720\n  [2] button \"Go\" @640,360 60x20 actions=press\n"
	if got := scaleDesktopTree(tree, 1920, 1080); got != want {
		t.Fatalf("tree =\n%s\nwant\n%s", got, want)
	}
	if got := scaleDesktopTree(tree, 1024, 768); got != tree {
		t.Fatal("a screen that fits had its tree rewritten")
	}
	// A box partly off the screen's left is scaled too; text in a name or
	// value that looks like a box is not.
	tree = "    [3] push button \"Save @300,150 90x30\" @-12,40 300x21 value=\"meet @300,150 1200x900\" focused\n" +
		"  [4] text \"say \\\"hi\\\" @3,3 3x3\"\n"
	want = "    [3] push button \"Save @300,150 90x30\" @-8,27 200x14 value=\"meet @300,150 1200x900\" focused\n" +
		"  [4] text \"say \\\"hi\\\" @3,3 3x3\"\n"
	if got := scaleDesktopTree(tree, 1920, 1080); got != want {
		t.Fatalf("tree =\n%s\nwant\n%s", got, want)
	}
}

// TestDesktopAnswerScreenSkipsAFittingScreen: a screen that fits is not
// decoded (its bytes are not even an image here) and is remembered with the
// scale it was asked for, which an act call without scale then follows.
func TestDesktopAnswerScreenSkipsAFittingScreen(t *testing.T) {
	m := &management{}
	shot := desktopShot{value: map[string]any{"screenshot": map[string]any{"width": 1024, "height": 768}}, image: &mcp.ImageContent{Data: []byte("not decoded")}}
	if _, _, err := m.desktopAnswerScreen("sbx-a", &shot, true, 75); err != nil {
		t.Fatal(err)
	}
	if !m.desktopActScaled("sbx-a", nil) || !m.desktopActScaled("sbx-none", nil) {
		t.Fatal("an act after a scaled screenshot, or with none, is not scaled")
	}
	big := desktopShot{value: map[string]any{"screenshot": map[string]any{"width": 1920, "height": 1080}}, image: &mcp.ImageContent{Data: []byte("not decoded")}}
	if _, _, err := m.desktopAnswerScreen("sbx-b", &big, false, 75); err != nil {
		t.Fatal(err)
	}
	f := false
	if m.desktopActScaled("sbx-b", nil) || m.desktopActScaled("sbx-a", &f) {
		t.Fatal("an act after a full-size screenshot, or with scale false, is scaled")
	}
	// Learning the size from gregale-desktop size keeps the scale asked for.
	m.desktopScreens.put("sbx-b", desktopScreenInfo{w: 1920, h: 1080})
	if m.desktopActScaled("sbx-b", nil) {
		t.Fatal("a size lookup forgot the last screenshot's scale")
	}
}

// TestLargeDesktopIsScaledAndPointsMapBack: a 1920x1080 desktop answers
// 1280x720 screenshots, and an act call's points are mapped back to the
// screen (ADR-20261124075005 amendment 16); scale false keeps both as the
// screen's.
func TestLargeDesktopIsScaledAndPointsMapBack(t *testing.T) {
	f := desktopFakeScreen(t, 1920, 1080)
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	size := func(res []byte) (int, int) {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(res))
		if err != nil {
			t.Fatal(err)
		}
		return cfg.Width, cfg.Height
	}

	res, out := desktopCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "tree": true})
	if res.IsError {
		t.Fatalf("screenshot = %v", out)
	}
	if w, h := size(resultImage(res).Data); w != 1280 || h != 720 {
		t.Fatalf("image %dx%d", w, h)
	}
	var shot map[string]int
	_ = json.Unmarshal(out["screenshot"], &shot)
	if shot["width"] != 1280 || shot["height"] != 720 || shot["screen_width"] != 1920 || shot["screen_height"] != 1080 {
		t.Fatalf("screenshot = %s", out["screenshot"])
	}
	if !strings.Contains(stringField(t, out, "tree"), "@1,1 20x13") {
		t.Fatalf("tree not scaled: %s", stringField(t, out, "tree"))
	}

	// The screenshot taught the server the screen: no size call.
	f.execs = nil
	res, out = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "drag", "x": 640, "y": 360,
		"to_x": 10, "to_y": 20, "settle_ms": 0})
	if res.IsError {
		t.Fatalf("drag = %v", out)
	}
	want := [][]any{{"act", "--settle-ms", "0", "--print-screenshot", "jpeg", "--quality", "75", "--", "drag", "960", "540", "15", "30"}}
	if got := execArgvs(f); !reflect.DeepEqual(got, want) {
		t.Fatalf("argvs = %v", got)
	}
	if w, h := size(resultImage(res).Data); w != 1280 || h != 720 {
		t.Fatalf("act image %dx%d", w, h)
	}
	if _, out = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "click", "x": 1500, "y": 10}); toolErrorCode(t, out) != "invalid_argument" {
		t.Fatalf("a point off the scaled screenshot = %v", out)
	}

	f.execs = nil
	res, out = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "click", "x": 1700, "y": 10,
		"scale": false, "settle_ms": 0})
	if res.IsError {
		t.Fatalf("scale false = %v", out)
	}
	if got := execArgvs(f)[0]; !reflect.DeepEqual(got[len(got)-3:], []any{"click", "1700", "10"}) {
		t.Fatalf("scale false argv = %v", got)
	}
	if w, _ := size(resultImage(res).Data); w != 1920 {
		t.Fatalf("scale false image width %d", w)
	}
}
