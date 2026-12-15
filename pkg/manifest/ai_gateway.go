package manifest

// AIGateway holds the AI gateway's deployment switches.
type AIGateway struct {
	// PublicHost serves the AI gateway's public host (ai.<platform domain>)
	// for callers outside Gregale that present an AI access token
	// (ADR-1431). It renders faas_ai_gateway_public_enabled on the control
	// plane, which adds the host to the control plane's Caddy, opens
	// outboundd's public listener on loopback and tells apid to list AI
	// access tokens as available. Absent keeps the host closed and the
	// tokens unavailable.
	//
	// Turn it on only after the host's proxied Cloudflare record exists:
	// apid advertises the tokens as soon as the control plane converges.
	PublicHost bool `yaml:"public_host,omitempty"`
}

// validate refuses a public host the control plane cannot serve: the
// control plane runs the Caddy that serves the AI host only in the Cloudflare
// DNS mode.
func (a AIGateway) validate(dns DNS) Errors {
	if a.PublicHost && dns.Mode != "cloudflare" {
		return Errors{{"ai_gateway.public_host", "needs dns.mode cloudflare: the control plane's Caddy serves the AI host behind Cloudflare"}}
	}
	return nil
}
