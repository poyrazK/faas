package netns

// adr: 20270101090000 §2 — how much a web-mode sandbox VM has sent to the
// internet, and the limit on it. Both live in a table of their own, whose
// chain hooks forward after the policy chains, so it sees only packets the
// policy accepted, of both families.

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

const (
	// SandboxUploadTable holds the counter of what left, the quota that
	// limits it, and the chains that use them.
	SandboxUploadTable = "faas_upload"
	sandboxUploadSent  = "upload_sent"
	sandboxUploadQuota = "upload_limit"
	sandboxUploadChain = "upload"
	sandboxUploadOver  = "upload_refused"
)

// SandboxUpload is a session's outbound data: the bytes it has sent and, when
// positive, the most it may send.
type SandboxUpload struct {
	SentBytes  int64
	LimitBytes int64
	// Reached: the firewall refuses what the session sends to the internet.
	Reached bool
}

// sandboxUploadCommands declares the table when the VM's upload is counted.
func (c Config) sandboxUploadCommands() [][]string {
	if !c.SandboxWeb || c.SandboxUpload == nil {
		return nil
	}
	return c.SandboxUploadInstallCommands(*c.SandboxUpload)
}

// SandboxUploadInstallCommands declares the table, starting at u.SentBytes.
func (c Config) SandboxUploadInstallCommands(u SandboxUpload) [][]string {
	nft := c.uploadNFT
	return append([][]string{
		nft("add", "table", "inet", SandboxUploadTable),
		nft("add", "counter", "inet", SandboxUploadTable, sandboxUploadSent, "{", "packets", "0", "bytes", strconv.FormatInt(max(u.SentBytes, 0), 10), ";", "}"),
		nft("add", "chain", "inet", SandboxUploadTable, sandboxUploadOver),
		nft("add", "rule", "inet", SandboxUploadTable, sandboxUploadOver, "meta", "l4proto", "tcp", "reject", "with", "tcp", "reset"),
		nft("add", "rule", "inet", SandboxUploadTable, sandboxUploadOver, "reject"),
		nft("add", "chain", "inet", SandboxUploadTable, sandboxUploadChain, "{", "type", "filter", "hook", "forward", "priority", "5", ";", "policy", "accept", ";", "}"),
	}, c.sandboxUploadRules(u)...)
}

// SandboxUploadReplaceCommands changes the limit of an installed table, to
// run as one transaction. u.SentBytes is what the session has sent: a quota
// also counts the packets it refuses, so it starts again from there.
func (c Config) SandboxUploadReplaceCommands(u SandboxUpload, hadLimit bool) [][]string {
	cmds := [][]string{c.uploadNFT("flush", "chain", "inet", SandboxUploadTable, sandboxUploadChain)}
	if hadLimit {
		cmds = append(cmds, c.uploadNFT("delete", "quota", "inet", SandboxUploadTable, sandboxUploadQuota))
	}
	return append(cmds, c.sandboxUploadRules(u)...)
}

// sandboxUploadRules fill the chain. Only flows the guest opened count, and
// only those to the internet: the private ranges are Gregale's own endpoints
// and the account's private services. Gregale's public addresses do count,
// since any account's app answers there. At the limit every packet the guest
// sends out is refused, acknowledgements too, which ends its connections. The
// kernel refuses a quota used past its limit, so one the session is already
// past starts full.
func (c Config) sandboxUploadRules(u SandboxUpload) [][]string {
	rule := func(match ...string) []string {
		return c.uploadNFT(append([]string{"add", "rule", "inet", SandboxUploadTable, sandboxUploadChain, "iifname", c.Tap, "ct", "direction", "original"}, match...)...)
	}
	cmds := [][]string{rule("ip", "daddr", "{", strings.Join(InternalEgressDestinations, ","), "}", "return")}
	if u.LimitBytes > 0 {
		cmds = append(cmds,
			c.uploadNFT("add", "quota", "inet", SandboxUploadTable, sandboxUploadQuota, "{", "over", strconv.FormatInt(u.LimitBytes, 10), "bytes",
				"used", strconv.FormatInt(min(max(u.SentBytes, 0), u.LimitBytes), 10), "bytes", ";", "}"),
			rule("quota", "name", sandboxUploadQuota, "goto", sandboxUploadOver))
	}
	return append(cmds, rule("counter", "name", sandboxUploadSent))
}

func (c Config) uploadNFT(parts ...string) []string {
	return append([]string{"ip", "netns", "exec", c.Netns, "nft"}, parts...)
}

// parseSandboxUpload decodes `nft -j list table inet faas_upload`.
func parseSandboxUpload(out []byte) (SandboxUpload, error) {
	var doc struct {
		Nftables []struct {
			Counter *struct {
				Name  string `json:"name"`
				Bytes int64  `json:"bytes"`
			} `json:"counter"`
			Quota *struct {
				Name  string `json:"name"`
				Bytes int64  `json:"bytes"`
				Used  int64  `json:"used"`
			} `json:"quota"`
		} `json:"nftables"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return SandboxUpload{}, fmt.Errorf("parse nft -j %s: %w", SandboxUploadTable, err)
	}
	var u SandboxUpload
	counted := false
	for _, b := range doc.Nftables {
		if b.Counter != nil && b.Counter.Name == sandboxUploadSent {
			u.SentBytes, counted = b.Counter.Bytes, true
		}
		if b.Quota != nil && b.Quota.Name == sandboxUploadQuota {
			u.LimitBytes, u.Reached = b.Quota.Bytes, b.Quota.Used >= b.Quota.Bytes
		}
	}
	if !counted {
		return SandboxUpload{}, fmt.Errorf("parse nft -j %s: no %s counter", SandboxUploadTable, sandboxUploadSent)
	}
	return u, nil
}
