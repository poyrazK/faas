package main

import (
	"bufio"
	"bytes"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// newSandboxSelf is `gregale sandbox` as a process in the session runs it.
func newSandboxSelf(s sandboxSelf) *sandboxSelf {
	s.dialServices = func() (net.Conn, error) { return net.DialTimeout("unix", sandboxServicesSocket, 5*time.Second) }
	s.local = sandboxLocalFacts
	s.relayURL, s.now = OutboundRelayEndpoint, time.Now
	return &s
}

// sandboxLocalFacts reads what the kernel says; a fact it cannot read stays
// zero and is not shown.
func sandboxLocalFacts() sandboxLocal {
	var out sandboxLocal
	//nolint:forbidigo // the guest's own kernel
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		out.MemoryTotalMB = procField(data, "MemTotal:") / 1024
		out.MemoryAvailableMB = procField(data, "MemAvailable:") / 1024
	}
	//nolint:forbidigo // the guest's own kernel
	if data, err := os.ReadFile("/proc/vmstat"); err == nil {
		out.OOMKills = procField(data, "oom_kill")
	}
	if disk, err := sandboxFsUsage(sandboxWorkspace); err == nil {
		out.DiskUsedBytes, out.DiskTotalBytes = disk.UsedBytes, disk.TotalBytes
	}
	return out
}

// procField reads a name and number line of a /proc file, 0 when absent.
func procField(data []byte, name string) int {
	lines := bufio.NewScanner(bytes.NewReader(data))
	for lines.Scan() {
		if f := strings.Fields(lines.Text()); len(f) >= 2 && f[0] == name {
			n, _ := strconv.Atoi(f[1])
			return n
		}
	}
	return 0
}

// askSandboxHost reads the session's description for its briefing.
func askSandboxHost(dial func() (sandboxCLIConn, error)) func() (sandboxproto.CLIReply, error) {
	return func() (sandboxproto.CLIReply, error) {
		return requestSandboxCLIWithin(sandboxproto.CLIRequest{Command: sandboxproto.CLIInfo}, dial, sandboxBriefingTimeout)
	}
}
