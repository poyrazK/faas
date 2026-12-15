package api

import (
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
)

// adr: 20261205144118 §2 — every preset is a viewport sessions accept, and
// a preset's user agent names the session's Chromium version.
func TestSandboxDevicePresetsAreValid(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range SandboxDevicePresets {
		if seen[p.Name] {
			t.Errorf("preset %s listed twice", p.Name)
		}
		seen[p.Name] = true
		if msg := ValidSandboxViewport(p.Viewport); msg != "" || p.Viewport.Scale == 0 {
			t.Errorf("preset %s: %q (scale %g)", p.Name, msg, p.Viewport.Scale)
		}
		if p.UserAgent != "" && (!ValidSandboxUserAgent(p.UserAgent) || !strings.Contains(p.UserAgent, SandboxUserAgentChrome)) {
			t.Errorf("preset %s: user agent %q", p.Name, p.UserAgent)
		}
		if p.Viewport.Mobile != (p.UserAgent != "") {
			t.Errorf("preset %s: a mobile preset sends a mobile user agent, a desktop one keeps desktop Chrome's", p.Name)
		}
	}
	if p, ok := LookupSandboxDevice("desktop"); !ok || p.Viewport.Width != 1280 || p.Viewport.Height != 800 {
		t.Errorf("desktop preset %+v; want today's 1280x800", p)
	}
}

func TestParseSandboxViewport(t *testing.T) {
	for in, want := range map[string]SandboxViewport{
		"390x844@3":   {Width: 390, Height: 844, Scale: 3},
		"1280x800":    {Width: 1280, Height: 800, Scale: 1},
		"412x915@2.5": {Width: 412, Height: 915, Scale: 2.5},
	} {
		if got, err := ParseSandboxViewport(in); err != nil || got != want {
			t.Errorf("%s: %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "390", "390x", "x844", "100x800", "5000x800", "1280x3000", "1280x800@0.5", "1280x800@5",
		"1280x800@NaN", "1280x800@Inf", "1280x800@", "axb"} {
		if v, err := ParseSandboxViewport(in); err == nil {
			t.Errorf("%q parsed as %+v; want an error", in, v)
		}
	}
}

func TestValidSandboxUserAgent(t *testing.T) {
	for ua, want := range map[string]bool{
		"Mozilla/5.0 (X11; Linux x86_64) Chrome/{chrome}": true,
		"a;b|c$(d)`e'f\"g": true,
		"":                 false,
		"tab\there":        false,
		"line\nbreak":      false,
		"ünïcode":          false,
		strings.Repeat("a", SandboxUserAgentMaxLen):   true,
		strings.Repeat("a", SandboxUserAgentMaxLen+1): false,
	} {
		if got := ValidSandboxUserAgent(ua); got != want {
			t.Errorf("%q: %v; want %v", ua, got, want)
		}
	}
}

// adr: 20261205144118 §3 — the device rides the start command's
// environment, and the user agent only base64-encoded.
func TestSandboxDeviceSettingsBrowserEnv(t *testing.T) {
	s := SandboxDeviceSettings{Viewport: &SandboxViewport{Width: 412, Height: 915, Scale: 2.625, Mobile: true},
		UserAgent: "UA $(reboot) 'x'"}
	if msg := s.Problem(); msg != "" {
		t.Fatalf("problem %q", msg)
	}
	want := "GREGALE_BROWSER_VIEWPORT=412x915@2.625 GREGALE_BROWSER_MOBILE=1 GREGALE_BROWSER_USER_AGENT_B64=VUEgJChyZWJvb3QpICd4Jw== "
	if got := s.BrowserEnv(); got != want {
		t.Errorf("env %q; want %q", got, want)
	}
	if (SandboxDeviceSettings{}).BrowserEnv() != "" || !(SandboxDeviceSettings{}).IsZero() {
		t.Error("unset settings carry an environment")
	}
	for _, bad := range []SandboxDeviceSettings{
		{UserAgent: "a\nb"},
		{Viewport: &SandboxViewport{Width: 1280, Height: 800}},
		{Viewport: &SandboxViewport{Width: 10, Height: 800, Scale: 1}},
		{Viewport: &SandboxViewport{Width: 1280, Height: 800, Scale: math.NaN()}},
	} {
		if bad.Problem() == "" {
			t.Errorf("%+v passed", bad)
		}
	}
}

// gregale-browser checks the device again against the bounds in
// limits.go; this keeps its copy of them the same.
func TestGuestDeviceBoundsMatchLimits(t *testing.T) {
	src, err := os.ReadFile("../../images/agent-base/gregale-browser.mjs")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		fmt.Sprintf("width >= %d && width <= %d && height >= %d && height <= %d && scale >= 1 && scale <= %g",
			SandboxViewportMinPx, SandboxViewportMaxWidthPx, SandboxViewportMinPx, SandboxViewportMaxHeightPx, SandboxViewportMaxScale),
		fmt.Sprintf("ua.length >= 1 && ua.length <= %d", SandboxUserAgentMaxLen),
	} {
		if !strings.Contains(string(src), want) {
			t.Errorf("gregale-browser.mjs does not check %q", want)
		}
	}
}
