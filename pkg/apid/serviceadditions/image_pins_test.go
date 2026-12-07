package serviceadditions

import (
	"strings"
	"testing"
)

// image_pins accepts {image, digest} pins with digest references only,
// lower-cases workload names and refuses duplicates
// (ADR-20261019120004 amendment 1).
func TestParseImagePins(t *testing.T) {
	digest := "ghcr.io/acme/web@sha256:" + strings.Repeat("a", 64)
	got, prob := ParseImagePins(strings.NewReader(`{"Web":{"image":"ghcr.io/acme/web:1.4","digest":"` + digest + `"}}`))
	if prob != nil || len(got) != 1 || got["web"].Digest != digest || got["web"].Image != "ghcr.io/acme/web:1.4" {
		t.Fatalf("pins = %v %v", got, prob)
	}
	pin := `{"image":"ghcr.io/acme/web:1.4","digest":"` + digest + `"}`
	for name, raw := range map[string]string{
		"digest is a tag": `{"web":{"image":"ghcr.io/acme/web:1.4","digest":"ghcr.io/acme/web:1.5"}}`,
		"no image":        `{"web":{"digest":"` + digest + `"}}`,
		"empty":           `{}`,
		"not json":        `web=` + digest,
		"duplicate":       `{"web":` + pin + `,"WEB":` + pin + `}`,
		"bad name":        `{"../web":` + pin + `}`,
		"too large":       `{"web":{"image":"` + strings.Repeat("a", 40<<10) + `","digest":"` + digest + `"}}`,
	} {
		if _, prob := ParseImagePins(strings.NewReader(raw)); prob == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
