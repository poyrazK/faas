package agents

// ADR-20261218143724 slice 5c-2: files on tasks to outside A2A agents. The
// sending thread names artifacts it can read; apid sends them as raw file
// parts with the task. Raw file parts the outside agent returns are stored
// as artifacts the sending thread reads once the task completed.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"path"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/agentartifacts"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type a2aFileStore interface {
	ThreadArtifact(ctx context.Context, o agentstore.EventOwner, id string) (agentstore.Artifact, error)
	PrepareA2AOutboundFiles(ctx context.Context, handoffID string, names []string) ([]agentstore.A2AFile, error)
	FinishA2AFile(ctx context.Context, taskID, id string, receipt api.AgentArtifactReceipt) error
}

var _ a2aFileStore = (*agentstore.Store)(nil)

// errA2AOutboundFile refuses a file the thread cannot send.
var errA2AOutboundFile = errors.New("files must be artifacts this thread can read, together at most the outbound file limit")

// a2aReturnedNameMax keeps returned file names short enough for the
// result's file map.
const a2aReturnedNameMax = 64

// checkOutboundFiles checks at offer that the thread can read each file and
// that together they fit.
func (h *Handler) checkOutboundFiles(ctx context.Context, owner agentstore.EventOwner, request []byte) error {
	var t handoffTask
	if err := json.Unmarshal(request, &t); err != nil || len(t.SendFiles) == 0 {
		return err
	}
	store, ok := h.Store.(a2aFileStore)
	if !ok || h.Files == nil {
		return fmt.Errorf("%w: files are unavailable on this control plane", errHandoffArgs)
	}
	var total int64
	for _, id := range t.SendFiles {
		f, err := store.ThreadArtifact(ctx, owner, id)
		if errors.Is(err, agentstore.ErrNotFound) {
			return fmt.Errorf("%w: no artifact %s this thread can read", errHandoffArgs, id)
		}
		if err != nil {
			return err
		}
		if total += f.Bytes; total > api.AgentA2AOutboundFilesMaxBytes {
			return fmt.Errorf("%w: files total more than %d MiB", errHandoffArgs, api.AgentA2AOutboundFilesMaxBytes>>20)
		}
	}
	return nil
}

// a2aOutboundFileParts reads the task's files for the message. A file gone
// since the offer refuses the task.
func (h *Handler) a2aOutboundFileParts(ctx context.Context, r agentstore.Handoff, ids []string) ([]a2aPart, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	store, ok := h.Store.(a2aFileStore)
	if !ok || h.Files == nil {
		return nil, &a2aRemoteRefusal{reason: "files are unavailable on this control plane"}
	}
	parts := make([]a2aPart, 0, len(ids))
	var total int64
	for _, id := range ids {
		f, err := store.ThreadArtifact(ctx, r.Sender.EventOwner, id)
		if errors.Is(err, agentstore.ErrNotFound) {
			return nil, &a2aRemoteRefusal{reason: fmt.Sprintf("artifact %s is no longer available to the sending thread", id)}
		}
		if err != nil {
			return nil, err
		}
		if total += f.Bytes; total > api.AgentA2AOutboundFilesMaxBytes {
			return nil, &a2aRemoteRefusal{reason: errA2AOutboundFile.Error()}
		}
		b, err := agentartifacts.Read(ctx, h.Files, r.Sender.AccountID, f.ID, f.SHA256)
		if err != nil {
			return nil, err
		}
		parts = append(parts, a2aPart{Raw: b, Filename: f.Name, MediaType: a2aMediaType(f.Name)})
	}
	return parts, nil
}

func a2aMediaType(name string) string {
	if t := mime.TypeByExtension(path.Ext(name)); t != "" {
		return t
	}
	return "application/octet-stream"
}

// a2aReturnedName is a safe, distinct artifact name for a returned file.
func a2aReturnedName(p a2aPart, i int, seen map[string]bool) string {
	name := path.Base(strings.TrimSpace(p.Filename))
	if !artifactName.MatchString(name) || name == "." || name == ".." || len(name) > a2aReturnedNameMax {
		name = "file-" + strconv.Itoa(i+1)
		if exts, _ := mime.ExtensionsByType(p.MediaType); len(exts) > 0 && artifactName.MatchString(exts[0]) {
			name += exts[0]
		}
	}
	base, n := name, 2
	for seen[name] {
		name = strconv.Itoa(n) + "-" + base
		n++
	}
	seen[name] = true
	return name
}

// storeA2AReturnedFiles stores the raw file parts of a completed outside
// task as artifacts of the outbound task and returns name to artifact id.
// Parts it does not store (URLs, too many, too large, no storage) are
// counted in skipped.
func (h *Handler) storeA2AReturnedFiles(ctx context.Context, r agentstore.Handoff, parts []a2aPart) (map[string]string, int, error) {
	var raw []a2aPart
	skipped := 0
	for _, p := range parts {
		switch {
		case len(p.Raw) > 0 && len(p.Raw) <= api.AgentArtifactMaxBytes && len(raw) < api.AgentA2AFilesPerTask:
			raw = append(raw, p)
		case p.URL != "" || len(p.Raw) > 0:
			skipped++
		}
	}
	store, ok := h.Store.(a2aFileStore)
	if len(raw) == 0 || !ok || h.Files == nil {
		return nil, skipped + len(raw), nil
	}
	seen := map[string]bool{}
	names := make([]string, len(raw))
	for i, p := range raw {
		names[i] = a2aReturnedName(p, i, seen)
	}
	stored, err := store.PrepareA2AOutboundFiles(ctx, r.ID, names)
	if err != nil {
		return nil, 0, err
	}
	out := make(map[string]string, len(names))
	for i, name := range names {
		for _, f := range stored {
			if f.Name != name {
				continue
			}
			out[name] = f.ID
			if f.Ready {
				break
			}
			if err := h.Files.Put(ctx, agentartifacts.Key(r.Sender.AccountID, f.ID), bytes.NewReader(raw[i].Raw)); err != nil {
				return nil, 0, err
			}
			receipt := api.AgentArtifactReceipt{Bytes: int64(len(raw[i].Raw)), SHA256: agentartifacts.Digest(raw[i].Raw)}
			if err := store.FinishA2AFile(ctx, r.ID, f.ID, receipt); err != nil {
				return nil, 0, err
			}
			break
		}
	}
	return out, skipped, nil
}
