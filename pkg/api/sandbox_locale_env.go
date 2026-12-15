package api

import (
	"strconv"
	"strings"
)

// SandboxLocaleSettings is a session's stored locale, timezone and location
// as they travel to the node (ADR-20261204171327 §3–4). The zero value is
// unset.
type SandboxLocaleSettings struct {
	Locale   string
	Timezone string
	Geo      *SandboxGeolocation
}

// IsZero reports whether nothing is set.
func (s SandboxLocaleSettings) IsZero() bool {
	return s.Locale == "" && s.Timezone == "" && s.Geo == nil
}

// Problem says why s may not reach a guest's start command, or "": every
// value is checked against its pattern, so none carries shell syntax.
func (s SandboxLocaleSettings) Problem() string {
	switch {
	case s.Locale != "" && !ValidSandboxLocale(s.Locale):
		return "locale is not a BCP 47 tag"
	case s.Timezone != "" && !ValidSandboxTimezoneName(s.Timezone):
		return "timezone is not an IANA zone name"
	case s.Geo != nil && s.Geo.Accuracy < 1:
		return "geolocation.accuracy must be at least 1"
	case s.Geo != nil:
		return ValidSandboxGeolocation(*s.Geo)
	}
	return ""
}

// BrowserEnv is the environment gregale-browser's start command takes for
// s, each assignment followed by a space; "" when s is unset. A guest from
// before ADR-20261204171327 ignores it.
func (s SandboxLocaleSettings) BrowserEnv() string {
	var b strings.Builder
	if s.Locale != "" {
		b.WriteString("GREGALE_BROWSER_LOCALE=" + s.Locale + " ")
	}
	if s.Timezone != "" {
		b.WriteString("GREGALE_BROWSER_TIMEZONE=" + s.Timezone + " ")
	}
	if s.Geo != nil {
		b.WriteString("GREGALE_BROWSER_GEO=" + strconv.FormatFloat(s.Geo.Latitude, 'f', -1, 64) + "," +
			strconv.FormatFloat(s.Geo.Longitude, 'f', -1, 64) + "," + strconv.Itoa(s.Geo.Accuracy) + " ")
	}
	return b.String()
}

// DesktopEnv is the environment a desktop's start command takes for s: TZ,
// and LANG and LANGUAGE, which Chromium and translated apps follow (§4).
// LC_ALL is left alone: the desktop image compiles no glibc locales, and
// programs warn about one they cannot load.
func (s SandboxLocaleSettings) DesktopEnv() string {
	var b strings.Builder
	if s.Timezone != "" {
		b.WriteString("TZ=" + s.Timezone + " ")
	}
	if s.Locale != "" {
		posix := SandboxLocalePOSIX(s.Locale)
		b.WriteString("LANG=" + posix + " LANGUAGE=" + strings.TrimSuffix(posix, ".UTF-8") + " ")
	}
	return b.String()
}
