package api

import "testing"

func TestNormalizeWebOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"https://Shop.example/":      "https://shop.example",
		"https://shop.example:443":   "https://shop.example",
		"https://shop.example:8443":  "https://shop.example:8443",
		"https://bücher.example":     "https://xn--bcher-kva.example",
		"http://localhost:3000":      "http://localhost:3000",
		"http://shop.example":        "",
		"shop.example":               "",
		"https://shop.example/store": "",
	} {
		if got, err := NormalizeWebOrigin(raw); got != want || (err == nil) != (want != "") {
			t.Errorf("NormalizeWebOrigin(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
}
