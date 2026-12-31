package docsindex

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/docs"
	"github.com/onebox-faas/faas/pkg/productcap"
)

// TestShippedListIsCurrent keeps docs/shipped.go in step with
// docs/customer-pages.json and the product catalog. Run
// UPDATE_DOCS_INDEX=1 go test ./pkg/docsindex to rewrite it.
func TestShippedListIsCurrent(t *testing.T) {
	catalog, err := productcap.Load()
	if err != nil {
		t.Fatal(err)
	}
	list, err := ShippedList(filepath.Join("..", "..", "docs"), catalog)
	if err != nil {
		t.Fatal(err)
	}
	want, err := Source(list)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("..", "..", "docs", "shipped.go")
	if os.Getenv("UPDATE_DOCS_INDEX") == "1" {
		if err := os.WriteFile(path, want, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("docs/shipped.go is stale; run UPDATE_DOCS_INDEX=1 go test ./pkg/docsindex")
	}
}

// The binaries hold the listed pages and nothing else from docs/.
func TestOnlyShippedPagesAreEmbedded(t *testing.T) {
	listed := map[string]bool{}
	for _, p := range docs.Shipped {
		listed[p.File] = true
	}
	embedded := 0
	err := fs.WalkDir(docs.Files, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		embedded++
		if !listed[path] {
			t.Errorf("%s is embedded but not a shipped page", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if embedded != len(listed) || embedded == 0 {
		t.Errorf("embedded %d files, shipped list names %d", embedded, len(listed))
	}
}

func TestIndexHoldsPublishedAndUnlockablePreviewPagesOnly(t *testing.T) {
	pages, err := Pages()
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
