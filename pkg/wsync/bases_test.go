package wsync

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func basesFixture(t *testing.T, n int) (*os.Root, string, Index) {
	t.Helper()
	dir := t.TempDir()
	idx := Index{}
	for i := range n {
		data := fmt.Appendf(nil, "file %d\n", i)
		p := fmt.Sprintf("f%d", i)
		if err := os.WriteFile(filepath.Join(dir, p), data, 0o600); err != nil {
			t.Fatal(err)
		}
		idx[p] = Entry{Path: p, Type: TypeFile, Size: int64(len(data)), Hash: hashBytes(data)}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root, filepath.Join(t.TempDir(), "pair.json"), idx
}

func basesHolds(t *testing.T, state string, idx Index) {
	t.Helper()
	b := OpenBases(state)
	for p, e := range idx {
		if data, ok := b.Get(e.Hash); !ok || hashBytes(data) != e.Hash {
			t.Fatalf("%s is not kept", p)
		}
	}
}

// basesFiles names the store's files, packs and their indexes as such.
func basesFiles(t *testing.T, state string) (files, packs int) {
	t.Helper()
	entries, err := os.ReadDir(strings.TrimSuffix(state, ".json") + basesExt)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		switch filepath.Ext(e.Name()) {
		case basesPackExt:
			packs++
		case basesIndexExt:
		default:
			files++
		}
	}
	return files, packs
}

// TestBasesPack: many files go into one pack, edits after it into files, and
// a pack mostly out of date is replaced.
func TestBasesPack(t *testing.T) {
	root, state, idx := basesFixture(t, 200)
	OpenBases(state).Keep(root, idx)
	basesHolds(t, state, idx)
	if files, packs := basesFiles(t, state); files != 0 || packs != 1 {
		t.Fatalf("%d files and %d packs", files, packs)
	}
	edit := func(from, to int) (gone []string) {
		for i := from; i < to; i++ {
			p := fmt.Sprintf("f%d", i)
			gone = append(gone, idx[p].Hash)
			data := fmt.Appendf(nil, "edit %d\n", i)
			if err := root.WriteFile(p, data, 0o600); err != nil {
				t.Fatal(err)
			}
			idx[p] = Entry{Path: p, Type: TypeFile, Size: int64(len(data)), Hash: hashBytes(data)}
		}
		OpenBases(state).Keep(root, idx)
		basesHolds(t, state, idx)
		return gone
	}
	edit(0, 3)
	if files, packs := basesFiles(t, state); files != 3 || packs != 1 {
		t.Fatalf("after 3 edits: %d files and %d packs", files, packs)
	}
	gone := edit(3, 150)
	if files, packs := basesFiles(t, state); files != 3 || packs != 1 {
		t.Fatalf("after 150 edits: %d files and %d packs", files, packs)
	}
	for _, h := range gone {
		if _, ok := OpenBases(state).Get(h); ok {
			t.Fatal("a version no longer agreed on is still kept")
		}
	}
}

// TestBasesDamaged: a pack that is cut short, or whose contents changed, is
// as good as missing, and the next Keep fills it in again.
func TestBasesDamaged(t *testing.T) {
	for name, damage := range map[string]func(pack string) error{
		"cut short": func(p string) error { return os.Truncate(p, 100) },
		"no index":  func(p string) error { return os.Remove(strings.TrimSuffix(p, basesPackExt) + basesIndexExt) },
		"no pack":   os.Remove,
		"other bytes": func(p string) error {
			return os.WriteFile(strings.TrimSuffix(p, basesPackExt)+basesIndexExt, []byte("{"), 0o600)
		},
	} {
		t.Run(name, func(t *testing.T) {
			root, state, idx := basesFixture(t, 100)
			OpenBases(state).Keep(root, idx)
			packs, err := filepath.Glob(filepath.Join(strings.TrimSuffix(state, ".json")+basesExt, "*"+basesPackExt))
			if err != nil || len(packs) != 1 {
				t.Fatalf("%v %v", packs, err)
			}
			if err := damage(packs[0]); err != nil {
				t.Fatal(err)
			}
			if _, ok := OpenBases(state).Get(idx["f50"].Hash); ok {
				t.Fatal("read from a damaged pack")
			}
			OpenBases(state).Keep(root, idx)
			basesHolds(t, state, idx)
			if files, packs := basesFiles(t, state); files != 0 || packs != 1 {
				t.Fatalf("%d files and %d packs", files, packs)
			}
		})
	}
}

// TestBasesNotText: a binary file is recorded, so it is read once, but never
// answered.
func TestBasesNotText(t *testing.T) {
	root, state, idx := basesFixture(t, 1)
	data := []byte("a\x00b")
	if err := root.WriteFile("bin", data, 0o600); err != nil {
		t.Fatal(err)
	}
	idx["bin"] = Entry{Path: "bin", Type: TypeFile, Size: 3, Hash: hashBytes(data)}
	OpenBases(state).Keep(root, idx)
	if _, ok := OpenBases(state).Get(idx["bin"].Hash); ok {
		t.Fatal("answered a binary file")
	}
	if files, _ := basesFiles(t, state); files != 2 {
		t.Fatalf("%d files", files)
	}
}
