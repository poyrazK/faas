package storage

// Pause capture memory deltas (ADR-20261122132055, memory delta amendment).
//
// A persistent sandbox session's pause capture is a whole memory image on the
// node, but most of it is the image the session was restored from: a later
// desktop capture changes tens of MB of a 2 GB image. vmmd hands the cache
// such a capture with the mem key of the session's previous capture as its
// base, and the background upload sends only the blocks that differ, in the
// drive delta format (drive_delta.go). The cache's own entry stays the whole
// image. A fetch on another node rebuilds it from its base, which may itself
// be a delta, at most api.SandboxCaptureDeltaChainMax deep.

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// sessionCaptureNamespacePrefix starts the storage namespace of an account's
// persistent session captures (storagekey.SandboxSessionSnapshotNamespace).
const sessionCaptureNamespacePrefix = "snap/sandbox-session-"

// WithMemoryDeltaBase pairs a pause capture's memory file with the mem key
// of the capture it was restored from, for a delta upload.
func WithMemoryDeltaBase(f *os.File, baseKey string) io.Reader {
	return WithDriveDeltaBase(f, baseKey)
}

// isMemDeltaKey reports whether key is a persistent session capture's memory
// (snap/sandbox-session-<account>/captures/<capture>/v2/mem), the only
// memory a delta may be written for or taken against.
func isMemDeltaKey(key string) bool {
	ns, rest, ok := cutCaptureNamespace(key)
	return ok && ns != "" && strings.HasPrefix(rest, "captures/") && strings.HasSuffix(rest, "/v2/mem") &&
		strings.Count(rest, "/") == 3
}

// cutCaptureNamespace splits a session capture key into its namespace
// (sandbox-session-<account>) and the rest.
func cutCaptureNamespace(key string) (ns, rest string, ok bool) {
	if !strings.HasPrefix(key, sessionCaptureNamespacePrefix) {
		return "", "", false
	}
	ns, rest, ok = strings.Cut(strings.TrimPrefix(key, "snap/"), "/")
	return ns, rest, ok
}

// checkDeltaBase refuses a base key may not be encoded against: a snapshot
// drive's base is its app layer, never another snapshot drive; a capture
// memory's base is another capture memory of the same account's sessions.
func checkDeltaBase(key, baseKey string) error {
	switch {
	case isSnapshotDriveKey(key):
		if isSnapshotDriveKey(baseKey) {
			return fmt.Errorf("base %q is itself a snapshot drive", baseKey)
		}
		return nil
	case isMemDeltaKey(key):
		keyNS, _, _ := cutCaptureNamespace(key)
		baseNS, _, _ := cutCaptureNamespace(baseKey)
		if !isMemDeltaKey(baseKey) || baseKey == key || baseNS != keyNS {
			return fmt.Errorf("base %q is not another capture of the same account's sessions", baseKey)
		}
		return nil
	default:
		return fmt.Errorf("key %q takes no delta", key)
	}
}

// rememberMemDeltaBaseLocked keeps the base a node-first write of a capture
// memory carried, for PublishLocal; c.mu is held.
func (c *LocalCacheBackend) rememberMemDeltaBaseLocked(key string, r io.Reader) {
	source, ok := r.(DriveDeltaSource)
	if !ok || source.BaseKey == "" || !isMemDeltaKey(key) {
		delete(c.memDeltaBases, key)
		return
	}
	if c.memDeltaBases == nil {
		c.memDeltaBases = map[string]string{}
	}
	c.memDeltaBases[key] = source.BaseKey
}

// memDeltaBase returns key's remembered base; PublishLocal forgets it once
// the parent holds key, so a failed upload's retry still sends a delta.
func (c *LocalCacheBackend) memDeltaBase(key string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.memDeltaBases[key]
}

type deltaDepthKey struct{}

// deeperDeltaRebuild counts one more delta rebuilt under ctx, refusing a
// chain longer than api.SandboxCaptureDeltaChainMax (a cycle or a writer
// that ignored the bound).
func deeperDeltaRebuild(ctx context.Context, key string) (context.Context, error) {
	depth, _ := ctx.Value(deltaDepthKey{}).(int)
	if depth >= api.SandboxCaptureDeltaChainMax {
		return ctx, fmt.Errorf("storage: delta %q: chain longer than %d", key, api.SandboxCaptureDeltaChainMax)
	}
	return context.WithValue(ctx, deltaDepthKey{}, depth+1), nil
}
