package rootfs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestLayerPartName(t *testing.T) {
	tests := []struct{ rel, want string }{
		{"app/node_modules/next/dist/server.js", "next"},
		{"upper/app/node_modules/@prisma/engines/libquery.so", "@prisma/engines"},
		{"app/node_modules/.pnpm/@prisma+client@5.1.0/node_modules/@prisma/client/index.js", "@prisma/client"},
		{"app/node_modules/a/node_modules/b/index.js", "b"},
		{"app/node_modules/.package-lock.json", "app/node_modules"},
		{"app/node_modules/@scope/index.js", "@scope"},
		{"usr/local/lib/python3.12/site-packages/numpy/core/x.so", "numpy"},
		{"usr/local/lib/python3.12/site-packages/numpy-2.1.0.dist-info/RECORD", "numpy"},
		{"usr/local/lib/python3.12/site-packages/numpy.libs/libopenblas.so", "numpy"},
		{"app/caf\xe9/x", "app/caf?"},
		{"usr/lib/python3/dist-packages/yaml/__init__.py", "yaml"},
		{"usr/local/lib/python3.12/site-packages/six.py", "usr/local/lib/python3.12/site-packages"},
		{"app/.next/static/chunk.js", "app/.next"},
		{"app/server.js", "app/server.js"},
		{"guest-init", "guest-init"},
	}
	for _, tt := range tests {
		if got := layerPartName(tt.rel); got != tt.want {
			t.Errorf("layerPartName(%q) = %q, want %q", tt.rel, got, tt.want)
		}
	}
}

func TestLargestParts(t *testing.T) {
	root := t.TempDir()
	write := func(rel string, size int) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("app/node_modules/@prisma/engines/a.so", 5000)
	write("app/node_modules/@prisma/engines/b.so", 3000)
	write("app/node_modules/prisma/cli.js", 6000)
	write("app/node_modules/tiny/index.js", 10)
	write("app/.next/x.js", 2000)
	write("app/server.js", 100)
	if err := os.Symlink("cli.js", filepath.Join(root, "app/node_modules/prisma/link.js")); err != nil {
		t.Fatal(err)
	}
	parts, err := LargestParts(root, 3)
	if err != nil {
		t.Fatal(err)
	}
	want := []api.AppLayerPart{{Name: "@prisma/engines", Bytes: 8000}, {Name: "prisma", Bytes: 6000}, {Name: "app/.next", Bytes: 2000}}
	if fmt.Sprint(parts) != fmt.Sprint(want) {
		t.Fatalf("parts = %v, want %v", parts, want)
	}
}

func TestWithLayerBreakdown(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "app/node_modules/big"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "app/node_modules/big/x"), make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	free, _ := api.LimitsFor(api.PlanFree)
	hobby, _ := api.LimitsFor(api.PlanHobby)
	refusal := api.ErrAppLayerTooLarge(free, 300<<20)
	err := withLayerBreakdown(refusal, free, root, 300, 290<<20, false)
	if p := api.AsProblem(err); p != refusal {
		t.Fatalf("AsProblem = %v, want the refusal", p)
	}
	b, ok := AppLayerBreakdownOf(fmt.Errorf("imaged: build: %w", err))
	if !ok {
		t.Fatal("breakdown lost through wrapping")
	}
	if b.Plan != api.PlanFree || b.CapMB != free.EphemeralDiskMaxMB() || b.RequiredMB != 300 {
		t.Fatalf("breakdown = %+v", b)
	}
	if b.FitsPlan != api.PlanHobby || b.FitsCapMB != hobby.EphemeralDiskMaxMB() {
		t.Fatalf("fits = %s %d, want hobby", b.FitsPlan, b.FitsCapMB)
	}
	if len(b.Parts) != 1 || b.Parts[0].Name != "big" {
		t.Fatalf("parts = %v", b.Parts)
	}

	// Other errors and an unwalkable tree keep the bare error.
	other := errors.New("boom")
	if got := withLayerBreakdown(other, free, root, 300, 0, false); !errors.Is(got, other) || hasBreakdown(got) {
		t.Fatalf("other error wrapped: %v", got)
	}
	if got := withLayerBreakdown(refusal, free, filepath.Join(root, "missing"), 300, 0, false); !errors.Is(got, refusal) || hasBreakdown(got) {
		t.Fatalf("missing tree = %v, want the bare refusal", got)
	}

	// The full-rootfs ceiling reports file bytes against the ceiling.
	ceiling := api.MaxFullRootfsLayerBytes[api.PlanHobby]
	err = withCeilingBreakdown(api.ErrAppLayerTooLarge(hobby, ceiling+1), hobby, root, 300, ceiling+(10<<20), ceiling)
	b, _ = AppLayerBreakdownOf(err)
	if !b.Ceiling || b.CapMB != int(ceiling>>20) || b.RequiredMB != int(ceiling>>20)+10 || b.FitsPlan != api.PlanPro {
		t.Fatalf("ceiling breakdown = %+v", b)
	}
}

func hasBreakdown(err error) bool {
	_, ok := AppLayerBreakdownOf(err)
	return ok
}
