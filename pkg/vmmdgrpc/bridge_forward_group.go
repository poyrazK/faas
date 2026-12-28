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

// bridgeDataPeerUIDEnv names forwardd's uid to a bridge whose data socket
// vmmd shared: the bridge admits only uid 0 (vmmd) and that uid
// (connection-survival ADR §6).
const bridgeDataPeerUIDEnv = "FAAS_BRIDGE_DATA_PEER_UID"

// lookupGroup is user.LookupGroup and lookupUser is user.Lookup; tests
// replace them.
var (
	lookupGroup = user.LookupGroup
	lookupUser  = user.Lookup
)

// forwardUserID returns the uid of the user named like FAAS_FORWARD_GROUP:
// forwardd_service creates faas-forward as both, with the group as the
// user's only group.
func forwardUserID() (int, bool) {
	name := os.Getenv(forwardGroupEnv)
	if name == "" {
		return 0, false
	}
	u, err := lookupUser(name)
	if err != nil {
		return 0, false
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil || uid <= 0 {
		return 0, false
	}
	return uid, true
}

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
// the bridge uid owns it and the group may enter it. shareDataSocket gives
// the socket itself that group once the bridge has bound it. It returns the
// environment that asks the bridge for a group-writable data socket that
// admits only vmmd and forwardd's uid, or none when no group, or no forwardd
// user, is configured.
func (b bridgeIdentity) shareSocketDir(socket string) ([]string, error) {
	gid, ok := forwardGroupID()
	if !ok || !b.unprivileged() {
		return nil, nil
	}
	uid, ok := forwardUserID()
	if !ok {
		return nil, nil
	}
	dir := filepath.Dir(socket)
	if err := chownBridgeDir(dir, b.uid, gid); err != nil {
		return nil, fmt.Errorf("share bridge socket directory with gid %d: %w", gid, err)
	}
	if err := os.Chmod(dir, 0o750); err != nil {
		return nil, fmt.Errorf("share bridge socket directory: %w", err)
	}
	return []string{bridgeSocketGroupEnv + "=1", bridgeDataPeerUIDEnv + "=" + strconv.Itoa(uid)}, nil
}

// shareDataSocket gives the data socket a unit bridge bound in a directory
// shareSocketDir shared forwardd's group. A setgid directory would do this by
// itself, but faas-vmmd.service sets RestrictSUIDSGID, which refuses every
// mode with setgid. The control socket keeps the bridge's own group.
//
// The bridge owns the directory, so its contents are not trusted: the chown
// does not follow a symlink, and the bridge can put nothing there but files
// it owns.
func (b bridgeIdentity) shareDataSocket(socket string) error {
	gid, ok := forwardGroupID()
	if !ok || !b.unprivileged() {
		return nil
	}
	if _, ok := forwardUserID(); !ok {
		return nil
	}
	if err := chownBridgeDir(socket, -1, gid); err != nil {
		return fmt.Errorf("share bridge data socket with gid %d: %w", gid, err)
	}
	return nil
}
