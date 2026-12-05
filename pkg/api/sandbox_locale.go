package api

import (
	"fmt"
	"math"
	"regexp"
	"strings"
)

// Sandbox session locale, timezone and location (ADR-20261204171327).

// SandboxGeolocation is the location a browser session's pages are told
// when they ask (ADR-20261204171327 §1). Accuracy is in metres; 0 on a
// request is SandboxGeoAccuracyDefaultM.
type SandboxGeolocation struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Accuracy  int     `json:"accuracy,omitempty"`
}

var (
	// localeRE is a BCP 47 tag as sessions take it: a 2–3 letter language
	// and up to three subtags (region, script, variant). It matches the
	// sandbox_sessions.locale CHECK.
	localeRE = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$`)
	// timezoneRE is the shape of an IANA zone name, the
	// sandbox_sessions.timezone CHECK; apid also loads the zone.
	timezoneRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+){0,2}$`)
	// countryRE is an ISO 3166-1 alpha-2 code.
	countryRE = regexp.MustCompile(`^[A-Z]{2}$`)
)

// ValidSandboxLocale reports whether s is a locale a session takes.
func ValidSandboxLocale(s string) bool { return len(s) <= 35 && localeRE.MatchString(s) }

// ValidSandboxTimezoneName reports whether s has the shape of an IANA zone
// name; whether the zone exists is the caller's to check.
func ValidSandboxTimezoneName(s string) bool { return len(s) <= 64 && timezoneRE.MatchString(s) }

// ValidSandboxGeolocation says why g is not a location a session takes, or
// "" when it is.
func ValidSandboxGeolocation(g SandboxGeolocation) string {
	switch {
	case math.IsNaN(g.Latitude) || math.IsNaN(g.Longitude):
		return "geolocation.latitude and longitude must be numbers"
	case g.Latitude < -90 || g.Latitude > 90:
		return "geolocation.latitude must be between -90 and 90"
	case g.Longitude < -180 || g.Longitude > 180:
		return "geolocation.longitude must be between -180 and 180"
	case g.Accuracy < 0 || g.Accuracy > SandboxGeoAccuracyMaxM:
		return fmt.Sprintf("geolocation.accuracy must be between 1 and %d metres", SandboxGeoAccuracyMaxM)
	}
	return ""
}

// SandboxLocalePOSIX is a locale as a POSIX LANG value: de-DE is
// de_DE.UTF-8, and a bare language is itself with .UTF-8.
func SandboxLocalePOSIX(locale string) string {
	parts := strings.Split(locale, "-")
	lang := strings.ToLower(parts[0])
	for _, p := range parts[1:] {
		if len(p) == 2 {
			return lang + "_" + strings.ToUpper(p) + ".UTF-8"
		}
	}
	return lang + ".UTF-8"
}

// CountryDefault is the locale and timezone a session leaving through a
// proxy in a country takes unless it names its own (ADR-20261204171327 §2).
// A country with several zones takes its most populous.
type CountryDefault struct {
	Locale   string
	Timezone string
}

// ValidSandboxProxyCountry reports whether c is a country an egress proxy
// may name: one CountryDefaults knows.
func ValidSandboxProxyCountry(c string) bool {
	_, ok := CountryDefaults[c]
	return countryRE.MatchString(c) && ok
}

// CountryDefaults are the countries an egress proxy may name, with their
// defaults.
var CountryDefaults = map[string]CountryDefault{
	"AE": {"ar-AE", "Asia/Dubai"},
	"AR": {"es-AR", "America/Argentina/Buenos_Aires"},
	"AT": {"de-AT", "Europe/Vienna"},
	"AU": {"en-AU", "Australia/Sydney"},
	"BE": {"nl-BE", "Europe/Brussels"},
	"BG": {"bg-BG", "Europe/Sofia"},
	"BR": {"pt-BR", "America/Sao_Paulo"},
	"CA": {"en-CA", "America/Toronto"},
	"CH": {"de-CH", "Europe/Zurich"},
	"CL": {"es-CL", "America/Santiago"},
	"CN": {"zh-CN", "Asia/Shanghai"},
	"CO": {"es-CO", "America/Bogota"},
	"CZ": {"cs-CZ", "Europe/Prague"},
	"DE": {"de-DE", "Europe/Berlin"},
	"DK": {"da-DK", "Europe/Copenhagen"},
	"EG": {"ar-EG", "Africa/Cairo"},
	"ES": {"es-ES", "Europe/Madrid"},
	"FI": {"fi-FI", "Europe/Helsinki"},
	"FR": {"fr-FR", "Europe/Paris"},
	"GB": {"en-GB", "Europe/London"},
	"GR": {"el-GR", "Europe/Athens"},
	"HK": {"zh-HK", "Asia/Hong_Kong"},
	"HU": {"hu-HU", "Europe/Budapest"},
	"ID": {"id-ID", "Asia/Jakarta"},
	"IE": {"en-IE", "Europe/Dublin"},
	"IL": {"he-IL", "Asia/Jerusalem"},
	"IN": {"en-IN", "Asia/Kolkata"},
	"IT": {"it-IT", "Europe/Rome"},
	"JP": {"ja-JP", "Asia/Tokyo"},
	"KE": {"en-KE", "Africa/Nairobi"},
	"KR": {"ko-KR", "Asia/Seoul"},
	"MX": {"es-MX", "America/Mexico_City"},
	"MY": {"ms-MY", "Asia/Kuala_Lumpur"},
	"NG": {"en-NG", "Africa/Lagos"},
	"NL": {"nl-NL", "Europe/Amsterdam"},
	"NO": {"nb-NO", "Europe/Oslo"},
	"NZ": {"en-NZ", "Pacific/Auckland"},
	"PE": {"es-PE", "America/Lima"},
	"PH": {"en-PH", "Asia/Manila"},
	"PK": {"en-PK", "Asia/Karachi"},
	"PL": {"pl-PL", "Europe/Warsaw"},
	"PT": {"pt-PT", "Europe/Lisbon"},
	"RO": {"ro-RO", "Europe/Bucharest"},
	"SA": {"ar-SA", "Asia/Riyadh"},
	"SE": {"sv-SE", "Europe/Stockholm"},
	"SG": {"en-SG", "Asia/Singapore"},
	"TH": {"th-TH", "Asia/Bangkok"},
	"TR": {"tr-TR", "Europe/Istanbul"},
	"TW": {"zh-TW", "Asia/Taipei"},
	"UA": {"uk-UA", "Europe/Kyiv"},
	"US": {"en-US", "America/New_York"},
	"VN": {"vi-VN", "Asia/Ho_Chi_Minh"},
	"ZA": {"en-ZA", "Africa/Johannesburg"},
}
