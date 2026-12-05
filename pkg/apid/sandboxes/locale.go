package sandboxes

// Session locale, timezone and location (ADR-20261204171327): browser and
// desktop sessions state them, or take their egress proxy's country's
// defaults; the values are stored with the session and travel in its start
// commands.

import (
	"fmt"
	"time"
	// The zone database is embedded so admission checks zones the same on
	// every control-plane host, whatever tzdata it carries.
	_ "time/tzdata"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// sessionLocaleInput is what a create or a gregale_browser open names.
type sessionLocaleInput struct {
	Locale      string
	Timezone    string
	Geolocation *api.SandboxGeolocation
}

// validLocale checks a browser or desktop session's locale, timezone and
// location, and fills what it leaves unset from proxyCountry's defaults.
func validLocale(a *agentstore.SandboxAdmission, in sessionLocaleInput, proxyCountry string) *api.Problem {
	browser, desktop := a.Browser, a.DesktopResolution != "" || a.Preset == api.SandboxPresetDesktop
	named := in.Locale != "" || in.Timezone != "" || in.Geolocation != nil
	switch {
	case !named && !browser && !desktop:
		return nil
	case named && !browser && !desktop:
		return api.ErrValidation("locale, timezone and geolocation go with browser: true or preset desktop")
	case in.Geolocation != nil && (!browser || desktop):
		return api.ErrValidation("geolocation goes with browser: true; a desktop's Chromium is yours to configure")
	}
	loc, prob := checkLocale(in)
	if prob != nil {
		return prob
	}
	if d, ok := api.CountryDefaults[proxyCountry]; ok {
		if loc.Locale == "" {
			loc.Locale = d.Locale
		}
		if loc.Timezone == "" {
			loc.Timezone = d.Timezone
		}
	}
	a.Locale = loc
	return nil
}

// checkLocale validates in as a session's stored settings.
func checkLocale(in sessionLocaleInput) (agentstore.SessionLocale, *api.Problem) {
	var out agentstore.SessionLocale
	if in.Locale != "" {
		if !api.ValidSandboxLocale(in.Locale) {
			return out, api.ErrValidation(fmt.Sprintf("locale %q is not a BCP 47 tag such as de-DE or pt-BR", in.Locale))
		}
		out.Locale = in.Locale
	}
	if in.Timezone != "" {
		if _, err := time.LoadLocation(in.Timezone); err != nil || !api.ValidSandboxTimezoneName(in.Timezone) || in.Timezone == "Local" {
			return out, api.ErrValidation(fmt.Sprintf("timezone %q is not an IANA zone such as Europe/Berlin", in.Timezone))
		}
		out.Timezone = in.Timezone
	}
	if g := in.Geolocation; g != nil {
		if msg := api.ValidSandboxGeolocation(*g); msg != "" {
			return out, api.ErrValidation(msg)
		}
		acc := g.Accuracy
		if acc == 0 {
			acc = api.SandboxGeoAccuracyDefaultM
		}
		out.Geo = &agentstore.Geolocation{Latitude: g.Latitude, Longitude: g.Longitude, AccuracyM: acc}
	}
	return out, nil
}

// localeView is a session's stored settings as the API shows them.
func localeView(l agentstore.SessionLocale) (locale, timezone string, geo *api.SandboxGeolocation) {
	if l.Geo != nil {
		geo = &api.SandboxGeolocation{Latitude: l.Geo.Latitude, Longitude: l.Geo.Longitude, Accuracy: l.Geo.AccuracyM}
	}
	return l.Locale, l.Timezone, geo
}
