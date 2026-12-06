package imaged

// adr: 20261205152258. Popular public base images as shared drive0.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	Reference      string    `json:"reference"`
	SelectedDigest string    `json:"selected_digest"`
	Tag            string    `json:"tag"`
	DiffIDs        []string  `json:"diff_ids"`
	FirstSeen      time.Time `json:"first_seen"`
	LastSeen       time.Time `json:"last_seen"`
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
}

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
	var firstErr error
	indexed := 0
	for _, base := range api.UpstreamBaseCatalog {
		for _, tag := range base.Tags {
			if err := h.indexUpstreamTag(ctx, resolver, be, base, tag, now); err != nil {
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

func (h *Handler) indexUpstreamTag(ctx context.Context, resolver oci.ImageResolver, be upstreamIndexStorage, base api.UpstreamBase, tag string, now time.Time) error {
	resolved, err := resolver.ResolveImage(ctx, h.upstreamRepository(base)+":"+tag, nil)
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
		Tag: tag, DiffIDs: image.DiffIDs, FirstSeen: now, LastSeen: now}
	if prior, err := readUpstreamIndexEntry(ctx, be, key); err == nil && prior.SelectedDigest == entry.SelectedDigest && !prior.FirstSeen.IsZero() {
		entry.FirstSeen = prior.FirstSeen
	}
	body, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	return be.Put(ctx, key, bytes.NewReader(body))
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

// upstreamIndexEntries is the matchable index: catalog entries only, seen
// within api.UpstreamBaseIndexRetention. A refresh runs first when this
// process has not refreshed within api.UpstreamBaseIndexRefresh, so the first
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
	defer h.upstreamIndex.mu.Unlock()
	if !h.upstreamIndex.loadedAt.IsZero() && now.Sub(h.upstreamIndex.loadedAt) < upstreamIndexCacheTTL {
		return h.upstreamIndex.entries, nil
	}
	entries, err := h.loadUpstreamIndex(ctx, now)
	if err != nil {
		return nil, err
	}
	h.upstreamIndex.entries, h.upstreamIndex.loadedAt = entries, now
	return entries, nil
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
		if err != nil || !h.upstreamIndexEntryUsable(entry, key, now) {
			continue
		}
		out = append(out, entry)
	}
	return out, nil
}

// upstreamIndexEntryUsable rejects an entry that left the catalog, came from
// a tag its entry no longer polls, aged out, or does not belong at its key
// (the index is a hint, but a mislabeled entry must not stage one catalog
// name's bytes under another's). The tag check retires a moved alias at once:
// when lts-alpine moved from node24-alpine to node26-alpine, its old digests
// stopped matching as node24-alpine instead of winning the name tie for 90
// days.
func (h *Handler) upstreamIndexEntryUsable(entry upstreamIndexEntry, key string, now time.Time) bool {
	if api.UpstreamBaseRuntime(entry.Name, entry.SelectedDigest) == "" || len(entry.DiffIDs) == 0 ||
		now.Sub(entry.LastSeen) > api.UpstreamBaseIndexRetention ||
		key != storagekey.UpstreamBaseIndexEntry(entry.Name, strings.TrimPrefix(entry.SelectedDigest, "sha256:")) {
		return false
	}
	base := api.UpstreamBaseByName(entry.Name)
	ref, err := oci.ParseReference(entry.Reference)
	if err != nil || base == nil || ref.Digest != entry.SelectedDigest || !base.HasTag(entry.Tag) {
		return false
	}
	return h.upstreamRepositoryMatches(*base, ref)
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
// Every direct image is also matched for accounts the flag does not release,
// from the stored index without refreshing it, and logged ("upstream base
// match"): the bottom DiffID of an unmatched image says which public base it
// was built on, which is how the catalog follows real demand.
func (h *Handler) upstreamBaseFor(ctx context.Context, app state.App, dep state.Deployment, acct state.Account, prepared preparedContainerWorkload) (upstreamMatch, bool) {
	// Only a direct container image may record a runtime_base: schedd refuses
	// one on a function or an app with a runtime (sched.deploymentBaseKey).
	if !isDirectOCIImage(app, dep) || prepared.Evidence == nil {
		return upstreamMatch{}, false
	}
	image, err := imagechain.Validate(prepared.Evidence, prepared.SourceDigest, prepared.Digest)
	if err != nil || len(image.DiffIDs) == 0 {
		return upstreamMatch{}, false
	}
	released := h.upstreamBasesOn(app, acct)
	entries, err := h.upstreamIndexEntries(ctx, released)
	if err != nil {
		if released {
			h.log.Warn("imaged: upstream base index unavailable", "app", app.Slug, "err", err)
		}
		return upstreamMatch{}, false
	}
	entry, ok := matchUpstreamBase(entries, image.DiffIDs)
	h.log.Info("imaged: upstream base match", "app", app.Slug, "deployment", dep.ID,
		"released", released, "matched", ok, "upstream_base", entry.Name,
		"bottom_diff_id", image.DiffIDs[0], "layers", len(image.DiffIDs))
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
		entries, err := h.upstreamIndexEntries(ctx, false)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if api.UpstreamBaseRuntime(e.Name, e.SelectedDigest) == runtime {
				ref = e.Reference
				break
			}
		}
	}
	if ref == "" {
		return fmt.Errorf("imaged: upstream base %s has no recorded reference", runtime)
	}
	_, err := h.EnsureUpstreamBase(ctx, runtime, ref, arch)
	return err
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
