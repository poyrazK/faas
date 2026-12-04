package apidserver_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// image_pins accepts digest references only, lower-cases workload names and
// refuses duplicates (ADR-20261019120004 amendment 1).
func TestParseProjectImagePins(t *testing.T) {
	pin := "ghcr.io/acme/web@sha256:" + strings.Repeat("a", 64)
	got, prob := apidserver.ParseProjectImagePinsForTest(`{"Web":"` + pin + `"}`)
	if prob != nil || got["web"] != pin || len(got) != 1 {
		t.Fatalf("pins = %v %v", got, prob)
	}
	for name, raw := range map[string]string{
		"tag":       `{"web":"ghcr.io/acme/web:1.4"}`,
		"empty":     `{}`,
		"not json":  `web=` + pin,
		"duplicate": `{"web":"` + pin + `","WEB":"` + pin + `"}`,
		"bad name":  `{"../web":"` + pin + `"}`,
	} {
		if _, prob := apidserver.ParseProjectImagePinsForTest(raw); prob == nil {
			t.Errorf("%s: accepted %s", name, raw)
		}
	}
}
