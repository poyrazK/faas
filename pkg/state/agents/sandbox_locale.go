package agents

import "github.com/jackc/pgx/v5/pgtype"

// SessionLocale is a browser or desktop session's locale, timezone and
// location (ADR-20261204171327 §1). Empty strings and a nil Geo are unset:
// the guest keeps en-US, UTC and no location.
type SessionLocale struct {
	Locale   string
	Timezone string
	Geo      *Geolocation
}

// Geolocation is the location a session's pages are told.
type Geolocation struct {
	Latitude  float64
	Longitude float64
	AccuracyM int
}

// IsZero reports whether nothing is set.
func (l SessionLocale) IsZero() bool { return l.Locale == "" && l.Timezone == "" && l.Geo == nil }

func localeFromRow(locale, timezone string, lat, long pgtype.Float8, acc pgtype.Int4) SessionLocale {
	out := SessionLocale{Locale: locale, Timezone: timezone}
	if lat.Valid && long.Valid && acc.Valid {
		out.Geo = &Geolocation{Latitude: lat.Float64, Longitude: long.Float64, AccuracyM: int(acc.Int32)}
	}
	return out
}

// geoParams is l's location as stored: all NULL when unset.
func (l SessionLocale) geoParams() (lat, long pgtype.Float8, acc pgtype.Int4) {
	if l.Geo == nil {
		return lat, long, acc
	}
	return pgtype.Float8{Float64: l.Geo.Latitude, Valid: true}, pgtype.Float8{Float64: l.Geo.Longitude, Valid: true},
		pgtype.Int4{Int32: int32(l.Geo.AccuracyM), Valid: true} //nolint:gosec // G115: apid bounds accuracy to 100000.
}
