package vmmdgrpc

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/fcvm"
)

// FAAS_FORWARD_GROUP shares a unit bridge's socket directory with forwardd's
// group (0750) and asks the bridge for a group-writable data socket, which
// gets the group too; unset or unknown shares nothing (connection-survival
// ADR §6, slice 5c). vmmd's unit refuses a mode with setgid, so none may ask
// for it.
func TestShareSocketDirWithForwardGroup(t *testing.T) {
	savedLookup, savedUser, savedChown := lookupGroup, lookupUser, chownBridgeDir
	t.Cleanup(func() { lookupGroup, lookupUser, chownBridgeDir = savedLookup, savedUser, savedChown })
	lookupGroup = func(name string) (*user.Group, error) {
		switch name {
		case "faas-forward":
			return &user.Group{Name: name, Gid: "4242"}, nil
		case "faas-other":
			return &user.Group{Name: name, Gid: "4244"}, nil
		}
		return nil, errors.New("unknown group")
	}
	lookupUser = func(name string) (*user.User, error) {
		if name == "faas-forward" {
			return &user.User{Username: name, Uid: "4243"}, nil
		}
		return nil, errors.New("unknown user")
	}
	type chown struct {
		path     string
		uid, gid int
	}
	var chowns []chown
	chownBridgeDir = func(path string, uid, gid int) error {
		chowns = append(chowns, chown{path, uid, gid})
		return nil
	}
	id := bridgeIdentity{uid: fcvm.BridgeUIDBase + 1, gid: fcvm.BridgeUIDBase + 1}

	tests := []struct {
		name     string
		group    string
		wantEnv  bool
		wantMode os.FileMode
	}{
		{"unset", "", false, 0o700},
		{"unknown", "nobody-here", false, 0o700},
		{"shared", "faas-forward", true, 0o750},
		// A group with no forwardd user of its name: the bridge could not
		// tell forwardd from other members, so nothing is shared.
		{"group without user", "faas-other", false, 0o700},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(forwardGroupEnv, tt.group)
			dir := filepath.Join(t.TempDir(), "inst-a")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			chowns = nil
			socket := filepath.Join(dir, bridgeSocketName)
			env, err := id.shareSocketDir(socket)
			if err != nil {
				t.Fatal(err)
			}
			if got := slices.Contains(env, bridgeSocketGroupEnv+"=1"); got != tt.wantEnv {
				t.Fatalf("env = %v, want group socket %v", env, tt.wantEnv)
			}
			if got := slices.Contains(env, bridgeDataPeerUIDEnv+"=4243"); got != tt.wantEnv {
				t.Fatalf("env = %v, want forwardd peer uid %v", env, tt.wantEnv)
			}
			info, err := os.Stat(dir)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode() & (os.ModePerm | os.ModeSetgid); got != tt.wantMode {
				t.Fatalf("mode = %v, want %v", got, tt.wantMode)
			}
			if err := id.shareDataSocket(socket); err != nil {
				t.Fatal(err)
			}
			var wantChowns []chown
			if tt.wantEnv {
				wantChowns = []chown{{dir, id.uid, 4242}, {socket, -1, 4242}}
			}
			if !slices.Equal(chowns, wantChowns) {
				t.Fatalf("chowns = %v, want %v", chowns, wantChowns)
			}
			// The registry follows the group alone: forwardd checks each
			// bridge's uid itself.
			want := -1
			if gid, ok := map[string]int{"faas-forward": 4242, "faas-other": 4244}[tt.group]; ok {
				want = gid
			}
			if registryGroup() != want {
				t.Fatalf("registry group = %d, want %d", registryGroup(), want)
			}
		})
	}
	// A root bridge's socket lives in a root-owned directory: nothing to share.
	t.Setenv(forwardGroupEnv, "faas-forward")
	if env, err := (bridgeIdentity{}).shareSocketDir("/run/faas/stream/x.sock"); env != nil || err != nil {
		t.Fatalf("root bridge shared: %v %v", env, err)
	}
	chowns = nil
	if err := (bridgeIdentity{}).shareDataSocket("/run/faas/stream/x.sock"); err != nil || len(chowns) != 0 {
		t.Fatalf("root bridge socket shared: %v %v", chowns, err)
	}
}

// A unit bridge's data socket gets forwardd's group once the bridge has bound
// it. A socket that cannot be shared keeps forwardd out and nothing else: the
// bridge still serves vmmd as a unit.
func TestUnitBridgeSharesItsDataSocketAfterItIsBound(t *testing.T) {
	for _, tc := range []struct {
		name     string
		chownErr error
	}{
		{name: "shared"},
		{name: "chown refused", chownErr: os.ErrPermission},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUnitFixture(t)
			savedLookup, savedUser := lookupGroup, lookupUser
			t.Cleanup(func() { lookupGroup, lookupUser = savedLookup, savedUser })
			lookupGroup = func(name string) (*user.Group, error) { return &user.Group{Name: name, Gid: "4242"}, nil }
			lookupUser = func(name string) (*user.User, error) { return &user.User{Username: name, Uid: "4243"}, nil }
			t.Setenv(forwardGroupEnv, "faas-forward")
			var steps []string
			f.manager.waitSocket = func(string, time.Duration) error {
				steps = append(steps, "bound")
				return nil
			}
			chownBridgeDir = func(path string, _, gid int) error {
				if filepath.Base(path) != bridgeSocketName {
					return nil
				}
				steps = append(steps, "shared with "+strconv.Itoa(gid))
				return tc.chownErr
			}
			f.acquire(t, "a", bridgeUID(1))
			if want := []string{"bound", "shared with 4242"}; !slices.Equal(steps, want) {
				t.Fatalf("steps = %v, want %v", steps, want)
			}
			if started, stopped := f.units.snapshot(); len(started) != 1 || len(stopped) != 0 || f.spawns.Load() != 0 {
				t.Fatalf("units started %v stopped %v, processes spawned %d; want one unit", started, stopped, f.spawns.Load())
			}
		})
	}
}
