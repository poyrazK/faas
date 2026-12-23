package netns

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// AgentDedicatedTable is vmmd's own table in a node-placed agent gateway's
// namespace (ADR-20261220090000 §5); the gateway's firewall reloads never
// touch it.
const AgentDedicatedTable = "faas_agent_dedicated"

// AgentDedicatedTableScript is the nft batch that replaces vmmd's table in
// the gateway namespace: each session's forwarded traffic out uplinkIface
// leaves from its dedicated address (pairs: tunnel address → dedicated
// address), ahead of the gateway's own source NAT (srcnat - 1). A source
// not in the map ends the rule, and the gateway's table maps it as before.
func AgentDedicatedTableScript(uplinkIface string, pairs map[netip.Addr]netip.Addr) string {
	var b strings.Builder
	fmt.Fprintf(&b, "table ip %s\ndelete table ip %s\ntable ip %s {\n", AgentDedicatedTable, AgentDedicatedTable, AgentDedicatedTable)
	b.WriteString("  map egress {\n    type ipv4_addr : ipv4_addr\n")
	if len(pairs) > 0 {
		agents := make([]netip.Addr, 0, len(pairs))
		for agent := range pairs {
			agents = append(agents, agent)
		}
		slices.SortFunc(agents, netip.Addr.Compare)
		elems := make([]string, 0, len(agents))
		for _, agent := range agents {
			elems = append(elems, agent.String()+" : "+pairs[agent].String())
		}
		fmt.Fprintf(&b, "    elements = { %s }\n", strings.Join(elems, ", "))
	}
	b.WriteString("  }\n")
	b.WriteString("  chain postrouting {\n    type nat hook postrouting priority srcnat - 2; policy accept;\n")
	fmt.Fprintf(&b, "    oifname %q snat ip to ip saddr map @egress\n", uplinkIface)
	b.WriteString("  }\n}\n")
	return b.String()
}
