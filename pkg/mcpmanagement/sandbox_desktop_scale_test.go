// adr: 20261124075005
package mcpmanagement

import (
	"bytes"
	"encoding/json"
	"image"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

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

// TestDesktopZoom: zoom answers a region of the last screenshot at the
// screen's own pixels, mapped from the scaled screenshot unless the last
// one was full size, and leaves the act tool's scale as it was
// (ADR-20261124075005 amendment 19).
func TestDesktopZoom(t *testing.T) {
	f := desktopFakeScreen(t, 1920, 1080)
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	zoom := func(z, extra map[string]any) (*mcp.CallToolResult, map[string]json.RawMessage) {
		args := map[string]any{"sandbox_id": "sbx-desktop", "zoom": z}
		for k, v := range extra {
			args[k] = v
		}
		return desktopCall(t, cs, "gregale_screenshot_sandbox_desktop", args)
	}
	res, out := zoom(map[string]any{"x": 100, "y": 50, "width": 101, "height": 21}, nil)
	if res.IsError {
		t.Fatalf("zoom = %v", out)
	}
	var region map[string]any
	_ = json.Unmarshal(out["zoom"], &region)
	if region["x"] != float64(150) || region["y"] != float64(75) || region["width"] != float64(152) || region["height"] != float64(32) ||
		region["image_width"] != float64(152) || region["image_height"] != float64(32) || region["screen_width"] != float64(1920) {
		t.Fatalf("zoom = %s", out["zoom"])
	}
	// The crop is not answered as a screenshot: act points stay on the last one.
	if _, ok := out["screenshot"]; ok {
		t.Fatalf("zoom answered a screenshot: %s", out["screenshot"])
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(resultImage(res).Data))
	if err != nil || cfg.Width != 152 || cfg.Height != 32 {
		t.Fatalf("zoom image %v %v", cfg, err)
	}
	// A region larger than 1280x800 is scaled down to fit it.
	res, out = zoom(map[string]any{"x": 0, "y": 0, "width": 1280, "height": 720}, map[string]any{"format": "png"})
	if cfg, _, err = image.DecodeConfig(bytes.NewReader(resultImage(res).Data)); res.IsError || err != nil || cfg.Width != 1280 || cfg.Height != 720 {
		t.Fatalf("whole-screen zoom %v %v %v", cfg, err, out)
	}
	if _, out = zoom(map[string]any{"x": 1200, "y": 0, "width": 100, "height": 10}, nil); toolErrorCode(t, out) != "invalid_argument" {
		t.Fatalf("a zoom off the scaled screenshot = %v", out)
	}
	if _, out = zoom(map[string]any{"x": int64(1) << 62, "y": 0, "width": 1, "height": 1}, nil); toolErrorCode(t, out) != "invalid_argument" {
		t.Fatalf("a zoom at a huge x = %v", out)
	}
	if _, out = zoom(map[string]any{"x": 0, "y": 0, "width": 10, "height": 10}, map[string]any{"tree": true}); toolErrorCode(t, out) != "invalid_argument" {
		t.Fatalf("zoom with a tree = %v", out)
	}
	// After a full-size screenshot the region is in screen pixels, and
	// stays so: a zoom does not change the scale.
	if res, out = desktopCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "scale": false}); res.IsError {
		t.Fatalf("full-size screenshot = %v", out)
	}
	for range 2 {
		if _, out = zoom(map[string]any{"x": 1800, "y": 1000, "width": 120, "height": 80}, nil); !strings.Contains(string(out["zoom"]), `"x":1800`) {
			t.Fatalf("full-size zoom = %v", out)
		}
	}
}
