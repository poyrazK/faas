package vmmdgrpc

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
)

// forwardGroupEnv names the group forwardd runs in (connection-survival ADR
// §6, P2 slice 5c). When set, vmmd shares each unit bridge's data socket and
// the bridge registry with that group, so forwardd can resolve an instance's
// bridge and connect to it; the control socket stays vmmd's alone. Unset
// shares nothing.
const forwardGroupEnv = "FAAS_FORWARD_GROUP"

// bridgeSocketGroupEnv asks a bridge for a group-writable data socket. vmmd
// sets it on a unit bridge whose socket directory it shared.
const bridgeSocketGroupEnv = "FAAS_BRIDGE_SOCKET_GROUP"

// lookupGroup is user.LookupGroup; tests replace it.
var lookupGroup = user.LookupGroup

// forwardGroupID returns the gid of FAAS_FORWARD_GROUP, or false when it is
// unset or unknown. An unknown group shares nothing: forwardd then finds no
// bridge it may use, and vmmd keeps forwarding.
func forwardGroupID() (int, bool) {
	name := os.Getenv(forwardGroupEnv)
	if name == "" {
		return 0, false
	}
	g, err := lookupGroup(name)
	if err != nil {
		return 0, false
	}
	gid, err := strconv.Atoi(g.Gid)
	if err != nil || gid < 0 {
		return 0, false
	}
	return gid, true
}

// registryGroup is the gid the bridge registry's directories get, -1 for none.
func registryGroup() int {
	if gid, ok := forwardGroupID(); ok {
		return gid
	}
	return -1
}

// shareSocketDir hands a unit bridge's socket directory to forwardd's group:
// the bridge uid owns it, the group may enter it, and setgid gives the
// sockets the bridge binds there that group. It returns the environment
// that asks the bridge for a group-writable data socket, or none when no
// group is configured.
func (b bridgeIdentity) shareSocketDir(socket string) ([]string, error) {
	gid, ok := forwardGroupID()
	if !ok || !b.unprivileged() {
		return nil, nil
	}
	dir := filepath.Dir(socket)
	if err := chownBridgeDir(dir, b.uid, gid); err != nil {
		return nil, fmt.Errorf("share bridge socket directory with gid %d: %w", gid, err)
	}
	if err := os.Chmod(dir, 0o750|os.ModeSetgid); err != nil {
		return nil, fmt.Errorf("share bridge socket directory: %w", err)
	}
	return []string{bridgeSocketGroupEnv + "=1"}, nil
}
