package api

import (
	"strings"
	"testing"
)

const testUpstreamDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestUpstreamBaseRuntimeRoundTrip(t *testing.T) {
	for _, base := range UpstreamBaseCatalog {
		id := UpstreamBaseRuntime(base.Name, testUpstreamDigest)
		if id != "upstream-"+base.Name+"-0123456789abcdef01234567" {
			t.Fatalf("UpstreamBaseRuntime(%s) = %q", base.Name, id)
		}
		if !IsUpstreamBaseRuntime(id) {
			t.Fatalf("IsUpstreamBaseRuntime(%q) = false", id)
		}
		got, prefix, ok := ParseUpstreamBaseRuntime(id)
		if !ok || got.Name != base.Name || prefix != "0123456789abcdef01234567" {
			t.Fatalf("ParseUpstreamBaseRuntime(%q) = %+v %q %v", id, got, prefix, ok)
		}
	}
}

func TestUpstreamBaseRuntimeRejectsInvalidInput(t *testing.T) {
	for _, tc := range []struct{ name, digest string }{
		{"node22-alpine", "sha256:short"},
		{"node22-alpine", strings.TrimPrefix(testUpstreamDigest, "sha256:")},
		{"node22-alpine", "sha512:" + strings.Repeat("a", 64)},
		{"ubuntu", testUpstreamDigest}, // not in the catalog
		{"", testUpstreamDigest},
	} {
		if got := UpstreamBaseRuntime(tc.name, tc.digest); got != "" {
			t.Fatalf("UpstreamBaseRuntime(%q, %q) = %q, want empty", tc.name, tc.digest, got)
		}
	}
}

func TestParseUpstreamBaseRuntimeRejectsOtherRuntimes(t *testing.T) {
	for _, rt := range []string{"", "node22", "upstream-node22-alpine", "upstream-node22-alpine-XYZ456789abcdef01234567",
		"upstream-node22-alpine-0123456789abcdef0123456", "upstream-ubuntu-0123456789abcdef01234567", "upstream--0123456789abcdef01234567"} {
		if _, _, ok := ParseUpstreamBaseRuntime(rt); ok {
			t.Fatalf("ParseUpstreamBaseRuntime(%q) ok", rt)
		}
	}
	// A shape-valid id whose entry left the catalog still validates as a
	// stored row but is never staged again.
	if !IsUpstreamBaseRuntime("upstream-ubuntu-0123456789abcdef01234567") {
		t.Fatal("IsUpstreamBaseRuntime rejects a removed catalog entry's id")
	}
}
