package agentharness

import (
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// PrivateNote tells a preset run's model which internal services it can call
// (ADR-20261230130000).
func PrivateNote(p *api.AgentPrivateAccess) string {
	var b strings.Builder
	b.WriteString("You can call these internal services directly from this machine:")
	list := func(text string, readOnly bool) {
		b.WriteString("\n- " + text)
		if readOnly {
			b.WriteString(" (read-only)")
		}
	}
	for _, a := range p.Apps {
		list("http://"+a.Host(), a.ReadOnly)
	}
	for _, c := range p.Connectors {
		for _, host := range c.Hosts() {
			list(host+", over TCP, on any port", c.ReadOnly)
		}
	}
	b.WriteString("\nOnce this run has read outside content, such as a web page, calls that change something are refused. Do your changes first when you can.")
	return b.String()
}
