package sandboxproto

// Files watch (ADR-20261212122259): file_watch watches a workspace
// directory, recursively when asked, and streams what changes in it as
// event frames until its timeout, until the directory goes away, or until
// the host closes the operation's connection.

import (
	"encoding/json"
	"errors"
)

// OpFileWatch watches a directory. Path names it; Recursive watches the
// directories under it too; TimeoutMillis ends the watch (required). The
// first event frame is WatchFrame{Ready: true}, once every watch is in
// place; later frames carry batches of events. The result is a WatchResult.
const OpFileWatch = "file_watch"

// FrameEvent carries one WatchFrame as JSON, guest to host; in a
// code_run_stream call, one CodeOutput.
const FrameEvent uint32 = 12

// Watch event types, as E2B's FilesystemEventType names them.
const (
	WatchCreate = "create"
	WatchWrite  = "write"
	WatchRemove = "remove"
	WatchRename = "rename"
	WatchChmod  = "chmod"
)

// Why a watch ended (WatchResult.Reason).
const (
	WatchEndTimeout = "timeout"
	// WatchEndRemoved: the watched directory was removed or moved away.
	WatchEndRemoved = "removed"
	// WatchEndClosed: the host closed the operation's connection.
	WatchEndClosed = "closed"
)

// Limits of one watch.
const (
	// MaxWatchDirs bounds the directories one recursive watch follows;
	// deeper trees are refused at the start, and directories created past
	// the bound are reported but not followed (WatchFrame.Unwatched).
	MaxWatchDirs = 8192
	// MaxWatchBatch bounds the events in one frame; more pending events
	// than this in one batch window are counted in WatchFrame.Dropped.
	MaxWatchBatch = 1000
	// MaxWatches bounds the watches open at once in one session.
	MaxWatches = 8
)

// WatchEvent is one change, Name relative to the watched directory.
type WatchEvent struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	IsDir bool   `json:"is_dir,omitempty"`
}

// WatchFrame is one event frame.
type WatchFrame struct {
	// Ready is set on the first frame only: the watch is in place, so a
	// change made after it is seen.
	Ready  bool         `json:"ready,omitempty"`
	Events []WatchEvent `json:"events,omitempty"`
	// Dropped counts events the guest could not send: a batch over
	// MaxWatchBatch, or the kernel's queue overflowing.
	Dropped int `json:"dropped,omitempty"`
	// Unwatched counts directories created under a recursive watch that it
	// does not follow, because the watch already follows MaxWatchDirs.
	Unwatched int `json:"unwatched,omitempty"`
}

// WatchResult ends a watch.
type WatchResult struct {
	Reason  string `json:"reason"`
	Events  int64  `json:"events"`
	Dropped int64  `json:"dropped,omitempty"`
}

// CodeOutput writes one rich output of an OpCodeRunStream run as an event
// frame.
func (c *Call) CodeOutput(out CodeOutput) error {
	body, err := json.Marshal(out)
	if err != nil {
		return err
	}
	if len(body) > maxControlFrameBytes {
		return errors.New("sandbox protocol: code output frame too large")
	}
	return c.conn.Write(c.ctx, FrameEvent, body)
}

// Event writes one event frame.
func (c *Call) Event(f WatchFrame) error {
	body, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if len(body) > maxControlFrameBytes {
		return errors.New("sandbox protocol: watch frame too large")
	}
	return c.conn.Write(c.ctx, FrameEvent, body)
}

func (r Request) validateWatch() error {
	return firstError(validPath("path", r.Path), positive("timeout_ms", r.TimeoutMillis, MaxTimeoutMillis))
}
