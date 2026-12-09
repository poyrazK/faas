package fcvm

// adr: 20261207161113 §6 — a vmmd restart keeps a Docker session's Docker Hub
// cache port: the adoption block carries the lease's private Docker mark.

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestAdoptionBlockCarriesTheSandboxDockerMark(t *testing.T) {
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	for _, docker := range []bool{false, true} {
		inst := &Instance{Lease: Lease{Instance: idLive, sandboxDocker: docker}}
		m.mu.Lock()
		block := m.adoptionBlockFor(inst, time.Now())
		m.mu.Unlock()
		if block.Instance.SandboxDocker != docker {
			t.Fatalf("lease docker %v wrote sandbox_docker %v", docker, block.Instance.SandboxDocker)
		}
	}
}

func TestAdoptedRecordRestoresTheSandboxDockerMark(t *testing.T) {
	for _, docker := range []bool{false, true} {
		f := newAdoptionFixture(t)
		block := f.block()
		block.Instance.SandboxDocker = docker
		f.must(f.journal.recordAdoption(f.lease, f.process, block))
		raw, err := json.Marshal(f.record())
		if err != nil {
			t.Fatal(err)
		}
		// The wire path (decodeResourceJournalRecord) and the on-disk path
		// (readRecord, through a reopen) both put the mark back.
		decoded, err := decodeResourceJournalRecord(raw)
		if err != nil {
			t.Fatal(err)
		}
		f.must(f.journal.Close())
		reopened := openTestResourceJournal(t, filepath.Join(f.root, "journal"))
		read, ok, err := reopened.lookup(idLive)
		if err != nil || !ok {
			t.Fatalf("lookup after reopen: %v %v", ok, err)
		}
		for name, r := range map[string]resourceJournalRecord{"decoded": decoded, "reopened": read} {
			if r.Lease.sandboxDocker != docker {
				t.Fatalf("%s record lease docker %v, want %v", name, r.Lease.sandboxDocker, docker)
			}
			// The restored lease is the live session's lease again, so the
			// journal's later lease checks against it still pass.
			live := f.lease
			live.sandboxDocker = docker
			if !resourceLeaseMatches(r.Lease, live) {
				t.Fatalf("%s record lease does not match the live session's lease", name)
			}
		}
	}
}
