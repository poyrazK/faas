package agentd_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/desktopscale"
)

// adr: 20261215080439 §4 — each computer toolset member runs as its desktop
// action, its points moved from the scaled screenshot the model saw to the
// screen; members the desktop cannot run answer the model why.
func TestDesktopRunActionMapsMembers(t *testing.T) {
	const w, h = 2560, 1600 // the model sees 1280x800, so points double
	for _, tc := range []struct {
		member, input, kind, refusal string
		check                        func(t *testing.T, x, y, toX, toY *int, button string, double, triple bool, amount int, keys []string)
	}{
		{member: "screenshot", input: `{}`, kind: "desktop_screenshot"},
		{member: "left_click", input: `{"coordinate":[10,20]}`, kind: "desktop_click",
			check: func(t *testing.T, x, y, _, _ *int, button string, _, _ bool, _ int, _ []string) {
				if *x != 21 || *y != 41 || button != "" {
					t.Fatalf("click at %d,%d button %q", *x, *y, button)
				}
			}},
		{member: "right_click", input: `{"coordinate":[1,1]}`, kind: "desktop_click",
			check: func(t *testing.T, _, _, _, _ *int, button string, _, _ bool, _ int, _ []string) {
				if button != "right" {
					t.Fatalf("button %q", button)
				}
			}},
		{member: "triple_click", input: `{"coordinate":[1,1]}`, kind: "desktop_click",
			check: func(t *testing.T, _, _, _, _ *int, _ string, _, triple bool, _ int, _ []string) {
				if !triple {
					t.Fatal("not a triple click")
				}
			}},
		{member: "left_click", input: `{"coordinate":[1,1],"text":"shift"}`, refusal: "modifier"},
		{member: "left_click", input: `{}`, refusal: "coordinate"},
		{member: "left_click", input: `{"coordinate":[2000,10]}`, refusal: "1280x800"},
		{member: "left_click_drag", input: `{"start_coordinate":[1,2],"coordinate":[3,4]}`, kind: "desktop_drag",
			check: func(t *testing.T, x, y, toX, toY *int, _ string, _, _ bool, _ int, _ []string) {
				if *x != 3 || *y != 5 || *toX != 7 || *toY != 9 {
					t.Fatalf("drag %d,%d -> %d,%d", *x, *y, *toX, *toY)
				}
			}},
		{member: "scroll", input: `{"scroll_direction":"down","scroll_amount":500}`, kind: "desktop_scroll",
			check: func(t *testing.T, x, _, _, _ *int, _ string, _, _ bool, amount int, _ []string) {
				if x != nil || amount < 1 || amount >= 500 {
					t.Fatalf("scroll at %v amount %d", x, amount)
				}
			}},
		{member: "key", input: `{"text":"ctrl+l","repeat":3}`, kind: "desktop_key",
			check: func(t *testing.T, _, _, _, _ *int, _ string, _, _ bool, _ int, keys []string) {
				if strings.Join(keys, " ") != "ctrl+l ctrl+l ctrl+l" {
					t.Fatalf("keys %q", keys)
				}
			}},
		{member: "type", input: `{"text":"hello"}`, kind: "desktop_type"},
		{member: "zoom", input: `{"region":[0,0,100,50]}`, kind: "desktop_screenshot"},
		{member: "zoom", input: `{"region":[10,10,10,10]}`, refusal: "non-empty"},
		{member: "hold_key", input: `{"text":"a","duration":1}`, refusal: "not available"},
	} {
		t.Run(tc.member+tc.input, func(t *testing.T) {
			kind, args, crop, refusal := agentd.DesktopRunAction(tc.member, json.RawMessage(tc.input), w, h)
			if tc.refusal != "" {
				if !strings.Contains(refusal, tc.refusal) {
					t.Fatalf("refusal %q, want it to mention %q", refusal, tc.refusal)
				}
				return
			}
			if refusal != "" || kind != tc.kind {
				t.Fatalf("got %q (refusal %q), want %q", kind, refusal, tc.kind)
			}
			if kind == "desktop_screenshot" && !args.Screenshot {
				t.Fatalf("%s does not ask vmmd for the screen", tc.member)
			}
			if tc.member == "zoom" && (crop == nil || crop.Width != 200 || crop.Height != 100) {
				t.Fatalf("zoom crop %+v", crop)
			}
			if tc.check != nil {
				tc.check(t, args.X, args.Y, args.ToX, args.ToY, args.Button, args.Double, args.Triple, args.Amount, args.Keys)
			}
		})
	}
}

// adr: 20261215080439 §4 — the model gets screenshots scaled to fit
// 1280x800, and a zoom's region at the screen's own pixels.
func TestDesktopRunImageScalesForTheModel(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1920, 1080)), nil); err != nil {
		t.Fatal(err)
	}
	size := func(b64 string) (int, int) {
		raw, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		return cfg.Width, cfg.Height
	}
	full, err := agentd.DesktopRunImage(buf.Bytes(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if w, h := size(full); w != 1280 || h != 720 {
		t.Fatalf("scaled to %dx%d", w, h)
	}
	zoom, err := agentd.DesktopRunImage(buf.Bytes(), &desktopscale.Region{X: 0, Y: 0, Width: 400, Height: 200})
	if err != nil {
		t.Fatal(err)
	}
	if w, h := size(zoom); w != 400 || h != 200 {
		t.Fatalf("zoom is %dx%d", w, h)
	}
	if _, err := agentd.DesktopRunImage([]byte("not a jpeg"), nil); err == nil {
		t.Fatal("decoded a non-JPEG")
	}
}
