package volbackup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"

	"github.com/onebox-faas/faas/pkg/storage"
)

// Chunk collection (ADR-20261227150000 §3). A chunk no manifest names is
// deleted once two collections at least collectGrace apart both found it so:
// a volume still loading from a backup that was deleted meanwhile has long
// finished by then.
//
// A backup may take such a chunk up again while a collection deletes it. The
// two exclude each other through a fence object: a collection puts its fence,
// lists the manifests once more, deletes and removes the fence; a backup puts
// its manifest, waits until no fence is left and then checks that the chunks
// it did not upload are still there (confirmReused). Either the collection
// lists the manifest, or the backup sees the fence or its effects.

const (
	// collectGrace is how long a chunk stays unreferenced before it goes.
	collectGrace = 24 * time.Hour
	// collectDeleteLimit bounds a collection's fenced part, and
	// fenceStale is when a backup takes a fence for a crashed one's.
	collectDeleteLimit = 20 * time.Minute
	fenceStale         = time.Hour
	fencePoll          = 500 * time.Millisecond
	fenceWait          = 2 * time.Minute
	collectWorkers     = 8
)

// Collected is what a collection found and did.
type Collected struct {
	Manifests, Chunks int
	// Unreferenced chunks wait out the grace; Deleted ones had.
	Unreferenced, Deleted int
}

type collectState struct {
	// Unreferenced is since when each chunk has had no manifest.
	Unreferenced map[string]time.Time `json:"unreferenced"`
}

func accountPrefix(accountID string) string { return "sandbox-volumes/" + accountID + "/" }
func fencePrefix(accountID string) string   { return accountPrefix(accountID) + "gc/fence-" }
func collectStateKey(accountID string) string {
	return accountPrefix(accountID) + "gc/state.json"
}

// Collect deletes accountID's chunks that no manifest has named for
// collectGrace. expect lists the keys of manifests the caller knows to be
// stored: when one is missing from the store's listing, the listing is not
// whole and nothing is deleted.
func Collect(ctx context.Context, store storage.StorageBackend, accountID string, expect []string, now time.Time) (Collected, error) {
	if !safeID(accountID) {
		return Collected{}, fmt.Errorf("volbackup: invalid account %q", accountID)
	}
	lister, ok := store.(storage.LocalArtifactLister)
	if !ok {
		return Collected{}, errors.New("volbackup: collecting chunks needs a store that lists")
	}
	keys, err := lister.List(ctx, accountPrefix(accountID))
	if err != nil {
		return Collected{}, fmt.Errorf("volbackup: list volumes: %w", err)
	}
	chunkPrefix := ChunkKey(accountID, "")
	manifests, chunks := map[string]bool{}, []string{}
	for _, k := range keys {
		switch {
		case strings.HasPrefix(k, chunkPrefix):
			chunks = append(chunks, strings.TrimPrefix(k, chunkPrefix))
		case isManifestKey(k):
			manifests[k] = true
		}
	}
	for _, k := range expect {
		if !manifests[k] {
			return Collected{}, fmt.Errorf("volbackup: the store does not list the stored manifest %s; nothing is collected", k)
		}
	}
	used := map[string]bool{}
	if err := markChunks(ctx, store, manifests, used); err != nil {
		return Collected{}, err
	}
	out := Collected{Manifests: len(manifests), Chunks: len(chunks)}
	before, err := readCollectState(ctx, store, accountID)
	if err != nil {
		return out, err
	}
	next := collectState{Unreferenced: map[string]time.Time{}}
	var due []string
	for _, h := range chunks {
		if used[h] {
			continue
		}
		since, ok := before.Unreferenced[h]
		if !ok || since.After(now) {
			since = now
		}
		next.Unreferenced[h] = since.UTC()
		if now.Sub(since) >= collectGrace {
			due = append(due, h)
		}
	}
	out.Unreferenced = len(next.Unreferenced)
	if len(due) > 0 {
		gone, err := deleteFenced(ctx, store, lister, accountID, due, manifests, used, now)
		for _, h := range gone {
			delete(next.Unreferenced, h)
		}
		out.Deleted = len(gone)
		if err != nil {
			return out, err
		}
	}
	if len(before.Unreferenced) == 0 && len(next.Unreferenced) == 0 {
		return out, nil
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return out, err
	}
	if err := store.Put(ctx, collectStateKey(accountID), bytes.NewReader(raw)); err != nil {
		return out, fmt.Errorf("volbackup: put collection state: %w", err)
	}
	return out, nil
}

func isManifestKey(k string) bool {
	return strings.Contains(k, "/backups/") && strings.HasSuffix(k, ".json")
}

// markChunks adds the chunks of each manifest to used. A manifest deleted
// since it was listed names none.
func markChunks(ctx context.Context, store storage.StorageBackend, manifests map[string]bool, used map[string]bool) error {
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(collectWorkers)
	found := make(chan []string, collectWorkers)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for hashes := range found {
			for _, h := range hashes {
				used[h] = true
			}
		}
	}()
	for k := range manifests {
		g.Go(func() error {
			rc, err := store.Get(gctx, k)
			if errors.Is(err, storage.ErrNotFound) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("volbackup: get %s: %w", k, err)
			}
			defer func() { _ = rc.Close() }()
			raw, err := io.ReadAll(io.LimitReader(rc, maxManifestBytes+1))
			if err != nil {
				return fmt.Errorf("volbackup: read %s: %w", k, err)
			}
			var m Manifest
			if err := json.Unmarshal(raw, &m); err != nil {
				return fmt.Errorf("volbackup: decode %s: %w", k, err)
			}
			if m.Version != manifestVersion {
				return fmt.Errorf("volbackup: %s is of version %d, which this one cannot read", k, m.Version)
			}
			found <- m.Chunks
			return nil
		})
	}
	err := g.Wait()
	close(found)
	<-done
	return err
}

// deleteFenced deletes the due chunks no manifest put meanwhile names.
func deleteFenced(ctx context.Context, store storage.StorageBackend, lister storage.LocalArtifactLister, accountID string, due []string, seen, used map[string]bool, now time.Time) (gone []string, err error) {
	ctx, cancel := context.WithTimeout(ctx, collectDeleteLimit)
	defer cancel()
	fence := fencePrefix(accountID) + strconv.FormatInt(now.Unix(), 10) + "-" + uuid.NewString()
	if err := store.Put(ctx, fence, strings.NewReader("{}")); err != nil {
		return nil, fmt.Errorf("volbackup: put collection fence: %w", err)
	}
	defer func() {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if derr := store.Delete(dctx, fence); derr != nil && !errors.Is(derr, storage.ErrNotFound) {
			err = errors.Join(err, fmt.Errorf("volbackup: delete collection fence: %w", derr))
		}
	}()
	keys, err := lister.List(ctx, accountPrefix(accountID))
	if err != nil {
		return nil, fmt.Errorf("volbackup: list volumes: %w", err)
	}
	added := map[string]bool{}
	for _, k := range keys {
		if isManifestKey(k) && !seen[k] {
			added[k] = true
		}
		if at, ok := fenceTime(accountID, k); ok && now.Sub(at) > fenceStale {
			_ = store.Delete(ctx, k)
		}
	}
	if err := markChunks(ctx, store, added, used); err != nil {
		return nil, err
	}
	for _, h := range due {
		if used[h] {
			continue
		}
		if err := store.Delete(ctx, ChunkKey(accountID, h)); err != nil && !errors.Is(err, storage.ErrNotFound) {
			return gone, fmt.Errorf("volbackup: delete chunk: %w", err)
		}
		gone = append(gone, h)
	}
	return gone, nil
}

func fenceTime(accountID, key string) (time.Time, bool) {
	rest, ok := strings.CutPrefix(key, fencePrefix(accountID))
	if !ok {
		return time.Time{}, false
	}
	sec, _, _ := strings.Cut(rest, "-")
	n, err := strconv.ParseInt(sec, 10, 64)
	return time.Unix(n, 0), err == nil
}

// awaitFences waits until no collection of accountID deletes chunks.
func awaitFences(ctx context.Context, store storage.StorageBackend, accountID string) error {
	lister, ok := store.(storage.LocalArtifactLister)
	if !ok {
		return nil // nothing collects from a store that cannot list
	}
	ctx, cancel := context.WithTimeout(ctx, fenceWait)
	defer cancel()
	for {
		keys, err := lister.List(ctx, fencePrefix(accountID))
		if err != nil {
			return fmt.Errorf("volbackup: list collection fences: %w", err)
		}
		held := false
		for _, k := range keys {
			at, ok := fenceTime(accountID, k)
			held = held || ok && time.Since(at) <= fenceStale
		}
		if !held {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("volbackup: chunks are being collected: %w", ctx.Err())
		case <-time.After(fencePoll):
		}
	}
}

// canonicalGetter reads past a node's cache.
type canonicalGetter interface {
	GetCanonical(ctx context.Context, key string) (io.ReadCloser, error)
}

func readCollectState(ctx context.Context, store storage.StorageBackend, accountID string) (collectState, error) {
	get := store.Get
	if c, ok := store.(canonicalGetter); ok {
		// The state object is rewritten in place: a cached copy is stale.
		get = c.GetCanonical
	}
	rc, err := get(ctx, collectStateKey(accountID))
	if errors.Is(err, storage.ErrNotFound) {
		return collectState{}, nil
	}
	if err != nil {
		return collectState{}, fmt.Errorf("volbackup: get collection state: %w", err)
	}
	defer func() { _ = rc.Close() }()
	var st collectState
	if err := json.NewDecoder(rc).Decode(&st); err != nil {
		// Counting starts again: chunks go later, never sooner.
		return collectState{}, nil //nolint:nilerr // see above.
	}
	return st, nil
}
