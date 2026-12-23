package wsync

// adr: 20261218140941 — slice 3: content-defined chunks, a chunk store that
// lets a transfer resume, and chunked puts assembled from what the receiver
// already holds.

import (
	"bytes"
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func randomBytes(n int, seed uint64) []byte {
	r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return b
}

func chunkAll(t *testing.T, data []byte) []ChunkRef {
	t.Helper()
	var refs []ChunkRef
	var joined bytes.Buffer
	if err := Chunks(bytes.NewReader(data), func(ref ChunkRef, b []byte) error {
		refs = append(refs, ref)
		joined.Write(b)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(joined.Bytes(), data) {
		t.Fatal("chunks do not reassemble the input")
	}
	return refs
}

func TestChunksAreContentDefined(t *testing.T) {
	data := randomBytes(4<<20, 1)
	refs := chunkAll(t, data)
	if again := chunkAll(t, data); len(again) != len(refs) || again[3] != refs[3] {
		t.Fatal("chunking is not deterministic")
	}
	for i, r := range refs {
		if r.Size > ChunkMax || (i < len(refs)-1 && r.Size < ChunkMin) {
			t.Fatalf("chunk %d is %d bytes", i, r.Size)
		}
	}
	if avg := len(data) / len(refs); avg < ChunkAvg/2 || avg > ChunkAvg*2 {
		t.Fatalf("average chunk %d bytes, want about %d", avg, ChunkAvg)
	}
	// Insert 100 bytes in the middle: most chunks are unchanged.
	edited := append(append(append([]byte{}, data[:2<<20]...), randomBytes(100, 2)...), data[2<<20:]...)
	known := map[string]bool{}
	for _, r := range refs {
		known[r.Hash] = true
	}
	newRefs := chunkAll(t, edited)
	changed := 0
	for _, r := range newRefs {
		if !known[r.Hash] {
			changed++
		}
	}
	if changed > 3 {
		t.Fatalf("%d of %d chunks changed after a 100-byte insert", changed, len(newRefs))
	}
	if small := chunkAll(t, []byte("tiny")); len(small) != 1 || small[0].Size != 4 {
		t.Fatalf("tiny input = %+v", small)
	}
}

func TestChunkStoreAndTar(t *testing.T) {
	root := openRoot(t, t.TempDir())
	store, err := OpenChunkStore(root, ChunkStoreDir)
	if err != nil {
		t.Fatal(err)
	}
	data := randomBytes(1000, 3)
	ref := chunkAll(t, data)[0]
	if err := store.Put(ref.Hash, []byte("not it")); err == nil {
		t.Fatal("stored a chunk under the wrong hash")
	}
	if err := store.Put(ref.Hash, data); err != nil || !store.Has(ref.Hash) {
		t.Fatalf("put: %v", err)
	}
	if got, ok := store.Get(ref.Hash); !ok || !bytes.Equal(got, data) {
		t.Fatal("get")
	}
	var buf bytes.Buffer
	if err := WriteChunks(&buf, []string{ref.Hash}, store.Get); err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	if n, err := ReadChunks(bytes.NewReader(buf.Bytes()), 10, func(h string, d []byte) error { got[h] = len(d); return nil }); err != nil || n != 1 || got[ref.Hash] != 1000 {
		t.Fatalf("read chunks = %d %v %v", n, got, err)
	}
	if _, err := ReadChunks(bytes.NewReader(buf.Bytes()), 0, func(string, []byte) error { return nil }); err == nil {
		t.Fatal("read past max chunks")
	}
	if total := store.Prune(time.Hour, time.Now()); total != 1000 {
		t.Fatalf("store holds %d bytes", total)
	}
	if total := store.Prune(time.Hour, time.Now().Add(2*time.Hour)); total != 0 || store.Has(ref.Hash) {
		t.Fatal("prune kept an old chunk")
	}
}

// TestChunkedPushSendsOnlyNewChunks runs a delta push: the receiver holds
// the old version, so only the chunks around an edit travel.
func TestChunkedPushSendsOnlyNewChunks(t *testing.T) {
	localDir, remoteDir := t.TempDir(), t.TempDir()
	old := randomBytes(3<<20, 4)
	edited := append(append(append([]byte{}, old[:1<<20]...), []byte("EDIT")...), old[1<<20:]...)
	if err := os.WriteFile(filepath.Join(remoteDir, "big.bin"), old, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "big.bin"), edited, 0o644); err != nil {
		t.Fatal(err)
	}
	lroot, rroot := openRoot(t, localDir), openRoot(t, remoteDir)
	local, remote := scan(t, lroot, nil, nil), scan(t, rroot, nil, nil)
	plan := PlanPush(Index{}, local, remote, OnConflictLocal)
	if len(plan.Push) != 1 {
		t.Fatalf("plan = %+v", plan)
	}
	// Sender: chunk the file and index it to read chunks back.
	lidx := NewChunkIndex(1000)
	refs, err := lidx.AddFile(lroot, "big.bin")
	if err != nil {
		t.Fatal(err)
	}
	plan.Push[0].Chunks = refs
	// Receiver: index the version being replaced; ask what is missing.
	ridx := NewChunkIndex(1000)
	if _, err := ridx.AddFile(rroot, "big.bin"); err != nil {
		t.Fatal(err)
	}
	store, err := OpenChunkStore(rroot, ChunkStoreDir)
	if err != nil {
		t.Fatal(err)
	}
	source := func(h string) ([]byte, bool) {
		if d, ok := store.Get(h); ok {
			return d, true
		}
		return ridx.Read(rroot, h)
	}
	var missing []string
	for _, r := range refs {
		if _, ok := source(r.Hash); !ok {
			missing = append(missing, r.Hash)
		}
	}
	if len(missing) == 0 || len(missing) > 3 {
		t.Fatalf("%d of %d chunks missing", len(missing), len(refs))
	}
	// The apply fails until the missing chunks arrive.
	stream := func() *bytes.Buffer {
		var buf bytes.Buffer
		if err := WriteStream(&buf, lroot, plan.Push, false); err != nil {
			t.Fatal(err)
		}
		return &buf
	}
	opts := ApplyOptions{StagingDir: StagingPrefix + "c", MaxEntries: 10, MaxBytes: 1 << 30, Chunks: source}
	if _, err := Apply(context.Background(), rroot, ".", stream(), opts); err == nil {
		t.Fatal("applied with chunks missing")
	}
	var up bytes.Buffer
	if err := WriteChunks(&up, missing, func(h string) ([]byte, bool) { return lidx.Read(lroot, h) }); err != nil {
		t.Fatal(err)
	}
	if up.Len() > 1<<20 {
		t.Fatalf("sent %d bytes for a 4-byte edit", up.Len())
	}
	if _, err := ReadChunks(&up, 100, store.Put); err != nil {
		t.Fatal(err)
	}
	res, err := Apply(context.Background(), rroot, ".", stream(), opts)
	if err != nil || !res.Applied || res.Written != 1 {
		t.Fatalf("chunked apply = %+v, %v", res, err)
	}
	if got, _ := os.ReadFile(filepath.Join(remoteDir, "big.bin")); !bytes.Equal(got, edited) {
		t.Fatal("assembled file differs")
	}
}

func TestFetchStreamChunksLargeFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "big.bin"), randomBytes(ChunkThreshold+1, 5), 0o644); err != nil {
		t.Fatal(err)
	}
	writeTree(t, dir, map[string]string{"small.txt": "s"})
	root := openRoot(t, dir)
	idx := NewChunkIndex(1000)
	var buf bytes.Buffer
	if err := WriteFetchStream(&buf, root, ".", []string{"big.bin", "small.txt"}, FetchOptions{Index: idx, MaxBytes: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	sr, err := NewStreamReader(&buf)
	if err != nil {
		t.Fatal(err)
	}
	big, contents, err := sr.Next()
	if err != nil || contents != nil || len(big.Chunks) == 0 || big.Size != ChunkThreshold+1 {
		t.Fatalf("big = %+v, %v", big, err)
	}
	if _, ok := idx.Read(root, big.Chunks[0].Hash); !ok {
		t.Fatal("fetched chunks were not indexed")
	}
	small, contents, err := sr.Next()
	if err != nil || contents == nil || len(small.Chunks) != 0 {
		t.Fatalf("small = %+v, %v", small, err)
	}
	// An index entry goes stale once its file changes.
	if err := os.WriteFile(filepath.Join(dir, "big.bin"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := idx.Read(root, big.Chunks[0].Hash); ok {
		t.Fatal("read a chunk from a changed file")
	}
}
