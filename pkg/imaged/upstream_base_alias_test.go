package imaged

// adr: 20261205152258 (amendment 1: moved aliases)

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

func TestUpstreamIndexKeepsEveryTagOfADigest(t *testing.T) {
	ctx := context.Background()
	node := upstreamTestImage(t, "docker.io/library/node", diffs("alpine", "node26"))
	resolver := &upstreamTestResolver{byRef: map[string]oci.ImageResolution{
		"docker.io/library/node:26-alpine":  node,
		"docker.io/library/node:lts-alpine": node,
	}}
	h, be := newUpstreamTestHandler(t, resolver, nil)
	_ = h.RefreshUpstreamBaseIndex(ctx) // the other catalog tags do not resolve
	key := storagekey.UpstreamBaseIndexEntry("node26-alpine", strings.TrimPrefix(node.Digest, "sha256:"))
	entry, err := readUpstreamIndexEntry(ctx, be, key)
	if err != nil || !slices.Equal(entry.seenTags(), []string{"26-alpine", "lts-alpine"}) {
		t.Fatalf("entry = %+v %v, want both tags", entry, err)
	}
}

func TestUpstreamIndexRetiresOnlyMovedAliasDigests(t *testing.T) {
	ctx := context.Background()
	h, be := newUpstreamTestHandler(t, &upstreamTestResolver{}, nil)
	now := time.Now()
	put := func(hex, tag string, tags []string) upstreamIndexEntry {
		digest := "sha256:" + strings.Repeat(hex, 32)
		e := upstreamIndexEntry{Name: "node24-alpine", Reference: "docker.io/library/node@" + digest, SelectedDigest: digest,
			Tag: tag, Tags: tags, DiffIDs: diffs("alpine", "node-"+hex), FirstSeen: now, LastSeen: now}
		putIndexEntry(t, be, storagekey.UpstreamBaseIndexEntry(e.Name, strings.Repeat(hex, 32)), e)
		return e
	}
	// Written before Tags existed, by the alias that has since moved away.
	moved := put("ab", "lts-alpine", nil)
	// The alias and the version tag shared this digest.
	shared := put("cd", "lts-alpine", []string{"24-alpine", "lts-alpine"})

	if upstreamIndexEntryPolled(moved) || !upstreamIndexEntryPolled(shared) {
		t.Fatal("want the alias-only digest retired and the shared one kept")
	}
	entries, err := h.upstreamIndexEntries(ctx, false)
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries = %+v %v, want both still valid", entries, err)
	}
	// A deployment that recorded the moved digest can still restage it from
	// the index when its producer row is lost.
	ref, err := h.upstreamIndexReference(ctx, api.UpstreamBaseRuntime(moved.Name, moved.SelectedDigest))
	if err != nil || ref != moved.Reference {
		t.Fatalf("fallback reference = %q %v, want %q", ref, err, moved.Reference)
	}
}

func TestUpstreamIndexEntryValidOnANonDockerHubRegistry(t *testing.T) {
	now := time.Now()
	hex := strings.Repeat("ef", 32)
	e := upstreamIndexEntry{Name: "dotnet10-aspnet", Reference: "mcr.microsoft.com/dotnet/aspnet@sha256:" + hex,
		SelectedDigest: "sha256:" + hex, Tag: "10.0", DiffIDs: diffs("debian", "aspnet"), LastSeen: now}
	key := storagekey.UpstreamBaseIndexEntry(e.Name, hex)
	if !(&Handler{}).upstreamIndexEntryUsable(e, key, now) {
		t.Fatal("MCR entry rejected")
	}
	e.Reference = "docker.io/dotnet/aspnet@sha256:" + hex
	if (&Handler{}).upstreamIndexEntryUsable(e, key, now) {
		t.Fatal("same repository path on another registry accepted")
	}
	// The test override re-homes it like a Docker Hub entry.
	e.Reference = "127.0.0.1:5000/dotnet/aspnet@sha256:" + hex
	if !(&Handler{}).WithUpstreamBaseRegistry("127.0.0.1:5000").upstreamIndexEntryUsable(e, key, now) {
		t.Fatal("override host entry rejected")
	}
}
