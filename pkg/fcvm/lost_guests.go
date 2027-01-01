package fcvm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/onebox-faas/faas/pkg/netns"
)

// EndLostGuests ends the agent runs and sandbox sessions a previous vmmd left
// behind, for a vmmd that does not adopt: it kills their guests and removes
// what they held. The stream that owned such a guest ended with its vmmd:
// schedd reports the run or session lost, a reattach finds nothing, and
// nothing reaches the guest again. No orphan sweep can take it either,
// because it has no instance row and its journal record keeps it (ADR-477).
// It would hold its memory and go on working until someone killed it by PID,
// and a session with a volume would go on writing to it while its owner
// resumes the session from the same file.
//
// The journal names the process, so it is killed through a pidfd that still
// names it, and only recorded resources are removed. The record stays: the
// next restart finds everything gone and frees the slot (ADR-971).
//
// An adopting vmmd ends or keeps them with the adoption proof
// (AdoptionResolvedKilled, WithSandboxAdoption). It must run after
// RecoverRestartQuarantine and before any RPC.
func (m *Manager) EndLostGuests(ctx context.Context) (ended []string, err error) {
	return m.endLostGuests(ctx, "/proc")
}

func (m *Manager) endLostGuests(ctx context.Context, procRoot string) (ended []string, err error) {
	if m.resourceJournal == nil {
		return nil, nil
	}
	records, err := m.resourceJournal.snapshot()
	if err != nil {
		return nil, fmt.Errorf("end lost guests: %w", err)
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
		id := r.Lease.Instance
		if r.Process == nil || !IsAgentRunInstance(id) && !IsSandboxSessionInstance(id) {
			continue
		}
		// While the guest lives, its process still leads to its namespace.
		networkErr := m.ownLostNetwork(r)
		if gone, err := restartProcessGone(procRoot, *r.Process); err != nil || !gone {
			if err := kill(*r.Process); err != nil {
				failed = errors.Join(failed, fmt.Errorf("end lost guest %s: %w", id, err))
				continue
			}
			ended = append(ended, id)
		}
		// The guest is gone, killed now or by an earlier start that did not
		// get to the rest.
		err := removeLostGuest(r)
		if networkErr == nil && !r.Lease.Networkless {
			networkErr = m.teardownJournalNetwork(ctx, lostNetwork(r.Lease))
		}
		if err = errors.Join(err, networkErr); err != nil {
			failed = errors.Join(failed, fmt.Errorf("remove lost guest %s: %w", id, err))
		}
	}
	return ended, failed
}

func lostNetwork(l Lease) netns.Config {
	return netns.NewConfig(l.Instance, l.Netns, l.VethHost, l.VethPeer, l.HostIP)
}

// ownLostNetwork makes the recorded namespace and links this vmmd's to tear
// down, as adoption does (adoptGuest).
func (m *Manager) ownLostNetwork(r resourceJournalRecord) error {
	if r.Lease.Networkless {
		return nil
	}
	anchor := m.anchorNetns
	if anchor == nil {
		anchor = anchorAdoptedNetns
	}
	for _, a := range r.Assets {
		switch {
		case a.Kind == "netns" && a.File != nil:
			anchored, err := anchor(r.Lease.Netns, r.Process.PID, *a.File)
			if err != nil {
				return fmt.Errorf("network namespace: %w", err)
			}
			m.rememberNamespace(r.Lease.Netns, *anchored)
		case a.Kind == "veth" && a.Link != nil:
			m.rememberLink(r.Lease.Instance, a)
		}
	}
	return nil
}

// removeLostGuest removes the image binds, the jail, the staged files and the
// cgroup of a guest whose process is gone. Anything that is not what the
// journal recorded stays.
func removeLostGuest(r resourceJournalRecord) error {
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
		// Not journaled: seen only by a vmmd that shares the previous one's
		// mount namespace (adoptTunSourceBind).
		tun := filepath.Join(anchor, "root", nativeTunTargetName)
		if present, err := hostMountPresent(tun); err != nil {
			return err
		} else if present {
			if err := umountRetryBusy(tun); err != nil {
				return fmt.Errorf("unmount %s: %w", tun, err)
			}
		}
		if err := resourceMountTreeClear(anchor); err != nil {
			return err
		}
		if err := os.RemoveAll(anchor); err != nil {
			return err
		}
	}
	for _, a := range r.Assets {
		if (a.Kind == "materialised" || a.Kind == "clone") && a.File != nil {
			if err := removeResourceFile(a.Path, *a.File); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("remove %s: %w", a.Path, err)
			}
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
