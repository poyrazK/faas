package docsindex

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/productcap"
)

func build(t *testing.T) []byte {
	t.Helper()
	catalog, err := productcap.Load()
	if err != nil {
		t.Fatal(err)
	}
	gz, err := Build(filepath.Join("..", "..", "docs"), catalog)
	if err != nil {
		t.Fatal(err)
	}
	return gz
}

// TestIndexIsCurrent keeps the shipped index in step with docs/. Run
// UPDATE_DOCS_INDEX=1 go test ./pkg/docsindex to rewrite it.
func TestIndexIsCurrent(t *testing.T) {
	gz := build(t)
	if os.Getenv("UPDATE_DOCS_INDEX") == "1" {
		if err := os.WriteFile("index.json.gz", gz, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if !bytes.Equal(gz, indexGz) {
		t.Fatal("pkg/docsindex/index.json.gz is stale; run UPDATE_DOCS_INDEX=1 go test ./pkg/docsindex")
	}
}

func TestIndexHoldsPublishedAndUnlockablePreviewPagesOnly(t *testing.T) {
	pages, err := decode(build(t))
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]Page{}
	for _, p := range pages {
		by[p.Slug] = p
	}
	if p, ok := by["networking"]; !ok || p.Preview() || p.Title == "" || p.Summary == "" {
		t.Errorf("published page networking: %+v", p)
	}
	// Redis-compatible caches reached beta (ADR-20261208222405): a published
	// page, no longer one a capability unlocks.
	if p, ok := by["redis"]; !ok || p.Preview() {
		t.Errorf("published page redis: %+v", p)
	}
	// Worker pools reached beta (ADR-20261224183000): a published page.
	if p, ok := by["workers"]; !ok || p.Preview() {
		t.Errorf("published page workers: %+v", p)
	}
	if p := by["email"]; !slices.Contains(p.Capabilities, "email") {
		t.Errorf("preview page email should be unlocked by email, got %v", p.Capabilities)
	}
	// The selling guide opens only for accounts admitted to sell: not through
	// api-consumers, which links to the same page.
	if p := by["api-monetization"]; !slices.Equal(p.Capabilities, []string{"api-monetization"}) {
		t.Errorf("api-monetization should be unlocked by api-monetization alone, got %v", p.Capabilities)
	}
	// Environment branches reached beta (ADR-20261031193635 amendment
	// 2026-12-15): a published page.
	if p, ok := by["environment-branches"]; !ok || p.Preview() {
		t.Errorf("published page environment-branches: %+v", p)
	}
	for _, internal := range []string{"log-search", "incidents", "api-hosting"} {
		if _, ok := by[internal]; ok {
			t.Errorf("internal or dark page %s must not be in the index", internal)
		}
	}
	if _, ok := by[""]; ok {
		t.Error("the empty route must not be a page")
	}
	for _, p := range pages {
		if strings.HasPrefix(p.Body, "# ") {
			t.Errorf("%s: body keeps its title", p.Slug)
		}
	}
}

func TestSummaryIsTheFirstProseSentence(t *testing.T) {
	got := summary("> Preview. Only for some.\n\nGregale runs [Valkey](https://valkey.io) caches. More text.\n\n## Next")
	if got != "Gregale runs Valkey caches." {
		t.Errorf("summary = %q", got)
	}
}
