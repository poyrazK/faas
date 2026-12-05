package api

import (
	"encoding/base64"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Sandbox browser viewport and device emulation (ADR-20261205144118).

// SandboxViewport is the size a browser session's pages render at: CSS
// pixels, the device scale (1 when 0 on a request) and whether the device
// is mobile, which also emulates touch.
type SandboxViewport struct {
	Width  int     `json:"width"`
	Height int     `json:"height"`
	Scale  float64 `json:"scale,omitempty"`
	Mobile bool    `json:"mobile,omitempty"`
}

// SandboxDevicePreset is a named device (ADR-20261205144118 §2). An empty
// UserAgent keeps the desktop Chrome one; {chrome} in it is the session's
// Chromium version.
type SandboxDevicePreset struct {
	Name      string          `json:"name"`
	Viewport  SandboxViewport `json:"viewport"`
	UserAgent string          `json:"user_agent,omitempty"`
}

// SandboxUserAgentChrome is the placeholder for the session's Chromium
// version in a user agent.
const SandboxUserAgentChrome = "{chrome}"

const (
	uaIOS     = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/{chrome} Mobile/15E148 Safari/604.1"
	uaIPad    = "Mozilla/5.0 (iPad; CPU OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/{chrome} Mobile/15E148 Safari/604.1"
	uaAndroid = "Mozilla/5.0 (Linux; Android 14; %s) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/{chrome} Mobile Safari/537.36"
)

// SandboxDevicePresets are the devices a session may name, in the order
// the CLI lists them.
var SandboxDevicePresets = []SandboxDevicePreset{
	{Name: "desktop", Viewport: SandboxViewport{Width: 1280, Height: 800, Scale: 1}},
	{Name: "desktop-hd", Viewport: SandboxViewport{Width: 1920, Height: 1080, Scale: 1}},
	{Name: "laptop-hidpi", Viewport: SandboxViewport{Width: 1440, Height: 900, Scale: 2}},
	{Name: "iphone-15", Viewport: SandboxViewport{Width: 393, Height: 852, Scale: 3, Mobile: true}, UserAgent: uaIOS},
	{Name: "iphone-se", Viewport: SandboxViewport{Width: 375, Height: 667, Scale: 2, Mobile: true}, UserAgent: uaIOS},
	{Name: "pixel-8", Viewport: SandboxViewport{Width: 412, Height: 915, Scale: 2.625, Mobile: true}, UserAgent: fmt.Sprintf(uaAndroid, "Pixel 8")},
	{Name: "galaxy-s24", Viewport: SandboxViewport{Width: 360, Height: 780, Scale: 3, Mobile: true}, UserAgent: fmt.Sprintf(uaAndroid, "SM-S921B")},
	{Name: "ipad", Viewport: SandboxViewport{Width: 820, Height: 1180, Scale: 2, Mobile: true}, UserAgent: uaIPad},
}

// LookupSandboxDevice is the preset called name.
func LookupSandboxDevice(name string) (SandboxDevicePreset, bool) {
	for _, p := range SandboxDevicePresets {
		if p.Name == name {
			return p, true
		}
	}
	return SandboxDevicePreset{}, false
}

// SandboxDeviceNames are the presets' names.
func SandboxDeviceNames() []string {
	out := make([]string, len(SandboxDevicePresets))
	for i, p := range SandboxDevicePresets {
		out[i] = p.Name
	}
	return out
}

// ValidSandboxViewport says why v is not a viewport a session takes, or ""
// when it is. A zero Scale is 1.
func ValidSandboxViewport(v SandboxViewport) string {
	switch {
	case v.Width < SandboxViewportMinPx || v.Width > SandboxViewportMaxWidthPx:
		return fmt.Sprintf("viewport.width must be between %d and %d", SandboxViewportMinPx, SandboxViewportMaxWidthPx)
	case v.Height < SandboxViewportMinPx || v.Height > SandboxViewportMaxHeightPx:
		return fmt.Sprintf("viewport.height must be between %d and %d", SandboxViewportMinPx, SandboxViewportMaxHeightPx)
	case math.IsNaN(v.Scale) || v.Scale != 0 && (v.Scale < 1 || v.Scale > SandboxViewportMaxScale):
		return fmt.Sprintf("viewport.scale must be between 1 and %g", SandboxViewportMaxScale)
	}
	return ""
}

// ValidSandboxUserAgent reports whether s is a user agent a session takes:
// 1–SandboxUserAgentMaxLen printable ASCII characters.
func ValidSandboxUserAgent(s string) bool {
	if s == "" || len(s) > SandboxUserAgentMaxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// ParseSandboxViewport parses WxH[@scale], as the CLI takes it.
func ParseSandboxViewport(s string) (SandboxViewport, error) {
	size, scale, hasScale := strings.Cut(s, "@")
	ws, hs, ok := strings.Cut(size, "x")
	w, errW := strconv.Atoi(ws)
	h, errH := strconv.Atoi(hs)
	if !ok || errW != nil || errH != nil {
		return SandboxViewport{}, fmt.Errorf("viewport %q is not WIDTHxHEIGHT[@SCALE], such as 390x844@3", s)
	}
	v := SandboxViewport{Width: w, Height: h, Scale: 1}
	if hasScale {
		f, err := strconv.ParseFloat(scale, 64)
		if err != nil || math.IsInf(f, 0) {
			return SandboxViewport{}, fmt.Errorf("viewport %q has a scale that is not a number", s)
		}
		v.Scale = f
	}
	if msg := ValidSandboxViewport(v); msg != "" {
		return SandboxViewport{}, fmt.Errorf("%s", msg)
	}
	return v, nil
}

// SandboxDeviceSettings is a browser session's stored device as it travels
// to the node (ADR-20261205144118 §3). The zero value is unset: the guest
// keeps 1280×800 desktop Chrome.
type SandboxDeviceSettings struct {
	Viewport  *SandboxViewport
	UserAgent string
}

// IsZero reports whether nothing is set.
func (s SandboxDeviceSettings) IsZero() bool { return s.Viewport == nil && s.UserAgent == "" }

// Problem says why s may not reach a guest's start command, or "".
func (s SandboxDeviceSettings) Problem() string {
	switch {
	case s.UserAgent != "" && !ValidSandboxUserAgent(s.UserAgent):
		return fmt.Sprintf("user_agent must be 1 to %d printable ASCII characters", SandboxUserAgentMaxLen)
	case s.Viewport != nil && s.Viewport.Scale == 0:
		return "viewport.scale must be set"
	case s.Viewport != nil:
		return ValidSandboxViewport(*s.Viewport)
	}
	return ""
}

// BrowserEnv is the environment gregale-browser's start command takes for
// s, each assignment followed by a space; "" when s is unset. The user
// agent travels base64-encoded, so no character of it reaches the shell.
func (s SandboxDeviceSettings) BrowserEnv() string {
	var b strings.Builder
	if v := s.Viewport; v != nil {
		b.WriteString(fmt.Sprintf("GREGALE_BROWSER_VIEWPORT=%dx%d@%s ", v.Width, v.Height, strconv.FormatFloat(v.Scale, 'f', -1, 64)))
		if v.Mobile {
			b.WriteString("GREGALE_BROWSER_MOBILE=1 ")
		}
	}
	if s.UserAgent != "" {
		b.WriteString("GREGALE_BROWSER_USER_AGENT_B64=" + base64.StdEncoding.EncodeToString([]byte(s.UserAgent)) + " ")
	}
	return b.String()
}
