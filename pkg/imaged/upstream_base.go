package imaged

// adr: 20261205152258. Popular public base images as shared drive0.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/imagechain"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/wire"
)

// upstreamIndexEntry is one indexed linux/amd64 manifest of a catalog entry:
// the object at storagekey.UpstreamBaseIndexEntry(Name, hex(SelectedDigest)).
// Matching reads only DiffIDs; staging re-resolves Reference and verifies it.
type upstreamIndexEntry struct {
	Name string `json:"name"`
	// Reference is repository@SelectedDigest, the immutable staging ref.
	Reference      string `json:"reference"`
	SelectedDigest string `json:"selected_digest"`
	// Tag is the tag that last pointed at the digest; Tags is every catalog
	// tag seen pointing at it (an alias and a version tag often share one).
	Tag  string   `json:"tag"`
	Tags []string `json:"tags,omitempty"`
	// SourceDigest is the manifest the tag pointed at (the multi-platform
	// index): a refresh compares it with one HEAD to skip an unmoved tag.
	SourceDigest string    `json:"source_digest,omitempty"`
	DiffIDs      []string  `json:"diff_ids"`
	FirstSeen    time.Time `json:"first_seen"`
	LastSeen     time.Time `json:"last_seen"`
}

// seenTags is every tag recorded for the digest, Tag included.
func (e upstreamIndexEntry) seenTags() []string {
	out := append([]string(nil), e.Tags...)
	if e.Tag != "" && !slices.Contains(out, e.Tag) {
		out = append(out, e.Tag)
	}
	return out
}

// upstreamMatch is the upstream base a customer image's chain starts with.
type upstreamMatch struct {
	Entry   upstreamIndexEntry
	Runtime string // api.UpstreamBaseRuntime(Entry.Name, Entry.SelectedDigest)
}

// upstreamIndexCacheTTL bounds how stale this process's view of the shared
// index may be; the index itself changes at most every refresh interval.
const upstreamIndexCacheTTL = 10 * time.Minute

// upstreamIndexRefreshTimeout bounds one refresh started from a deployment.
const upstreamIndexRefreshTimeout = 30 * time.Second

// upstreamIndexRetryAfterFailure is how soon a refresh that indexed nothing
// is retried.
const upstreamIndexRetryAfterFailure = 5 * time.Minute

type upstreamIndexState struct {
	mu        sync.Mutex
	entries   []upstreamIndexEntry
	loadedAt  time.Time
	refreshed time.Time
	// gen moves on every refresh; a load that started before it does not
	// replace the cache, or it would hide the digests the refresh wrote.
	gen uint64
	// loading is the one storage read in flight; other callers wait for it.
	loading *upstreamIndexLoad
}

type upstreamIndexLoad struct {
	done    chan struct{}
	gen     uint64 // the refresh generation the read started in
	entries []upstreamIndexEntry
	err     error
}

// upstreamIndexLoadTimeout bounds the one shared storage read of the index.
// It runs detached from the caller that started it, so a cancelled
// deployment does not fail the others waiting for the same read.
const upstreamIndexLoadTimeout = 30 * time.Second

// WithUpstreamBasesRelease wires the upstream_shared_bases platform flag
// (ADR-20261205152258). Unset, or false for an account, its registry images
// keep today's full-rootfs path.
func (h *Handler) WithUpstreamBasesRelease(released func(platformflags.Subject) bool) *Handler {
	h.upstreamBasesReleased = released
	return h
}

// TestUpstreamBaseRegistryEnv re-homes the catalog's repositories onto one
// registry host (docker.io/library/node becomes <host>/library/node), so the
// metal acceptance can serve the upstream images from the harness's registry.
// Test-only: cmd/imaged refuses it on a named node.
const TestUpstreamBaseRegistryEnv = "FAAS_TEST_UPSTREAM_BASE_REGISTRY"

// WithUpstreamBaseRegistry sets the TestUpstreamBaseRegistryEnv override.
func (h *Handler) WithUpstreamBaseRegistry(host string) *Handler {
	h.upstreamRegistry = strings.TrimSpace(host)
	return h
}

// upstreamRepository is the repository this handler indexes and stages a
// catalog entry from: the catalog's, unless the test override re-homes it.
func (h *Handler) upstreamRepository(base api.UpstreamBase) string {
	if h.upstreamRegistry == "" {
		return base.Repository
	}
	ref, err := oci.ParseReference(base.Repository + ":latest")
	if err != nil {
		return base.Repository
	}
	return h.upstreamRegistry + "/" + ref.Repository
}

func (h *Handler) upstreamBasesOn(app state.App, acct state.Account) bool {
	return h.upstreamBasesReleased != nil &&
		h.upstreamBasesReleased(platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan), OrgID: app.OrgID})
}

// RefreshUpstreamBaseIndex resolves every catalog tag and records the
// linux/amd64 manifest it points at. A digest seen before keeps its
// FirstSeen and moves its LastSeen; one tag's failure does not stop the
// others. It returns the first error.
func (h *Handler) RefreshUpstreamBaseIndex(ctx context.Context) error {
	resolver, ok := h.oci.(oci.ImageResolver)
	if !ok {
		return errors.New("imaged: upstream base index: puller cannot resolve images")
	}
	be, err := h.storageFor()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	// The index objects this or any node wrote, by catalog name and the
	// tag manifest they came from: an unmoved tag only moves last_seen.
	known := map[string]string{}
	if stored, err := h.upstreamIndexEntries(ctx, false); err == nil {
		for _, e := range stored {
			if e.SourceDigest != "" {
				known[e.Name+"\x00"+e.SourceDigest] = storagekey.UpstreamBaseIndexEntry(e.Name, strings.TrimPrefix(e.SelectedDigest, "sha256:"))
			}
		}
	}
	var firstErr error
	indexed := 0
	for _, base := range api.UpstreamBaseCatalog {
		for _, tag := range base.Tags {
			if err := h.indexUpstreamTag(ctx, resolver, be, known, base, tag, now); err != nil {
				h.log.Warn("imaged: upstream base index refresh", "base", base.Name, "tag", tag, "err", err)
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			indexed++
		}
	}
	h.upstreamIndex.mu.Lock()
	h.upstreamIndex.gen++
	h.upstreamIndex.refreshed = now
	if indexed == 0 {
		// Nothing resolved (registry down, rate limited): retry soon rather
		// than a full refresh interval later.
		h.upstreamIndex.refreshed = now.Add(upstreamIndexRetryAfterFailure - api.UpstreamBaseIndexRefresh)
	}
	h.upstreamIndex.loadedAt = time.Time{} // re-read what this and other nodes wrote
	h.upstreamIndex.mu.Unlock()
	return firstErr
}

// RunUpstreamBaseIndex refreshes the index every api.UpstreamBaseIndexRefresh
// while enabled reports true, until ctx ends. Every node polls; entries are
// keyed by digest, so concurrent writers agree on all but LastSeen.
func (h *Handler) RunUpstreamBaseIndex(ctx context.Context, enabled func() bool) {
	if enabled == nil {
		return
	}
	check := time.NewTicker(time.Minute)
	defer check.Stop()
	for {
		h.upstreamIndex.mu.Lock()
		due := time.Since(h.upstreamIndex.refreshed) >= api.UpstreamBaseIndexRefresh
		h.upstreamIndex.mu.Unlock()
		if due && enabled() {
			if err := h.RefreshUpstreamBaseIndex(ctx); err != nil && ctx.Err() == nil {
				h.log.Warn("imaged: upstream base index refresh", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-check.C:
		}
	}
}

type upstreamIndexStorage interface {
	Get(context.Context, string) (io.ReadCloser, error)
	Put(context.Context, string, io.Reader) error
}

func (h *Handler) indexUpstreamTag(ctx context.Context, resolver oci.ImageResolver, be upstreamIndexStorage, known map[string]string, base api.UpstreamBase, tag string, now time.Time) error {
	ref := h.upstreamRepository(base) + ":" + tag
	if touchUnmovedUpstreamTag(ctx, resolver, be, known, base, tag, ref, now) {
		return nil
	}
	resolved, err := resolver.ResolveImage(ctx, ref, nil)
	if err != nil {
		return err
	}
	image, err := imagechain.Validate(resolved.Evidence, resolved.SourceDigest, resolved.Digest)
	if err != nil {
		return err
	}
	if api.UpstreamBaseRuntime(base.Name, resolved.Digest) == "" || len(image.DiffIDs) == 0 {
		return fmt.Errorf("imaged: upstream base %s:%s resolved to an unusable manifest", base.Name, tag)
	}
	key := storagekey.UpstreamBaseIndexEntry(base.Name, strings.TrimPrefix(resolved.Digest, "sha256:"))
	entry := upstreamIndexEntry{Name: base.Name, Reference: resolved.Reference, SelectedDigest: resolved.Digest,
		Tag: tag, Tags: []string{tag}, SourceDigest: resolved.SourceDigest, DiffIDs: image.DiffIDs, FirstSeen: now, LastSeen: now}
	if prior, err := readUpstreamIndexEntry(ctx, be, key); err == nil && prior.SelectedDigest == entry.SelectedDigest {
		if !prior.FirstSeen.IsZero() {
			entry.FirstSeen = prior.FirstSeen
		}
		// Keep the other tags that pointed here: when an alias moves on, the
		// digest stays matchable through its version tag.
		entry.Tags = append(prior.seenTags(), tag)
		slices.Sort(entry.Tags)
		entry.Tags = slices.Compact(entry.Tags)
	}
	body, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if err := be.Put(ctx, key, bytes.NewReader(body)); err != nil {
		return err
	}
	known[base.Name+"\x00"+resolved.SourceDigest] = key
	return nil
}

// touchUnmovedUpstreamTag moves last_seen on the index object of a tag that
// still points at a manifest already indexed (by any node, before or after a
// restart), learned with one HEAD. Resolving costs two manifest GETs, and
// Docker Hub counts each as an anonymous pull (about 10 an hour per IP,
// shared with customers' pulls of public images on the node); every catalog
// tag on every node every 6 hours would spend them. false means resolve:
// the tag moved, an object written before source_digest existed, no HEAD
// support, or any error.
func touchUnmovedUpstreamTag(ctx context.Context, resolver oci.ImageResolver, be upstreamIndexStorage, known map[string]string,
	base api.UpstreamBase, tag, ref string, now time.Time) bool {
	heads, ok := resolver.(oci.TagDigestResolver)
	if !ok || len(known) == 0 {
		return false
	}
	digest, err := heads.ResolveTagDigest(ctx, ref)
	if err != nil {
		return false
	}
	key, ok := known[base.Name+"\x00"+digest]
	if !ok {
		return false
	}
	entry, err := readUpstreamIndexEntry(ctx, be, key)
	if err != nil || entry.Name != base.Name || entry.SourceDigest != digest {
		return false
	}
	entry.LastSeen = now
	entry.Tag = tag
	entry.Tags = append(entry.seenTags(), tag)
	slices.Sort(entry.Tags)
	entry.Tags = slices.Compact(entry.Tags)
	body, err := json.Marshal(entry)
	if err != nil {
		return false
	}
	return be.Put(ctx, key, bytes.NewReader(body)) == nil
}

func readUpstreamIndexEntry(ctx context.Context, be upstreamIndexStorage, key string) (upstreamIndexEntry, error) {
	rc, err := be.Get(ctx, key)
	if err != nil {
		return upstreamIndexEntry{}, err
	}
	defer func() { _ = rc.Close() }()
	var entry upstreamIndexEntry
	if err := json.NewDecoder(io.LimitReader(rc, 1<<20)).Decode(&entry); err != nil {
		return upstreamIndexEntry{}, err
	}
	return entry, nil
}

// upstreamIndexEntries is the valid index: catalog entries only, seen within
// api.UpstreamBaseIndexRetention, including digests only a tag their entry no
// longer polls pointed at (matching filters those with
// upstreamIndexEntryPolled; the assigned-base fallback still needs them). A
// refresh runs first when this process has not refreshed within
// api.UpstreamBaseIndexRefresh, so the first
// deployment after a quiet period still sees a digest pushed since. One
// caller claims the refresh; concurrent callers read the stored index.
// refresh=false only reads (assigned-base reconcile runs with the flag off).
func (h *Handler) upstreamIndexEntries(ctx context.Context, refresh bool) ([]upstreamIndexEntry, error) {
	now := time.Now()
	h.upstreamIndex.mu.Lock()
	stale := refresh && now.Sub(h.upstreamIndex.refreshed) >= api.UpstreamBaseIndexRefresh
	if stale {
		h.upstreamIndex.refreshed = now // claim it
	}
	h.upstreamIndex.mu.Unlock()
	if stale {
		refreshCtx, cancel := context.WithTimeout(ctx, upstreamIndexRefreshTimeout)
		err := h.RefreshUpstreamBaseIndex(refreshCtx)
		cancel()
		if err != nil {
			h.log.Warn("imaged: upstream base index refresh before matching", "err", err)
		}
	}
	h.upstreamIndex.mu.Lock()
	if !h.upstreamIndex.loadedAt.IsZero() && now.Sub(h.upstreamIndex.loadedAt) < upstreamIndexCacheTTL {
		entries := h.upstreamIndex.entries
		h.upstreamIndex.mu.Unlock()
		return entries, nil
	}
	// Every direct image deployment asks, so one caller reads storage
	// (outside the lock) and the rest wait for its result. A read that began
	// before the latest refresh is not joined: it may miss what the refresh
	// wrote.
	if load := h.upstreamIndex.loading; load != nil && load.gen == h.upstreamIndex.gen {
		h.upstreamIndex.mu.Unlock()
		select {
		case <-load.done:
			return load.entries, load.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	load := &upstreamIndexLoad{done: make(chan struct{}), gen: h.upstreamIndex.gen}
	h.upstreamIndex.loading = load
	h.upstreamIndex.mu.Unlock()

	defer func() {
		h.upstreamIndex.mu.Lock()
		if h.upstreamIndex.loading == load {
			h.upstreamIndex.loading = nil
		}
		if load.err == nil && h.upstreamIndex.gen == load.gen {
			h.upstreamIndex.entries, h.upstreamIndex.loadedAt = load.entries, now
		}
		h.upstreamIndex.mu.Unlock()
		close(load.done)
	}()
	loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), upstreamIndexLoadTimeout)
	defer cancel()
	load.err = errors.New("imaged: upstream base index load did not finish")
	load.entries, load.err = h.loadUpstreamIndex(loadCtx, now)
	return load.entries, load.err
}

// cachedUpstreamIndexEntries is the cached index when it is fresh. A cold
// cache starts a background load and reports false: an account the flag does
// not release only feeds the demand log, which must not add a storage read
// to its deployment.
func (h *Handler) cachedUpstreamIndexEntries(ctx context.Context) ([]upstreamIndexEntry, bool) {
	h.upstreamIndex.mu.Lock()
	fresh := !h.upstreamIndex.loadedAt.IsZero() && time.Since(h.upstreamIndex.loadedAt) < upstreamIndexCacheTTL
	entries, busy := h.upstreamIndex.entries, h.upstreamIndex.loading != nil
	h.upstreamIndex.mu.Unlock()
	if !fresh && !busy {
		warm := context.WithoutCancel(ctx) // outlives the deployment that noticed
		go func() { _, _ = h.upstreamIndexEntries(warm, false) }()
	}
	return entries, fresh
}

func (h *Handler) loadUpstreamIndex(ctx context.Context, now time.Time) ([]upstreamIndexEntry, error) {
	be, err := h.storageFor()
	if err != nil {
		return nil, err
	}
	keys, err := listStorage(ctx, be, storagekey.UpstreamBaseIndexPrefix)
	if err != nil {
		return nil, fmt.Errorf("imaged: list upstream base index: %w", err)
	}
	out := make([]upstreamIndexEntry, 0, len(keys))
	for _, key := range keys {
		if !strings.HasSuffix(key, ".json") {
			continue
		}
		entry, err := readUpstreamIndexEntry(ctx, be, key)
		if err != nil || !h.upstreamIndexEntryValid(entry, key, now) {
			continue
		}
		out = append(out, entry)
	}
	return out, nil
}

// upstreamIndexEntryUsable reports whether entry may be matched: valid, and
// still pointed at by a tag its catalog entry polls.
func (h *Handler) upstreamIndexEntryUsable(entry upstreamIndexEntry, key string, now time.Time) bool {
	return h.upstreamIndexEntryValid(entry, key, now) && upstreamIndexEntryPolled(entry)
}

// upstreamIndexEntryValid rejects an entry that left the catalog, aged out,
// or does not belong at its key (the index is a hint, but a mislabeled entry
// must not stage one catalog name's bytes under another's).
func (h *Handler) upstreamIndexEntryValid(entry upstreamIndexEntry, key string, now time.Time) bool {
	if api.UpstreamBaseRuntime(entry.Name, entry.SelectedDigest) == "" || len(entry.DiffIDs) == 0 ||
		now.Sub(entry.LastSeen) > api.UpstreamBaseIndexRetention ||
		key != storagekey.UpstreamBaseIndexEntry(entry.Name, strings.TrimPrefix(entry.SelectedDigest, "sha256:")) {
		return false
	}
	base := api.UpstreamBaseByName(entry.Name)
	ref, err := oci.ParseReference(entry.Reference)
	if err != nil || base == nil || ref.Digest != entry.SelectedDigest {
		return false
	}
	return h.upstreamRepositoryMatches(*base, ref)
}

// upstreamIndexEntryPolled reports whether any tag recorded for the digest is
// still one its catalog entry polls. It retires a moved alias's digests from
// matching at once: when lts-alpine moved from node24-alpine to
// node26-alpine, the Node 26 digests it had indexed as node24-alpine stopped
// matching instead of winning the name tie for 90 days. A digest a version
// tag also pointed at stays matchable through that tag.
func upstreamIndexEntryPolled(entry upstreamIndexEntry) bool {
	base := api.UpstreamBaseByName(entry.Name)
	if base == nil {
		return false
	}
	for _, t := range entry.seenTags() {
		if base.HasTag(t) {
			return true
		}
	}
	return false
}

// matchUpstreamBase returns the entry with the longest chain that is a prefix
// of diffIDs. A tie between catalog names on the same chain (two entries'
// tags on one digest) resolves to the lower name, so every node picks the
// same.
func matchUpstreamBase(entries []upstreamIndexEntry, diffIDs []string) (upstreamIndexEntry, bool) {
	sorted := append([]upstreamIndexEntry(nil), entries...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if len(sorted[i].DiffIDs) != len(sorted[j].DiffIDs) {
			return len(sorted[i].DiffIDs) > len(sorted[j].DiffIDs)
		}
		if sorted[i].Name != sorted[j].Name {
			return sorted[i].Name < sorted[j].Name
		}
		return sorted[i].SelectedDigest < sorted[j].SelectedDigest
	})
	for _, entry := range sorted {
		if len(entry.DiffIDs) == 0 || len(entry.DiffIDs) > len(diffIDs) {
			continue
		}
		match := true
		for i, d := range entry.DiffIDs {
			if diffIDs[i] != d {
				match = false
				break
			}
		}
		if match {
			return entry, true
		}
	}
	return upstreamIndexEntry{}, false
}

// upstreamBaseFor finds the upstream base the selected image starts with, for
// an account the flag releases. Only a resolved (evidence-backed) image is
// eligible: the base producer check needs its chain.
//
// It runs for a direct image that is not above the app's own base and has no
// full-rootfs override (handler.go), the images an upstream base could take.
// Those are also matched for accounts the flag does not release, against the
// cached index only (never a storage read on their deploy path), and logged ("upstream base match"):
// the bottom DiffID of an unmatched image says which public base it was built
// on, which is how the catalog follows real demand.
func (h *Handler) upstreamBaseFor(ctx context.Context, app state.App, dep state.Deployment, acct state.Account, prepared preparedContainerWorkload) (upstreamMatch, bool) {
	// Only a direct container image may record a runtime_base: schedd refuses
	// one on a function or an app with a runtime (sched.deploymentBaseKey).
	if !isDirectOCIImage(app, dep) || prepared.Evidence == nil {
		return upstreamMatch{}, false
	}
	image, err := imagechain.Validate(prepared.Evidence, prepared.SourceDigest, prepared.Digest)
	if err != nil {
		return upstreamMatch{}, false
	}
	return h.upstreamBaseForChain(ctx, app, dep, acct, image.DiffIDs)
}

// upstreamBaseForChain matches an image's DiffIDs (bottom to top) against the
// index, for an account the flag releases; every call is logged as demand.
// The caller has checked the deployment may record a runtime_base.
func (h *Handler) upstreamBaseForChain(ctx context.Context, app state.App, dep state.Deployment, acct state.Account, diffIDs []string) (upstreamMatch, bool) {
	if len(diffIDs) == 0 {
		return upstreamMatch{}, false
	}
	released := h.upstreamBasesOn(app, acct)
	var entries []upstreamIndexEntry
	indexLoaded := true
	var err error
	if released {
		if entries, err = h.upstreamIndexEntries(ctx, true); err != nil {
			h.log.Warn("imaged: upstream base index unavailable", "app", app.Slug, "err", err)
			return upstreamMatch{}, false
		}
	} else {
		entries, indexLoaded = h.cachedUpstreamIndexEntries(ctx)
	}
	matchable := make([]upstreamIndexEntry, 0, len(entries))
	for _, e := range entries {
		if upstreamIndexEntryPolled(e) {
			matchable = append(matchable, e)
		}
	}
	entry, ok := matchUpstreamBase(matchable, diffIDs)
	// matched=false says nothing about demand when index_loaded is false (a
	// cold cache, warming in the background) or index_entries is 0 (no
	// account has had the flag for 90 days); matchable_entries leaves out
	// digests only a moved alias pointed at.
	h.log.Info("imaged: upstream base match", "app", app.Slug, "deployment", dep.ID,
		"released", released, "matched", ok, "upstream_base", entry.Name,
		"bottom_diff_id", diffIDs[0], "layers", len(diffIDs), "kind", dep.Kind, "index_loaded", indexLoaded,
		"index_entries", len(entries), "matchable_entries", len(matchable))
	if !ok || !released {
		return upstreamMatch{}, false
	}
	return upstreamMatch{Entry: entry, Runtime: api.UpstreamBaseRuntime(entry.Name, entry.SelectedDigest)}, true
}

// upstreamAboveBase stages match's base and splits the customer image over
// it: the same two-drive conversion an image FROM a runner base gets, with
// the upstream base's producer as the layer's base evidence.
func (h *Handler) upstreamAboveBase(ctx context.Context, mp oci.ManifestPuller, appRef string, match upstreamMatch,
	manifest api.AppManifest, appAuth *oci.BasicAuth, prepared preparedContainerWorkload) (aboveBaseStream, []string, error) {
	if _, err := h.EnsureUpstreamBase(ctx, match.Runtime, match.Entry.Reference, oci.ImageArchitecture); err != nil {
		return aboveBaseStream{}, nil, fmt.Errorf("stage upstream base: %w", err)
	}
	return h.aboveBaseLayersVerified(ctx, mp, appRef, match.Runtime, match.Entry.Reference, manifest, appAuth, prepared)
}

// stampUpstreamRuntimeBase records the upstream base as the deployment's
// runtime_base, which schedd boots as drive0 (sched.deploymentBaseKey);
// runtime "" clears it.
func (h *Handler) stampUpstreamRuntimeBase(ctx context.Context, dep state.Deployment, runtime string) error {
	store, ok := h.store.(state.DeploymentRuntimeBaseStore)
	if !ok {
		return errors.New("imaged: deployment runtime base store unavailable")
	}
	if err := store.SetDeploymentRuntimeBase(ctx, dep.ID, runtime); err != nil {
		return fmt.Errorf("imaged: record upstream base: %w", err)
	}
	return nil
}

// upstreamBaseCtxKey marks a base stage as an upstream base: its image is
// public and customer-chosen, so the platform provenance policy (images.yml
// signatures) does not apply, as it does not to the same bytes in a full
// rootfs.
type upstreamBaseCtxKey struct{}

func withUpstreamBaseStage(ctx context.Context) context.Context {
	return context.WithValue(ctx, upstreamBaseCtxKey{}, true)
}

func isUpstreamBaseStage(ctx context.Context) bool {
	v, _ := ctx.Value(upstreamBaseCtxKey{}).(bool)
	return v
}

// EnsureUpstreamBase stages the upstream base runtime from ref
// (repository@digest) on this node, serialized with runtime-base staging.
// The verified-base path reuses another node's publication when one exists.
func (h *Handler) EnsureUpstreamBase(ctx context.Context, runtime, ref, arch string) (BaseStageResult, error) {
	if !api.IsUpstreamBaseRuntime(runtime) {
		return BaseStageResult{}, fmt.Errorf("imaged: %q is not an upstream base", runtime)
	}
	parsed, err := oci.ParseReference(ref)
	if err != nil {
		return BaseStageResult{}, fmt.Errorf("imaged: upstream base %s reference %q: %w", runtime, ref, err)
	}
	if parsed.Digest == "" {
		return BaseStageResult{}, fmt.Errorf("imaged: upstream base %s needs a digest reference", runtime)
	}
	if base, prefix, ok := api.ParseUpstreamBaseRuntime(runtime); !ok || !strings.HasPrefix(strings.TrimPrefix(parsed.Digest, "sha256:"), prefix) ||
		!h.upstreamRepositoryMatches(base, parsed) {
		return BaseStageResult{}, fmt.Errorf("imaged: upstream base %s does not name %s", runtime, ref)
	}
	h.upstreamBaseMu.Lock()
	defer h.upstreamBaseMu.Unlock()
	key := storagekey.BaseForArch(runtime, arch)
	digestKey := storagekey.BaseDigestForArch(runtime, arch)
	if err := h.forgetCollectedUpstreamBase(ctx, key, digestKey); err != nil {
		return BaseStageResult{}, err
	}
	return h.EnsureBaseExt4(withUpstreamBaseStage(ctx), ref, key, digestKey, key, "", "")
}

// forgetCollectedUpstreamBase evicts this node's cached copy of a base that
// GC removed from the shared store. Its producer row outlives the objects, so
// the verified-base path would otherwise accept the cached bytes and never
// publish them again, leaving other nodes without drive0. With the cache gone
// the stage rebuilds and republishes the base, its sidecars and its scan.
func (h *Handler) forgetCollectedUpstreamBase(ctx context.Context, key, digestKey string) error {
	be, err := h.storageFor()
	if err != nil {
		return err
	}
	cache, rel, err := storage.CacheBackendForKey(be, key)
	if err != nil || cache == nil {
		return err // not cache-backed: GC removed the only copy
	}
	rc, err := cache.GetParent(ctx, rel)
	if err == nil {
		return rc.Close()
	}
	if !errors.Is(err, storage.ErrNotFound) {
		return fmt.Errorf("imaged: check shared upstream base %s: %w", key, err)
	}
	for _, k := range []string{key, digestKey} {
		if c, r, err := storage.CacheBackendForKey(be, k); err == nil && c != nil {
			if err := c.EvictLocal(r); err != nil {
				return fmt.Errorf("imaged: evict collected upstream base %s: %w", k, err)
			}
		}
	}
	h.log.Info("imaged: upstream base was collected from the shared store; restaging", "key", key)
	return nil
}

func (h *Handler) upstreamRepositoryMatches(base api.UpstreamBase, ref oci.Reference) bool {
	want, err := oci.ParseReference(h.upstreamRepository(base) + ":latest")
	return err == nil && ref.Registry == want.Registry && ref.Repository == want.Repository
}

// ensureAssignedUpstreamBase stages an upstream base a deployment assigned to
// this node records. The base's current producer names the exact reference it
// was built from; the index is the fallback for a producer this store lost.
func (h *Handler) ensureAssignedUpstreamBase(ctx context.Context, runtime, arch string) error {
	ref := ""
	if store, ok := h.store.(state.BaseImageProducerStore); ok {
		if producer, err := store.GetCurrentBaseImageProducer(ctx, storagekey.BaseForArch(runtime, arch)); err == nil {
			ref = producer.Input.SourceReference
		}
	}
	if ref == "" {
		var err error
		if ref, err = h.upstreamIndexReference(ctx, runtime); err != nil {
			return err
		}
	}
	if ref == "" {
		return fmt.Errorf("imaged: upstream base %s has no recorded reference", runtime)
	}
	_, err := h.EnsureUpstreamBase(ctx, runtime, ref, arch)
	return err
}

// upstreamIndexReference is the staging reference the index holds for
// runtime, or "". Any valid entry serves, including one no polled tag points
// at any more: the deployment recorded the base when it matched.
func (h *Handler) upstreamIndexReference(ctx context.Context, runtime string) (string, error) {
	entries, err := h.upstreamIndexEntries(ctx, false)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if api.UpstreamBaseRuntime(e.Name, e.SelectedDigest) == runtime {
			return e.Reference, nil
		}
	}
	return "", nil
}

// CollectUpstreamBases removes staged upstream bases no deployment can boot
// any more, once their producer is older than api.UpstreamBaseUnusedRetention,
// and index entries past api.UpstreamBaseIndexRetention. A deployment keeps
// its base until it fails or is cancelled: live and superseded deployments
// stay restorable and rollback targets.
func (h *Handler) CollectUpstreamBases(ctx context.Context, now time.Time) error {
	be, err := h.storageFor()
	if err != nil {
		return err
	}
	if err := h.collectUpstreamIndex(ctx, now); err != nil {
		h.log.Warn("imaged: upstream base index gc", "err", err)
	}
	keys, err := listStorage(ctx, be, storagekey.UpstreamBaseKeyPrefix)
	if err != nil {
		return fmt.Errorf("imaged: list upstream bases: %w", err)
	}
	if len(keys) == 0 {
		return nil
	}
	// Serialize with this node's staging (EnsureUpstreamBase takes the same
	// lock after a deployment records its base), and read the deployments
	// only once holding it: a deployment that records a base after this read
	// waits for the lock and restages anything deleted here.
	h.upstreamBaseMu.Lock()
	defer h.upstreamBaseMu.Unlock()
	used, err := h.usedUpstreamBases(ctx)
	if err != nil {
		return err
	}
	producers, _ := h.store.(state.BaseImageProducerStore)
	byBase := upstreamBaseObjects(keys)
	candidates := make(map[string][]string)
	for baseKey, objects := range byBase {
		runtime, ok := upstreamRuntimeOfBaseKey(baseKey)
		if !ok || used[runtime] {
			continue
		}
		if producers == nil {
			continue // no age to judge by: keep
		}
		// A base with no producer yet may be mid-stage on another node:
		// keep it, as one of unknown age.
		p, err := producers.GetCurrentBaseImageProducer(ctx, baseKey)
		if err != nil || now.Sub(p.PublishedAt) < api.UpstreamBaseUnusedRetention {
			continue
		}
		candidates[baseKey] = objects
	}
	if len(candidates) == 0 {
		return nil
	}
	// Another node may have recorded a candidate since the first read.
	if used, err = h.usedUpstreamBases(ctx); err != nil {
		return err
	}
	for baseKey, objects := range candidates {
		if runtime, _ := upstreamRuntimeOfBaseKey(baseKey); used[runtime] {
			continue
		}
		// The scan sidecar lives under scans/, not beside the ext4.
		objects = append(objects, wire.ScanKeyForBaseKey(baseKey))
		for _, key := range objects {
			if err := be.Delete(ctx, key); err != nil && !errors.Is(err, storage.ErrNotFound) {
				h.log.Warn("imaged: delete unused upstream base object", "key", key, "err", err)
			}
		}
		h.log.Info("imaged: removed unused upstream base", "base", baseKey, "objects", len(objects))
	}
	return nil
}

// usedUpstreamBases is every upstream base a deployment that can still boot
// (anything but failed or cancelled) records.
func (h *Handler) usedUpstreamBases(ctx context.Context) (map[string]bool, error) {
	deps, err := h.store.ListAllDeployments(ctx)
	if err != nil {
		return nil, fmt.Errorf("imaged: list deployments for upstream base gc: %w", err)
	}
	used := make(map[string]bool)
	for _, d := range deps {
		if api.IsUpstreamBaseRuntime(d.RuntimeBase) && d.Status != state.DeployFailed && d.Status != state.DeployCancelled {
			used[d.RuntimeBase] = true
		}
	}
	return used, nil
}

func (h *Handler) collectUpstreamIndex(ctx context.Context, now time.Time) error {
	be, err := h.storageFor()
	if err != nil {
		return err
	}
	keys, err := listStorage(ctx, be, storagekey.UpstreamBaseIndexPrefix)
	if err != nil {
		return err
	}
	for _, key := range keys {
		entry, err := readUpstreamIndexEntry(ctx, be, key)
		var syntaxErr *json.SyntaxError
		var typeErr *json.UnmarshalTypeError
		corrupt := errors.As(err, &syntaxErr) || errors.As(err, &typeErr) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)
		switch {
		case err != nil && !corrupt:
			continue // a storage error says nothing about the entry: keep it
		case err == nil && now.Sub(entry.LastSeen) <= api.UpstreamBaseIndexRetention:
			continue
		}
		if err := be.Delete(ctx, key); err != nil {
			h.log.Warn("imaged: delete expired upstream base index entry", "key", key, "err", err)
		}
	}
	return nil
}

// upstreamBaseObjects groups listed keys under the base ext4 they belong to:
// the ext4 itself and its sidecars (.digest, .content, the scan sidecar).
func upstreamBaseObjects(keys []string) map[string][]string {
	out := make(map[string][]string)
	for _, key := range keys {
		i := strings.Index(key, ".ext4")
		if i < 0 {
			continue
		}
		base := key[:i+len(".ext4")]
		out[base] = append(out[base], key)
	}
	return out
}

// upstreamRuntimeOfBaseKey inverts storagekey.BaseForArch for an upstream
// base: base/<runtime>-<arch>.ext4.
func upstreamRuntimeOfBaseKey(baseKey string) (string, bool) {
	name, ok := strings.CutPrefix(baseKey, "base/")
	if !ok {
		return "", false
	}
	name, ok = strings.CutSuffix(name, ".ext4")
	if !ok {
		return "", false
	}
	i := strings.LastIndex(name, "-")
	if i < 0 {
		return "", false
	}
	runtime := name[:i]
	return runtime, api.IsUpstreamBaseRuntime(runtime) && storagekey.BaseForArch(runtime, name[i+1:]) == baseKey
}

// listStorage lists the keys starting with prefix on a backend that can list.
// One that cannot holds no index and no upstream base imaged could enumerate,
// so it lists nothing. The local backend lists directories, not string
// prefixes, so the prefix's directory is listed and filtered.
func listStorage(ctx context.Context, be storage.StorageBackend, prefix string) ([]string, error) {
	lister, ok := be.(storage.LocalArtifactLister)
	if !ok {
		return nil, nil
	}
	dir := prefix[:strings.LastIndex(prefix, "/")+1]
	keys, err := lister.List(ctx, dir)
	if err != nil {
		return nil, err
	}
	out := keys[:0]
	for _, key := range keys {
		if strings.HasPrefix(key, prefix) {
			out = append(out, key)
		}
	}
	return out, nil
}
