// adr: 20261204171327 §2–4

package api

import (
	"math"
	"testing"
	"time"
	_ "time/tzdata"
)

func TestCountryDefaultsAreValid(t *testing.T) {
	for country, d := range CountryDefaults {
		if !ValidSandboxProxyCountry(country) || !ValidSandboxLocale(d.Locale) || !ValidSandboxTimezoneName(d.Timezone) {
			t.Errorf("%s = %+v", country, d)
		}
		if _, err := time.LoadLocation(d.Timezone); err != nil {
			t.Errorf("%s: %v", country, err)
		}
	}
	for _, c := range []string{"", "de", "DEU", "XX"} {
		if ValidSandboxProxyCountry(c) {
			t.Errorf("country %q accepted", c)
		}
	}
}

func TestSandboxLocaleEnv(t *testing.T) {
	geo := &SandboxGeolocation{Latitude: 52.52, Longitude: -13.405, Accuracy: 100}
	for _, tc := range []struct {
		name             string
		s                SandboxLocaleSettings
		browser, desktop string
	}{
		{"unset", SandboxLocaleSettings{}, "", ""},
		{"all", SandboxLocaleSettings{Locale: "de-DE", Timezone: "Europe/Berlin", Geo: geo},
			"GREGALE_BROWSER_LOCALE=de-DE GREGALE_BROWSER_TIMEZONE=Europe/Berlin GREGALE_BROWSER_GEO=52.52,-13.405,100 ",
			"TZ=Europe/Berlin LANG=de_DE.UTF-8 LANGUAGE=de_DE "},
		{"script subtag", SandboxLocaleSettings{Locale: "zh-Hant-TW"},
			"GREGALE_BROWSER_LOCALE=zh-Hant-TW ", "LANG=zh_TW.UTF-8 LANGUAGE=zh_TW "},
		{"bare language", SandboxLocaleSettings{Locale: "fr"}, "GREGALE_BROWSER_LOCALE=fr ", "LANG=fr.UTF-8 LANGUAGE=fr "},
	} {
		if got := tc.s.BrowserEnv(); got != tc.browser {
			t.Errorf("%s browser = %q, want %q", tc.name, got, tc.browser)
		}
		if got := tc.s.DesktopEnv(); got != tc.desktop {
			t.Errorf("%s desktop = %q, want %q", tc.name, got, tc.desktop)
		}
		if p := tc.s.Problem(); p != "" {
			t.Errorf("%s problem = %q", tc.name, p)
		}
	}
}

func TestSandboxLocaleProblem(t *testing.T) {
	for name, s := range map[string]SandboxLocaleSettings{
		"shell in locale":   {Locale: "de;reboot"},
		"space in timezone": {Timezone: "Europe/Berlin x"},
		"dollar in zone":    {Timezone: "$HOME"},
		"no accuracy":       {Geo: &SandboxGeolocation{Latitude: 1, Longitude: 2}},
		"latitude":          {Geo: &SandboxGeolocation{Latitude: 91, Longitude: 2, Accuracy: 1}},
		"NaN longitude":     {Geo: &SandboxGeolocation{Latitude: 1, Longitude: math.NaN(), Accuracy: 1}},
	} {
		if s.Problem() == "" {
			t.Errorf("%s: no problem", name)
		}
	}
}
