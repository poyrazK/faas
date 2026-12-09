package fcvm

// adr: 20261207161113 §6 — the journal reads a Docker session's
// sandbox_docker mark and puts it back on the lease, but does not write it
// yet: an older vmmd's strict reader would refuse the record and not start
// (expand, then contract; ADR-20261122132055 amendment "adoption across a
// vmmd restart").

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestAdoptionBlockDoesNotWriteTheSandboxDockerMarkYet(t *testing.T) {
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	inst := &Instance{Lease: Lease{Instance: idLive, sandboxDocker: true}}
	m.mu.Lock()
	block := m.adoptionBlockFor(inst, time.Now())
	m.mu.Unlock()
	raw, err := json.Marshal(block)
	if err != nil {
		t.Fatal(err)
	}
	if block.Instance.SandboxDocker || containsKey(raw, "sandbox_docker") {
		t.Fatalf("adoption block wrote sandbox_docker before a release reads it: %s", raw)
	}
}

func containsKey(raw []byte, key string) bool {
	var v struct {
		Instance map[string]json.RawMessage `json:"instance"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return false
	}
	_, ok := v.Instance[key]
	return ok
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
