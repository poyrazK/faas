// adr: 20261224110000
package fcvm

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Without adoption the guest of a lost agent run or sandbox session is killed
// and what it left is removed. An app's guest is not touched: schedd may still
// count on it.
func TestEndLostGuests(t *testing.T) {
	run, session := "agent-"+idLive, "sandbox-"+idLive
	for _, tc := range []struct {
		name, instance       string
		gone, otherJail      bool
		network              bool
		anchorErr            error
		killErr              error
		wantKill, wantRemove bool
	}{
		{name: "agent run", instance: run, wantKill: true, wantRemove: true},
		{name: "second attempt", instance: run + "-2", wantKill: true, wantRemove: true},
		{name: "kill fails", instance: run, killErr: errors.New("pid reused"), wantKill: true},
		{name: "already gone", instance: run, gone: true, wantRemove: true},
		{name: "another jail in its place", instance: run, otherJail: true, wantKill: true},
		{name: "app", instance: idLive},
		{name: "sandbox session", instance: session, wantKill: true, wantRemove: true},
		{name: "sandbox session with a network", instance: session, network: true, wantKill: true, wantRemove: true},
		{name: "another namespace in its place", instance: session, network: true, anchorErr: errors.New("another namespace"), wantKill: true, wantRemove: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAdoptionFixture(t)
			m, _ := adoptionManager(t, f, f.block())
			saved := cgroupRoot
			cgroupRoot = t.TempDir()
			t.Cleanup(func() { cgroupRoot = saved })
			lease := Lease{Instance: tc.instance, Slot: f.lease.Slot, Networkless: true}
			if tc.network {
				lease = journalTestLease(tc.instance, f.lease.Slot)
			}
			jail := filepath.Join(t.TempDir(), tc.instance)
			scope := filepath.Join(cgroupRoot, vmCgroupParent(lease), tc.instance)
			for _, dir := range []string{filepath.Join(jail, "root"), scope} {
				f.must(os.MkdirAll(dir, 0o700))
			}
			f.must(os.WriteFile(filepath.Join(jail, "root", "api.sock"), nil, 0o600))
			id, err := resourceDirectoryID(jail)
			f.must(err)
			if tc.otherJail {
				id.Inode++
			}
			process := f.process
			if tc.gone {
				process.StartTicks++
			}
			layer := filepath.Join(t.TempDir(), "layer.ext4")
			f.must(os.WriteFile(layer, nil, 0o600))
			layerID, err := statIdentity(layer)
			f.must(err)
			assets := []resourceAsset{{Kind: "jail", Path: jail, File: id}, {Kind: "clone", Path: layer, File: &layerID}}
			if tc.network {
				ctx, err := m.linkContext()
				f.must(err)
				assets = append(assets, resourceAsset{Kind: "netns", Path: filepath.Join("/run/netns", lease.Netns), Namespace: ctx, File: &f.nsFile, Mount: ctx},
					resourceAsset{Kind: "veth", Path: resourceLinkPath(lease.VethHost), Namespace: ctx,
						Link: &resourceLinkIdentity{Index: 17, Name: lease.VethHost, Kind: "veth", Address: "02:00:00:00:00:03"}})
			}
			var kills []resourceProcessIdentity
			anchor, anchors := m.anchorNetns, 0
			m.anchorNetns = func(name string, pid int, want resourceFileIdentity) (*resourceAsset, error) {
				if len(kills) != 0 {
					t.Error("the namespace was looked for after the kill")
				}
				anchors++
				if tc.anchorErr != nil {
					return nil, tc.anchorErr
				}
				return anchor(name, pid, want)
			}
			m.resourceJournal.mu.Lock()
			clear(m.resourceJournal.records)
			m.resourceJournal.records[tc.instance] = resourceJournalRecord{Lease: lease, Process: &process,
				Assets: assets}
			m.resourceJournal.mu.Unlock()
			m.killRefused = func(p resourceProcessIdentity) error {
				kills = append(kills, p)
				return tc.killErr
			}

			ended, err := m.endLostGuests(t.Context(), f.proc)
			if wantErr := tc.killErr != nil || tc.otherJail || tc.anchorErr != nil; (err != nil) != wantErr {
				t.Errorf("error %v, want one: %v", err, wantErr)
			}
			if (len(kills) == 1) != tc.wantKill || tc.wantKill && kills[0] != process {
				t.Errorf("killed %v, want %v", kills, tc.wantKill)
			}
			if (len(ended) == 1) != (tc.wantKill && tc.killErr == nil) {
				t.Errorf("ended %v", ended)
			}
			for _, path := range []string{jail, scope, layer} {
				if _, err := os.Stat(path); os.IsNotExist(err) != tc.wantRemove {
					t.Errorf("%s removed: %v, want %v", path, os.IsNotExist(err), tc.wantRemove)
				}
			}
			if (anchors == 1) != tc.network {
				t.Errorf("looked for a namespace %d times", anchors)
			}
			if tc.network {
				rec, _, err := m.resourceJournal.lookup(tc.instance)
				f.must(err)
				if left := len(rec.Assets) - 2; (left == 0) != (tc.anchorErr == nil) {
					t.Errorf("%d network resources still recorded", left)
				}
			}
		})
	}
}
