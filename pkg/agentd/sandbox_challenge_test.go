// adr: 20261202083459 §3 — an action whose page shows a CAPTCHA asks a
// person to solve it; only the page's origin is kept.
package agentd

import "testing"

func TestActionChallengeKeepsTheProviderAndTheOriginOnly(t *testing.T) {
	cases := []struct {
		output         string
		provider, site string
		ok             bool
	}{
		{`{"url":"https://shop.example/cart?token=secret","challenge":{"kind":"captcha","provider":"cloudflare"}}`, "cloudflare", "https://shop.example", true},
		{`{"url":"about:blank","challenge":{"kind":"captcha","provider":"recaptcha"}}`, "recaptcha", "", true},
		{`{"url":"https://a.example/","challenge":{"kind":"captcha","provider":"Evil Provider <script>"}}`, "unknown", "https://a.example", true},
		{`{"url":"https://a.example/","challenge":{"kind":"captcha","provider":"abcdefghijklmnopqrstuvwxyzabcdef"}}`, "unknown", "https://a.example", true},
		{`{"url":"https://a.example/"}`, "", "", false},
		{`{"url":"https://a.example/","challenge":{"kind":"login"}}`, "", "", false},
		{`not json`, "", "", false},
	}
	for _, c := range cases {
		provider, site, ok := actionChallenge([]byte(c.output))
		if provider != c.provider || site != c.site || ok != c.ok {
			t.Errorf("actionChallenge(%s) = %q %q %v, want %q %q %v", c.output, provider, site, ok, c.provider, c.site, c.ok)
		}
	}
}

func TestPageOriginNamesTheSiteOnly(t *testing.T) {
	for page, want := range map[string]string{
		"https://shop.example/pay?card=4242#x": "https://shop.example",
		"http://localhost:8080/a":              "http://localhost:8080",
		"https://user:pw@shop.example/":        "",
		"about:blank":                          "",
		"javascript:alert(1)":                  "",
		"":                                     "",
	} {
		if got := pageOrigin(page); got != want {
			t.Errorf("pageOrigin(%q) = %q, want %q", page, got, want)
		}
	}
}
