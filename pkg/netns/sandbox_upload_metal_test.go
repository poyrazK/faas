//go:build metal

package netns

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

// applyTogether runs cmds as vmmd does, in one nft transaction.
func (topo *egressTopology) applyTogether(cmds [][]string) {
	topo.t.Helper()
	var script strings.Builder
	for _, argv := range cmds {
		script.WriteString(strings.Join(argv[len(topo.cfg.uploadNFT()):], " ") + "\n")
	}
	load := exec.Command("ip", "netns", "exec", topo.inst, "nft", "-f", "-")
	load.Stdin = strings.NewReader(script.String())
	if out, err := load.CombinedOutput(); err != nil {
		topo.t.Fatalf("nft -f: %v\n%s\n%s", err, out, script.String())
	}
}

func (topo *egressTopology) upload() SandboxUpload {
	topo.t.Helper()
	u, found, err := ReadSandboxUploadInNetns(context.Background(), topo.inst)
	if err != nil || !found {
		topo.t.Fatalf("read upload: found=%v err=%v", found, err)
	}
	return u
}

// adr: 20270101090000 §2 — real packets: what left is counted from where an
// earlier VM stopped, the limit refuses at once rather than letting the guest
// wait, platform DNS still answers, and a new limit takes effect in place.
func TestMetalTenantEgressSandboxUploadLimit(t *testing.T) {
	const mb = 1 << 20
	const host = "198.51.100.10"
	topo := newEgressTopology(t, "upl", func(c *Config) {
		c.SandboxWeb = true
		c.EgressPorts = []uint16{9443}
		c.SandboxUpload = &SandboxUpload{SentBytes: mb, LimitBytes: 4 * mb}
	})
	send := func(kind, want string) {
		t.Helper()
		if reply, _ := topo.try(kind, host, 9443); reply != want {
			t.Fatalf("%s = %q, want %q; upload %+v", kind, reply, want, topo.upload())
		}
	}
	send("send1048576", "1048576")
	u := topo.upload()
	if u.SentBytes < 2*mb || u.SentBytes > 2*mb+mb/5 || u.Reached || u.LimitBytes != 4*mb {
		t.Fatalf("after 1 MB on top of 1 MB: %+v", u)
	}
	send("send8388608", "refused")
	send("send10", "refused")
	u = topo.upload()
	if !u.Reached || u.SentBytes > 4*mb || u.SentBytes < 3*mb {
		t.Fatalf("at the limit: %+v", u)
	}
	if reply, ok := topo.try("udp", "8.8.8.8", 53); !ok || reply != "dns:q" {
		t.Fatalf("platform DNS at the limit: ok=%v reply=%q", ok, reply)
	}

	// Raised, the same session sends again; without a limit it still counts;
	// a limit below what it sent closes it.
	topo.applyTogether(topo.cfg.SandboxUploadReplaceCommands(SandboxUpload{SentBytes: u.SentBytes, LimitBytes: 8 * mb}, true))
	send("send1048576", "1048576")
	topo.applyTogether(topo.cfg.SandboxUploadReplaceCommands(SandboxUpload{SentBytes: topo.upload().SentBytes}, true))
	send("send8388608", "8388608")
	u = topo.upload()
	if u.LimitBytes != 0 || u.Reached || u.SentBytes < 12*mb {
		t.Fatalf("without a limit: %+v", u)
	}
	topo.applyTogether(topo.cfg.SandboxUploadReplaceCommands(SandboxUpload{SentBytes: u.SentBytes, LimitBytes: 5 * mb}, false))
	send("send10", "refused")
}

// A session whose namespace is from before the limit gets one in place.
func TestMetalTenantEgressSandboxUploadInstalledLive(t *testing.T) {
	topo := newEgressTopology(t, "upi", func(c *Config) { c.SandboxWeb, c.EgressPorts = true, []uint16{9443} })
	if _, found, err := ReadSandboxUploadInNetns(context.Background(), topo.inst); found || err != nil {
		t.Fatalf("no table yet: found=%v err=%v", found, err)
	}
	topo.applyTogether(topo.cfg.SandboxUploadInstallCommands(SandboxUpload{LimitBytes: 2 << 20}))
	if reply, ok := topo.try("send1048576", "198.51.100.10", 9443); !ok {
		t.Fatalf("under the limit: %q", reply)
	}
	if reply, _ := topo.try("send4194304", "198.51.100.10", 9443); reply != "refused" {
		t.Fatalf("over the limit: %q, want refused", reply)
	}
}
