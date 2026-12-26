package fcvm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// EndLostAgentRuns ends the agent runs a previous vmmd left behind, for a
// vmmd that does not adopt: it kills their guests and removes their jails and
// cgroups. The stream that owned such a run ended with its vmmd: schedd
// reports the run lost, and nothing reads the guest again. No orphan sweep
// can take it either, because it has no instance row and its journal record
// keeps it (ADR-477). It would hold its memory and go on calling models until
// someone killed it by PID.
//
// The journal names the process, so it is killed through a pidfd that still
// names it, and only recorded mounts and directories are removed. The record
// stays: the next restart finds everything gone and frees the slot (ADR-971).
//
// An adopting vmmd ends them with the adoption proof
// (AdoptionResolvedKilled). It must run after RecoverRestartQuarantine and
// before any RPC.
func (m *Manager) EndLostAgentRuns(ctx context.Context) (ended []string, err error) {
	return m.endLostAgentRuns(ctx, "/proc")
}

func (m *Manager) endLostAgentRuns(ctx context.Context, procRoot string) (ended []string, err error) {
	if m.resourceJournal == nil {
		return nil, nil
	}
	records, err := m.resourceJournal.snapshot()
	if err != nil {
		return nil, fmt.Errorf("end lost agent runs: %w", err)
	}
	kill := m.killRefused
	if kill == nil {
		kill = killProvenGuest
	}
	var failed error
	for _, r := range records {
		if err := ctx.Err(); err != nil {
			return ended, errors.Join(failed, err)
		}
		if r.Process == nil || !r.Lease.Networkless || !IsAgentRunInstance(r.Lease.Instance) {
			continue
		}
		if gone, err := restartProcessGone(procRoot, *r.Process); err != nil || !gone {
			if err := kill(*r.Process); err != nil {
				failed = errors.Join(failed, fmt.Errorf("end lost agent run %s: %w", r.Lease.Instance, err))
				continue
			}
			ended = append(ended, r.Lease.Instance)
		}
		// The guest is gone, killed now or by an earlier start that did not
		// get to the rest.
		if err := removeLostAgentRun(r); err != nil {
			failed = errors.Join(failed, fmt.Errorf("remove lost agent run %s: %w", r.Lease.Instance, err))
		}
	}
	return ended, failed
}

// removeLostAgentRun removes the image binds, the jail and the cgroup of an
// agent run whose process is gone. The run has no network. Anything that is
// not what the journal recorded stays.
func removeLostAgentRun(r resourceJournalRecord) error {
	var anchor string
	for _, a := range r.Assets {
		switch a.Kind {
		case "bind":
			mounted, err := resourceMountAt(a.Path)
			if err != nil {
				return err
			}
			if mounted == nil {
				continue
			}
			if a.Mount == nil || *mounted != *a.Mount {
				return fmt.Errorf("%s is not the recorded mount", a.Path)
			}
			if err := umountRetryBusy(a.Path); err != nil {
				return fmt.Errorf("unmount %s: %w", a.Path, err)
			}
		case "jail":
			present, err := resourceDirectoryID(a.Path)
			if err != nil {
				return err
			}
			if present == nil {
				continue
			}
			if a.File == nil || *present != *a.File {
				return fmt.Errorf("%s is not the recorded jail", a.Path)
			}
			if filepath.Base(a.Path) == r.Lease.Instance {
				anchor = a.Path
			}
		}
	}
	if anchor != "" {
		if err := resourceMountTreeClear(anchor); err != nil {
			return err
		}
		if err := os.RemoveAll(anchor); err != nil {
			return err
		}
	}
	scope := filepath.Join(cgroupRoot, vmCgroupParent(r.Lease), PerInstanceScope(r.Lease.Instance))
	var err error
	for range 20 { // The kernel empties a killed guest's cgroup shortly after its exit.
		if err = removeEmptyCgroup(scope); err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("remove cgroup: %w", err)
}
