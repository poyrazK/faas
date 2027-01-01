//go:build metal

package netns

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
)

// ListEgressFlowsInNetns lists one instance namespace's egress_flows sets
// (ip and ip6). A namespace created before ADR-371 has no such set; that
// reads as no flows rather than an error, so pre-upgrade instances do not
// spam the poll log until they are recycled.
func ListEgressFlowsInNetns(ctx context.Context, netnsName string) ([]EgressFlow, error) {
	return listEgressSetInNetns(ctx, netnsName, EgressFlowSet, parseEgressFlowSet)
}

// ListEgressDropsInNetns lists one instance namespace's egress_blocked sets:
// guest TCP and UDP new flows a policy rule blocked. Namespaces created
// before the set existed read as empty.
func ListEgressDropsInNetns(ctx context.Context, netnsName string) ([]EgressFlow, error) {
	return listEgressSetInNetns(ctx, netnsName, EgressBlockedSet, parseEgressBlockedSet)
}

// ListEgressUDPFlowsInNetns lists a sandbox session's accepted UDP flows
// (ADR-20261226104500).
func ListEgressUDPFlowsInNetns(ctx context.Context, netnsName string) ([]EgressFlow, error) {
	return listEgressSetInNetns(ctx, netnsName, EgressUDPFlowSet, parseEgressBlockedSet)
}

// ListSandboxTrafficInNetns lists a sandbox session's traffic on ports other
// than 80 and 443 (ADR-20261228185458 §3). A namespace from before the sets
// reads as none.
func ListSandboxTrafficInNetns(ctx context.Context, netnsName string) ([]SandboxTrafficFlow, error) {
	var sets [3][]countedFlow
	for i, set := range []string{SandboxTrafficNew, SandboxTrafficUp, SandboxTrafficDown} {
		var err error
		if sets[i], err = listEgressSetInNetns(ctx, netnsName, set, parseCountedSet); err != nil {
			return nil, err
		}
	}
	return joinSandboxTraffic(sets[0], sets[1], sets[2]), nil
}

// ReadSandboxUploadInNetns reads what a sandbox session has sent to the
// internet and its limit. found is false for a namespace that does not count
// it.
func ReadSandboxUploadInNetns(ctx context.Context, netnsName string) (u SandboxUpload, found bool, err error) {
	if netnsName == "" {
		return SandboxUpload{}, false, fmt.Errorf("read %s: empty netns", SandboxUploadTable)
	}
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "ip", "netns", "exec", netnsName, "nft", "-j", "list", "table", "inet", SandboxUploadTable)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if bytes.Contains(stderr.Bytes(), []byte("No such file or directory")) {
			return SandboxUpload{}, false, nil
		}
		return SandboxUpload{}, false, fmt.Errorf("read %s %s: %w: %s", SandboxUploadTable, netnsName, err, bytes.TrimSpace(stderr.Bytes()))
	}
	u, err = parseSandboxUpload(out)
	return u, err == nil, err
}

func listEgressSetInNetns[T any](ctx context.Context, netnsName, set string, parse func([]byte) ([]T, error)) ([]T, error) {
	if netnsName == "" {
		return nil, fmt.Errorf("list %s: empty netns", set)
	}
	var flows []T
	for _, family := range []string{"ip", "ip6"} {
		var stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, "ip", "netns", "exec", netnsName, "nft", "-j", "list", "set", family, "faas", set)
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			if bytes.Contains(stderr.Bytes(), []byte("No such file or directory")) {
				continue
			}
			return flows, fmt.Errorf("list %s %s %s: %w: %s", set, netnsName, family, err, bytes.TrimSpace(stderr.Bytes()))
		}
		parsed, err := parse(out)
		if err != nil {
			return flows, err
		}
		flows = append(flows, parsed...)
	}
	return flows, nil
}
