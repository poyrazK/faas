package netns

// adr: 20261228185458 §3 — what a web-mode sandbox VM sends besides TCP 80
// and 443, which the agent egress gateway counts. The counting chain
// hooks forward after the policy chain, so it sees only packets the policy
// accepted, and it never drops one.

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"strconv"
)

const (
	// SandboxTrafficChain holds the counting rules. Each set's key is the
	// remote address, protocol and port, with a counter on the element.
	SandboxTrafficChain = "sandbox_traffic"
	SandboxTrafficNew   = "sandbox_traffic_new"
	SandboxTrafficUp    = "sandbox_traffic_up"
	SandboxTrafficDown  = "sandbox_traffic_down"
	// sandboxTrafficSetSize bounds each set. Traffic to destinations past it
	// flows and is not counted.
	sandboxTrafficSetSize = 1024
)

// SandboxTrafficFlow is what a VM exchanged with one remote address, protocol
// and port since its element was added; the counts only grow until then.
type SandboxTrafficFlow struct {
	EgressFlow
	Connections, BytesUp, BytesDown int64
}

// sandboxTrafficCommands declares the sets and the chain for family. Only
// flows the guest opened count: replies to a preview or a shell do not. TCP
// 80 and 443 are the gateway's to count. A flow is new until its first packet
// leaves the host (conntrack confirms it then), so later packets of a UDP
// flow that got no answer are not new ones.
func (c Config) sandboxTrafficCommands(nft func(...string) []string, family string) [][]string {
	if !c.SandboxWeb {
		return nil
	}
	addrType := "ipv4_addr"
	if family == "ip6" {
		addrType = "ipv6_addr"
	}
	var cmds [][]string
	for _, set := range []string{SandboxTrafficNew, SandboxTrafficUp, SandboxTrafficDown} {
		cmds = append(cmds, nft("add", "set", family, "faas", set, "{", "type", addrType, ".", "inet_proto", ".", "inet_service", ";", "flags", "dynamic,timeout", ";",
			"timeout", EgressFlowTimeout, ";", "size", strconv.Itoa(sandboxTrafficSetSize), ";", "}"))
	}
	cmds = append(cmds, nft("add", "chain", family, "faas", SandboxTrafficChain, "{", "type", "filter", "hook", "forward", "priority", "10", ";", "policy", "accept", ";", "}"))
	for _, web := range [][]string{{"iifname", c.Tap, "tcp", "dport"}, {"oifname", c.Tap, "tcp", "sport"}} {
		cmds = append(cmds, nft(append(append([]string{"add", "rule", family, "faas", SandboxTrafficChain}, web...), "{", "80,443", "}", "return")...))
	}
	count := func(set, side, addr, port string, match ...string) []string {
		args := append([]string{"add", "rule", family, "faas", SandboxTrafficChain, side, c.Tap, "meta", "l4proto", "{", "tcp,udp", "}"}, match...)
		return nft(append(args, "update", "@"+set, "{", family, addr, ".", "meta", "l4proto", ".", "th", port, "counter", "}")...)
	}
	return append(cmds,
		count(SandboxTrafficNew, "iifname", "daddr", "dport", "ct", "state", "new", "ct", "status", "&", "confirmed", "==", "0"),
		count(SandboxTrafficUp, "iifname", "daddr", "dport", "ct", "direction", "original"),
		count(SandboxTrafficDown, "oifname", "saddr", "sport", "ct", "direction", "reply"))
}

// countedFlow is one element of a set with counters.
type countedFlow struct {
	flow           EgressFlow
	packets, bytes int64
}

// parseCountedSet decodes `nft -j list set` of a set keyed by address .
// protocol . port whose elements carry a counter.
func parseCountedSet(out []byte) ([]countedFlow, error) {
	var doc struct {
		Nftables []struct {
			Set *struct {
				Elem []struct {
					Elem struct {
						Val struct {
							Concat []json.RawMessage `json:"concat"`
						} `json:"val"`
						Counter struct {
							Packets int64 `json:"packets"`
							Bytes   int64 `json:"bytes"`
						} `json:"counter"`
					} `json:"elem"`
				} `json:"elem"`
			} `json:"set"`
		} `json:"nftables"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, fmt.Errorf("parse nft -j counted set: %w", err)
	}
	var flows []countedFlow
	for _, block := range doc.Nftables {
		if block.Set == nil {
			continue
		}
		for _, e := range block.Set.Elem {
			key := e.Elem.Val.Concat
			var addr netip.Addr
			var port uint16
			if len(key) != 3 || json.Unmarshal(key[0], &addr) != nil || json.Unmarshal(key[2], &port) != nil {
				continue
			}
			proto := parseL4Proto(key[1])
			if proto == "" {
				continue
			}
			flows = append(flows, countedFlow{flow: EgressFlow{Addr: addr, Protocol: proto, Port: port}, packets: e.Elem.Counter.Packets, bytes: e.Elem.Counter.Bytes})
		}
	}
	return flows, nil
}

// joinSandboxTraffic joins the three sets by remote.
func joinSandboxTraffic(opened, up, down []countedFlow) []SandboxTrafficFlow {
	at := make(map[EgressFlow]int)
	var out []SandboxTrafficFlow
	entry := func(f EgressFlow) *SandboxTrafficFlow {
		i, ok := at[f]
		if !ok {
			i = len(out)
			at[f] = i
			out = append(out, SandboxTrafficFlow{EgressFlow: f})
		}
		return &out[i]
	}
	for _, f := range opened {
		entry(f.flow).Connections = f.packets
	}
	for _, f := range up {
		entry(f.flow).BytesUp = f.bytes
	}
	for _, f := range down {
		entry(f.flow).BytesDown = f.bytes
	}
	return out
}
