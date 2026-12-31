// Package webagent holds what the CLI and apid must do the same way when they
// create an agent for a website (ADR-20261223163000).
package webagent

import (
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"

	"github.com/onebox-faas/faas/pkg/api"
)

// SecretName is the app secret that signs the agent's conversations.
const SecretName = "AGENT_SECRET"

// SourceRepo names the source of an agent Gregale deployed itself.
const SourceRepo = "gregale/web-agent"

// IntegrationName names the AI integration only this agent uses. Caps belong
// to an integration, so a shared one would share them.
func IntegrationName(slug string) string { return "agent-" + slug }

// AnthropicOrigin and AnthropicPathPrefix are what an agent's Anthropic
// integration may call.
const (
	AnthropicOrigin     = "https://api.anthropic.com"
	AnthropicPathPrefix = "/v1"
)

// AnthropicEnv points an app at its Anthropic integration.
func AnthropicEnv(integrationID string) map[string]string {
	base := api.OutboundRelayURL + "/i/" + integrationID
	return map[string]string{
		"GREGALE_AI_BASE_URL":           base,
		"GREGALE_AI_ANTHROPIC_BASE_URL": base,
		"ANTHROPIC_BASE_URL":            base,
		"ANTHROPIC_API_KEY":             "gregale-managed",
	}
}

var color = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// ValidColor reports a color such as #1f6feb, which a page's script tag may
// hold as it is.
func ValidColor(value string) bool { return color.MatchString(value) }

// ScriptTag is the line for the site's pages. A color that is none is left
// out.
func ScriptTag(appURL, value string) string {
	attribute := ""
	if ValidColor(value) {
		attribute = ` data-color="` + value + `"`
	}
	return fmt.Sprintf(`<script src="%s/agent.js"%s defer></script>`, strings.TrimRight(appURL, "/"), attribute)
}

// AppName suggests an app name for a site: acme-agent for www.acme.co.uk.
func AppName(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	suffix, _ := publicsuffix.PublicSuffix(host)
	name := strings.TrimSuffix(host, "."+suffix)
	name = strings.Trim(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, name), "-")
	if name != "" && (name[0] >= '0' && name[0] <= '9') {
		name = "site-" + name
	}
	const end = "-agent"
	if limit := 40 - len(end); len(name) > limit {
		name = strings.TrimRight(name[:limit], "-")
	}
	if name += end; !api.ValidAppSlug(name) || api.IsReservedAppSlug(name) {
		return ""
	}
	return name
}

// SiteOrigin is the origin the chat's frame-ancestors lists for a site. A bare
// host means https; a page's path is dropped, as an origin has none.
func SiteOrigin(site string) (string, bool) {
	raw := strings.ToLower(strings.TrimSpace(site))
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "http" && u.Scheme != "https" || strings.ContainsAny(u.Host, "*;, '\"") {
		return "", false
	}
	host, ok := browserHost(u.Hostname())
	port := u.Port()
	if n, err := strconv.ParseUint(port, 10, 16); port != "" && err != nil {
		ok = false
	} else {
		port = strconv.FormatUint(n, 10)
	}
	if !ok {
		return "", false
	}
	if u.Port() == "" || u.Scheme == "https" && port == "443" || u.Scheme == "http" && port == "80" {
		return u.Scheme + "://" + host, true
	}
	return u.Scheme + "://" + host + ":" + port, true
}

// browserHost spells a host as a browser does in an origin: names outside
// ASCII in punycode, addresses in their short form. The agent compares its
// allowed_origins with that spelling at startup.
func browserHost(host string) (string, bool) {
	if strings.Contains(host, ":") {
		addr, err := netip.ParseAddr(host)
		return "[" + addr.String() + "]", err == nil && addr.Zone() == "" && !addr.Is4In6()
	}
	if strings.ContainsFunc(host, func(r rune) bool { return r > unicode.MaxASCII }) || strings.Contains(host, "xn--") {
		ascii, err := idna.Lookup.ToASCII(host)
		if err != nil {
			return "", false
		}
		host = ascii
	}
	if strings.Trim(host, "abcdefghijklmnopqrstuvwxyz0123456789._-") != "" {
		return "", false
	}
	// A browser reads a name that ends in a number as an IPv4 address.
	labels := strings.Split(strings.TrimSuffix(host, "."), ".")
	if last := labels[len(labels)-1]; last == "" || last[0] >= '0' && last[0] <= '9' && isNumber(last) {
		addr, err := netip.ParseAddr(host)
		return host, err == nil && addr.Is4()
	}
	return host, true
}

func isNumber(label string) bool {
	_, err := strconv.ParseUint(label, 0, 64)
	return err == nil || strings.Trim(label, "0123456789") == ""
}
