// adr: 20261124075005
package desktopscale

import "testing"

func TestTextOutput(t *testing.T) {
	out := `{"query":"Save","screen":"1920x1080","matches":[{"text":"Save","x":300,"y":150,"width":60,"height":3,"center_x":330,"center_y":151,"confidence":91,"exact":true}],"more":2}`
	got := TextOutput(out, 0, 0)
	a, ok := ParseTextAnswer(got)
	if !ok || a.Screen != "1280x720" || a.More != 2 || len(a.Matches) != 1 {
		t.Fatalf("TextOutput = %s", got)
	}
	if m := a.Matches[0]; m.X != 200 || m.Y != 100 || m.Width != 40 || m.Height != 2 || m.CenterX != 220 || m.CenterY != 101 || !m.Exact || m.Confidence != 91 {
		t.Errorf("match = %+v", m)
	}
	click := `{"query":"OK","screen":"1920x1080","clicked":{"text":"OK","x":30,"y":30,"width":30,"height":1,"center_x":45,"center_y":30,"confidence":80,"exact":true}}`
	if a, _ := ParseTextAnswer(TextOutput(click, 1920, 1080)); a.Clicked == nil || a.Clicked.CenterX != 30 || a.Clicked.Height != 1 {
		t.Errorf("clicked = %+v", a.Clicked)
	}
	for _, same := range []string{`{"query":"a","screen":"1280x800","matches":[]}`, "not json", `{"x":1}`} {
		if got := TextOutput(same, 1920, 1080); got != same {
			t.Errorf("TextOutput(%q) = %q", same, got)
		}
	}
}

func TestTextError(t *testing.T) {
	in := `gregale-desktop: 'Save' is on the screen 2 times: 'Save' at (300, 150); "it's Save" at (900, 600); click one by its x and y`
	want := `gregale-desktop: 'Save' is on the screen 2 times: 'Save' at (200, 100); "it's Save" at (600, 400); click one by its x and y`
	if got := TextError(in, 1920, 1080); got != want {
		t.Errorf("TextError = %q", got)
	}
	if got := TextError(in, 1280, 800); got != in {
		t.Errorf("unscaled TextError = %q", got)
	}
}
