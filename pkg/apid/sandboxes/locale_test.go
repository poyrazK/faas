// adr: 20261204171327 §1, §2 — browser and desktop sessions state a locale,
// timezone and (browser only) location, stored as admitted and shown on
// reads; an egress proxy's country fills an unset locale and timezone but
// never a location; anything else is refused.
package sandboxes_test

import (
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestCreateStoresLocale(t *testing.T) {
	f := newFixture(t)
	f.h.Browser, f.h.DesktopBase = true, true
	sb, code := f.create(t, pro(), `{"preset":"codex","browser":true,"locale":"de-DE","timezone":"Europe/Berlin",`+
		`"geolocation":{"latitude":52.52,"longitude":13.405}}`)
	want := agentstore.SessionLocale{Locale: "de-DE", Timezone: "Europe/Berlin",
		Geo: &agentstore.Geolocation{Latitude: 52.52, Longitude: 13.405, AccuracyM: api.SandboxGeoAccuracyDefaultM}}
	if code != http.StatusCreated || !sameLocale(f.store.admitted.Locale, want) {
		t.Fatalf("create = %d admitted %+v", code, f.store.admitted.Locale)
	}
	if sb.Locale != "de-DE" || sb.Timezone != "Europe/Berlin" || sb.Geolocation == nil ||
		sb.Geolocation.Accuracy != api.SandboxGeoAccuracyDefaultM {
		t.Fatalf("view = %q %q %+v", sb.Locale, sb.Timezone, sb.Geolocation)
	}
	if _, code := f.create(t, pro(), `{"preset":"desktop","locale":"pt-BR","timezone":"America/Sao_Paulo"}`); code != http.StatusCreated ||
		!sameLocale(f.store.admitted.Locale, agentstore.SessionLocale{Locale: "pt-BR", Timezone: "America/Sao_Paulo"}) {
		t.Fatalf("desktop = %d admitted %+v", code, f.store.admitted.Locale)
	}
	if _, code := f.create(t, pro(), `{"preset":"codex","browser":true}`); code != http.StatusCreated || !f.store.admitted.Locale.IsZero() {
		t.Fatalf("unset = %d admitted %+v", code, f.store.admitted.Locale)
	}
}

func TestCreateRefusesLocale(t *testing.T) {
	f := newFixture(t)
	f.h.Browser, f.h.DesktopBase = true, true
	for name, body := range map[string]string{
		"not a browser":       `{"preset":"codex","locale":"de-DE"}`,
		"desktop location":    `{"preset":"desktop","geolocation":{"latitude":1,"longitude":2}}`,
		"desktop browser loc": `{"preset":"desktop","browser":true,"geolocation":{"latitude":1,"longitude":2}}`,
		"bad locale":          `{"preset":"codex","browser":true,"locale":"de DE"}`,
		"shell in locale":     `{"preset":"codex","browser":true,"locale":"de;rm"}`,
		"unknown zone":        `{"preset":"codex","browser":true,"timezone":"Mars/Olympus"}`,
		"Local zone":          `{"preset":"codex","browser":true,"timezone":"Local"}`,
		"latitude past pole":  `{"preset":"codex","browser":true,"geolocation":{"latitude":91,"longitude":0}}`,
		"longitude past 180":  `{"preset":"codex","browser":true,"geolocation":{"latitude":0,"longitude":-181}}`,
		"accuracy too large":  `{"preset":"codex","browser":true,"geolocation":{"latitude":0,"longitude":0,"accuracy":100001}}`,
		"accuracy negative":   `{"preset":"codex","browser":true,"geolocation":{"latitude":0,"longitude":0,"accuracy":-1}}`,
		"timezone no browser": `{"preset":"codex","timezone":"UTC"}`,
	} {
		var p api.Problem
		if _ = f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p); p.Code != api.CodeValidation {
			t.Errorf("%s = %q, want %q", name, p.Code, api.CodeValidation)
		}
	}
}

func TestProxyCountryDefaultsLocale(t *testing.T) {
	f, _ := proxyFixture(t)
	f.h.Browser = true
	var p api.SandboxEgressProxy
	if code := f.call(t, f.h.CreateEgressProxy, pro(), http.MethodPost, "/v1/sandbox-egress-proxies",
		`{"name":"berlin","url":"http://proxy.example.com:3128","accept_aup":true,"country":"DE"}`, "", &p); code != http.StatusCreated || p.Country != "DE" {
		t.Fatalf("create proxy = %d %+v", code, p)
	}
	web := `"network":{"mode":"web","egress_proxy":"berlin"}`
	if _, code := f.create(t, pro(), `{"preset":"codex","browser":true,`+web+`}`); code != http.StatusCreated ||
		!sameLocale(f.store.admitted.Locale, agentstore.SessionLocale{Locale: "de-DE", Timezone: "Europe/Berlin"}) {
		t.Fatalf("defaults = %d admitted %+v", code, f.store.admitted.Locale)
	}
	// What the caller states wins; a location is never derived.
	if _, code := f.create(t, pro(), `{"preset":"codex","browser":true,"locale":"en-GB",`+web+`}`); code != http.StatusCreated ||
		!sameLocale(f.store.admitted.Locale, agentstore.SessionLocale{Locale: "en-GB", Timezone: "Europe/Berlin"}) {
		t.Fatalf("override = %d admitted %+v", code, f.store.admitted.Locale)
	}
	// A session that is neither browser nor desktop keeps no settings.
	if _, code := f.create(t, pro(), `{"preset":"codex",`+web+`}`); code != http.StatusCreated || !f.store.admitted.Locale.IsZero() {
		t.Fatalf("plain session = %d admitted %+v", code, f.store.admitted.Locale)
	}
	for i, country := range []string{"de", "XX", "DEU"} {
		body := `{"name":"p` + string(rune('a'+i)) + `","url":"http://proxy.example.com:3128","accept_aup":true,"country":"` + country + `"}`
		if code := f.call(t, f.h.CreateEgressProxy, pro(), http.MethodPost, "/v1/sandbox-egress-proxies", body, "", nil); code != http.StatusBadRequest {
			t.Errorf("country %q = %d", country, code)
		}
	}
}

func sameLocale(a, b agentstore.SessionLocale) bool {
	if a.Locale != b.Locale || a.Timezone != b.Timezone || (a.Geo == nil) != (b.Geo == nil) {
		return false
	}
	return a.Geo == nil || *a.Geo == *b.Geo
}
