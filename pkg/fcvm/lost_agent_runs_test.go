// adr: 20261224110000
package fcvm

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Without adoption a lost agent run's guest is killed and what it left is
// removed. An app's guest is not touched: schedd may still count on it.
func TestEndLostAgentRuns(t *testing.T) {
	run := "agent-" + idLive
	for _, tc := range []struct {
		name, instance       string
		gone, otherJail      bool
		killErr              error
		wantKill, wantRemove bool
	}{
		{name: "agent run", instance: run, wantKill: true, wantRemove: true},
		{name: "second attempt", instance: run + "-2", wantKill: true, wantRemove: true},
		{name: "kill fails", instance: run, killErr: errors.New("pid reused"), wantKill: true},
		{name: "already gone", instance: run, gone: true, wantRemove: true},
		{name: "another jail in its place", instance: run, otherJail: true, wantKill: true},
		{name: "app", instance: idLive},
		{name: "sandbox session", instance: "sandbox-" + idLive},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAdoptionFixture(t)
			m, _ := adoptionManager(t, f, f.block())
			saved := cgroupRoot
			cgroupRoot = t.TempDir()
			t.Cleanup(func() { cgroupRoot = saved })
			lease := Lease{Instance: tc.instance, Slot: f.lease.Slot, Networkless: true}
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
			m.resourceJournal.mu.Lock()
			clear(m.resourceJournal.records)
			m.resourceJournal.records[tc.instance] = resourceJournalRecord{Lease: lease, Process: &process,
				Assets: []resourceAsset{{Kind: "jail", Path: jail, File: id}}}
			m.resourceJournal.mu.Unlock()
			var kills []resourceProcessIdentity
			m.killRefused = func(p resourceProcessIdentity) error {
				kills = append(kills, p)
				return tc.killErr
			}

			ended, err := m.endLostAgentRuns(t.Context(), f.proc)
			if wantErr := tc.killErr != nil || tc.otherJail; (err != nil) != wantErr {
				t.Errorf("error %v, want one: %v", err, wantErr)
			}
			if (len(kills) == 1) != tc.wantKill || tc.wantKill && kills[0] != process {
				t.Errorf("killed %v, want %v", kills, tc.wantKill)
			}
			if (len(ended) == 1) != (tc.wantKill && tc.killErr == nil) {
				t.Errorf("ended %v", ended)
			}
			for _, dir := range []string{jail, scope} {
				if _, err := os.Stat(dir); os.IsNotExist(err) != tc.wantRemove {
					t.Errorf("%s removed: %v, want %v", dir, os.IsNotExist(err), tc.wantRemove)
				}
			}
		})
	}
}
