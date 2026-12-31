// adr: 20261230093736
package issuebrowser

import (
	"bytes"
	"compress/gzip"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/state"
)

// MapReader finds and reads stored maps.
type MapReader interface {
	FindIssueBrowserSourceMaps(ctx context.Context, appID, deploymentID string, paths []string) (map[string]string, error)
	ReadIssueBrowserSourceMap(ctx context.Context, appID, mapSHA256 string) ([]byte, error)
}

// ParseMaps checks an upload and returns its maps as they are stored.
func ParseMaps(in api.PublishIssueBrowserSourceMapsRequest) ([]state.IssueBrowserSourceMap, *api.Problem) {
	if n := len(in.Maps); n == 0 || n > api.IssueBrowserSourceMapsPerUpload {
		return nil, api.ErrValidation(fmt.Sprintf("an upload carries 1 to %d maps", api.IssueBrowserSourceMapsPerUpload)).WithLimit(api.IssueBrowserSourceMapsPerUpload, int64(n))
	}
	out := make([]state.IssueBrowserSourceMap, 0, len(in.Maps))
	for i, m := range in.Maps {
		if !issues.ValidBrowserBundle(m.Path, m.BundleSHA256) {
			return nil, api.ErrValidation(fmt.Sprintf("maps[%d] needs the script's path, such as /assets/app.js, and the script's lowercase SHA-256", i))
		}
		if slices.ContainsFunc(out, func(o state.IssueBrowserSourceMap) bool { return o.Path == m.Path }) {
			return nil, api.ErrValidation(fmt.Sprintf("maps[%d] repeats the path %q", i, m.Path))
		}
		parsed, err := issues.ParseBrowserSourceMap(m.Map)
		if err != nil {
			return nil, api.ErrValidation(fmt.Sprintf("the map of %q is %v", m.Path, err))
		}
		stored, err := parsed.Encode()
		if err != nil {
			return nil, api.ErrInternal("could not store the source map")
		}
		if len(stored) > api.IssueBrowserSourceMapMaxBytes {
			return nil, api.ErrValidation(fmt.Sprintf("the map of %q is too large without its source text", m.Path)).WithLimit(api.IssueBrowserSourceMapMaxBytes, int64(len(stored)))
		}
		sum := sha256.Sum256(stored)
		var packed bytes.Buffer
		w := gzip.NewWriter(&packed)
		if _, err = w.Write(stored); err == nil {
			err = w.Close()
		}
		if err != nil {
			return nil, api.ErrInternal("could not store the source map")
		}
		out = append(out, state.IssueBrowserSourceMap{Path: m.Path, BundleSHA256: m.BundleSHA256, MapSHA256: hex.EncodeToString(sum[:]), Content: packed.Bytes()})
	}
	return out, nil
}

// Maps keeps recently used decoded maps, named by their content. The zero
// value works.
type Maps struct {
	// decoding lets one map decode at a time: anyone with a page's key can ask
	// for any map, and a large one takes about 30 ms.
	decoding sync.Mutex
	mu       sync.Mutex
	entries  map[string]*list.Element
	recent   list.List
	bytes    int64
}

type cachedMap struct {
	digest string
	parsed *issues.BrowserSourceMap
}

// Loader reads the maps of one deployment's scripts.
func (c *Maps) Loader(ctx context.Context, store MapReader, appID, deploymentID string, log *slog.Logger) issues.BrowserMapLoader {
	return func(paths []string) (map[string]*issues.BrowserSourceMap, string, error) {
		digests, err := store.FindIssueBrowserSourceMaps(ctx, appID, deploymentID, paths)
		if err != nil {
			return nil, "", fmt.Errorf("%w: find: %w", issues.ErrBrowserMapsUnavailable, err)
		}
		out, used := map[string]*issues.BrowserSourceMap{}, []string{}
		for path, digest := range digests {
			parsed, err := c.load(ctx, store, appID, digest)
			if errors.Is(err, errUnusableMap) {
				log.WarnContext(ctx, "browser source map", "err", err, "app", appID, "map", digest)
				continue
			}
			if err != nil {
				return nil, "", fmt.Errorf("%w: read: %w", issues.ErrBrowserMapsUnavailable, err)
			}
			out[path] = parsed
			used = append(used, digest)
		}
		slices.Sort(used)
		sum := sha256.Sum256([]byte(strings.Join(slices.Compact(used), "\n")))
		return out, hex.EncodeToString(sum[:]), nil
	}
}

// errUnusableMap is a map a retry cannot read either.
var errUnusableMap = errors.New("stored map is gone or damaged")

func (c *Maps) load(ctx context.Context, store MapReader, appID, digest string) (*issues.BrowserSourceMap, error) {
	if m := c.get(digest); m != nil {
		return m, nil
	}
	c.decoding.Lock()
	defer c.decoding.Unlock()
	if m := c.get(digest); m != nil {
		return m, nil
	}
	content, err := store.ReadIssueBrowserSourceMap(ctx, appID, digest)
	if errors.Is(err, state.ErrNotFound) {
		return nil, errUnusableMap // Deleted since it was found.
	}
	if err != nil {
		return nil, err
	}
	r, err := gzip.NewReader(bytes.NewReader(content))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errUnusableMap, err)
	}
	stored, err := io.ReadAll(io.LimitReader(r, api.IssueBrowserSourceMapMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errUnusableMap, err)
	}
	m, err := issues.DecodeBrowserSourceMap(stored)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errUnusableMap, err)
	}
	c.put(digest, m)
	return m, nil
}

func (c *Maps) get(digest string) *issues.BrowserSourceMap {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[digest]
	if e == nil {
		return nil
	}
	c.recent.MoveToFront(e)
	return e.Value.(cachedMap).parsed
}

func (c *Maps) put(digest string, m *issues.BrowserSourceMap) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]*list.Element{}
	}
	c.entries[digest] = c.recent.PushFront(cachedMap{digest, m})
	c.bytes += m.Bytes()
	for c.bytes > api.IssueBrowserSourceMapsCacheMaxBytes {
		oldest := c.recent.Remove(c.recent.Back()).(cachedMap)
		delete(c.entries, oldest.digest)
		c.bytes -= oldest.parsed.Bytes()
	}
}
