package storage

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

// copyOver runs one node copy; the chunks are copied, as gRPC would.
func copyOver(t *testing.T, srcBase, cur, dstBase, dst string) NodeCopyEnd {
	t.Helper()
	w, err := NewNodeCopyWriter(dst, dstBase)
	if err != nil {
		t.Fatal(err)
	}
	end, err := SendNodeCopy(context.Background(), srcBase, cur, func(c NodeCopyChunk) error {
		c.Data = bytes.Clone(c.Data)
		return w.Write(c)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Finish(end); err != nil {
		t.Fatal(err)
	}
	return end
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Every round reproduces the source exactly, whatever was written, zeroed,
// grown or cut since the round before.
func TestNodeCopyRoundsReproduceTheSource(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	dir := t.TempDir()
	content := make([]byte, 5<<20+123)
	for i := range 3 << 20 {
		content[i] = byte(rng.Uint32())
	}
	prevSrc, prevDst := "", ""
	for round := range 12 {
		src := filepath.Join(dir, "src", string(rune('a'+round)))
		dst := filepath.Join(dir, "dst", string(rune('a'+round)))
		for _, p := range []string{src, dst} {
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(src, content, 0o600); err != nil {
			t.Fatal(err)
		}
		copyOver(t, prevSrc, src, prevDst, dst)
		if !bytes.Equal(mustRead(t, dst), content) {
			t.Fatalf("round %d differs from its source", round)
		}
		prevSrc, prevDst = src, dst
		at := rng.IntN(len(content) - 300<<10)
		switch round % 4 {
		case 0:
			content[at] ^= 0xff
		case 1:
			clear(content[at : at+300<<10])
		case 2:
			content = append(content, make([]byte, 200<<10+7)...)
			content[len(content)-1] = 9
		case 3:
			content = content[:len(content)-400<<10]
		}
	}
}

func TestNodeCopySendsZerosAsALength(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	content := make([]byte, 8<<20)
	content[5<<20] = 1
	if err := os.WriteFile(src, content, 0o600); err != nil {
		t.Fatal(err)
	}
	end := copyOver(t, "", src, "", filepath.Join(dir, "dst"))
	if end.DataBytes != nodeCopyZeroBlock || end.Size != 8<<20 {
		t.Fatalf("sent %d data bytes of a %d byte file, want one block", end.DataBytes, end.Size)
	}
	if !bytes.Equal(mustRead(t, filepath.Join(dir, "dst")), content) {
		t.Fatal("copy differs")
	}
}

// A damaged or misordered copy never replaces the file in place.
func TestNodeCopyRefusesADamagedCopy(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	if err := os.WriteFile(src, bytes.Repeat([]byte("x"), 3<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, damage := range map[string]func(i int, c *NodeCopyChunk) (skip bool){
		"flipped byte": func(i int, c *NodeCopyChunk) bool { c.Data[0] ^= 1; return false },
		"lost chunk":   func(i int, _ *NodeCopyChunk) bool { return i == 1 },
	} {
		t.Run(name, func(t *testing.T) {
			w, err := NewNodeCopyWriter(dst, "")
			if err != nil {
				t.Fatal(err)
			}
			i := 0
			end, err := SendNodeCopy(context.Background(), "", src, func(c NodeCopyChunk) error {
				c.Data = bytes.Clone(c.Data)
				skip := damage(i, &c)
				i++
				if skip {
					return nil
				}
				return w.Write(c)
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := w.Finish(end); !errors.Is(err, ErrNodeCopyCorrupt) {
				t.Fatalf("finish = %v, want ErrNodeCopyCorrupt", err)
			}
			if string(mustRead(t, dst)) != "old" {
				t.Fatal("the damaged copy replaced the file")
			}
			if _, err := os.Stat(dst + ".receiving"); !os.IsNotExist(err) {
				t.Fatal("the damaged copy was left behind")
			}
		})
	}
	w, err := NewNodeCopyWriter(dst, "")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Abort()
	if err := w.Write(NodeCopyChunk{Offset: 10, Data: []byte("ab")}); err != nil {
		t.Fatal(err)
	}
	if err := w.Write(NodeCopyChunk{Offset: 11, Data: []byte("c")}); !errors.Is(err, ErrNodeCopyCorrupt) {
		t.Fatalf("overlapping chunk = %v", err)
	}
}

// Where the filesystem shares extents between clones, as a node's XFS does,
// a later round sends the change alone.
func TestNodeCopySendsOnlyTheChange(t *testing.T) {
	dir := t.TempDir()
	src, next := filepath.Join(dir, "src"), filepath.Join(dir, "next")
	content := make([]byte, 8<<20)
	for i := range content {
		content[i] = byte(i%251) + 1
	}
	if err := os.WriteFile(src, content, 0o600); err != nil {
		t.Fatal(err)
	}
	shared, err := CloneFile(next, src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ChangedRanges(src, next); !shared || errors.Is(err, ErrExtentsUnsupported) {
		t.Skip("this filesystem does not compare clones")
	}
	f, err := os.OpenFile(next, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte{0}, 5<<20); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		t.Fatal(err)
	}
	dst, dstNext := filepath.Join(dir, "dst"), filepath.Join(dir, "dst-next")
	copyOver(t, "", src, "", dst)
	if end := copyOver(t, src, next, dst, dstNext); end.DataBytes == 0 || end.DataBytes > 1<<20 {
		t.Fatalf("sent %d bytes after one write, want only the change", end.DataBytes)
	}
	if !bytes.Equal(mustRead(t, dstNext), mustRead(t, next)) {
		t.Fatal("the copy differs from its source")
	}
}
