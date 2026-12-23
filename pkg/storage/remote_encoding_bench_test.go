package storage

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// TestRemoteEncodingCaptureBench times what a pause capture's upload and a
// remote resume's download cost with and without the extent encoding
// (ADR-1135): the encode Put runs before the upload, the object's size, and
// the decode into a sparse cache file. It asserts nothing about the numbers
// and runs only when FAAS_TEST_STORAGE_ENCODE_BENCH names a directory on the
// filesystem to measure (a production node cache is XFS).
func TestRemoteEncodingCaptureBench(t *testing.T) {
	dir := os.Getenv("FAAS_TEST_STORAGE_ENCODE_BENCH")
	if dir == "" {
		t.Skip("set FAAS_TEST_STORAGE_ENCODE_BENCH to a scratch directory")
	}
	dir, err := os.MkdirTemp(dir, "encode-bench-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("TMPDIR", dir)
	ctx := context.Background()
	const key = "snap/sandbox-session-bench/captures/bench/v2/mem"
	const rounds = 3
	for _, c := range []struct{ logicalMB, dataMB int }{{1024, 64}, {1024, 256}, {1024, 512}, {2048, 256}} {
		src := sparseMemoryFile(t, dir, int64(c.logicalMB)<<20, int64(c.dataMB)<<20)
		type result struct{ encodeMS, decodeMS, objectMB int64 }
		results := map[bool][]result{}
		for range rounds {
			for _, sparse := range []bool{false, true} {
				f, err := os.Open(src) //nolint:forbidigo // the test's own file.
				if err != nil {
					t.Fatal(err)
				}
				began := time.Now()
				body, metadata, cleanup, err := encodeRemoteArtifact(ctx, "s3", "faas-bench-*.zst", key, f, snapshotCompressionZstd, sparse)
				if err != nil {
					t.Fatalf("encode sparse=%v: %v", sparse, err)
				}
				var r result
				r.encodeMS = time.Since(began).Milliseconds()
				if st, err := body.(*os.File).Stat(); err == nil {
					r.objectMB = st.Size() >> 20
				}
				dst, err := os.CreateTemp(dir, "fill-*")
				if err != nil {
					t.Fatal(err)
				}
				began = time.Now()
				decoded, err := decodeRemoteArtifact("s3", key, io.NopCloser(body), metadata)
				if err != nil {
					t.Fatalf("decode sparse=%v: %v", sparse, err)
				}
				n, err := copyArtifactContext(ctx, dst, decoded, key)
				if err != nil || n != int64(c.logicalMB)<<20 {
					t.Fatalf("fill sparse=%v: %d bytes, %v", sparse, n, err)
				}
				r.decodeMS = time.Since(began).Milliseconds()
				_ = decoded.Close()
				_ = dst.Close()
				_ = os.Remove(dst.Name())
				cleanup()
				_ = f.Close()
				results[sparse] = append(results[sparse], r)
			}
		}
		for _, sparse := range []bool{false, true} {
			rs := results[sparse]
			med := func(get func(result) int64) string {
				vals := make([]int64, 0, len(rs))
				for _, r := range rs {
					vals = append(vals, get(r))
				}
				slices.Sort(vals)
				return fmt.Sprintf("%d (%d–%d)", vals[len(vals)/2], vals[0], vals[len(vals)-1])
			}
			t.Logf("%d MB image, %d MB data, extents=%-5v encode_ms %s | decode_ms %s | object_mb %s", c.logicalMB, c.dataMB, sparse,
				med(func(r result) int64 { return r.encodeMS }), med(func(r result) int64 { return r.decodeMS }), med(func(r result) int64 { return r.objectMB }))
		}
		_ = os.Remove(src)
	}
}

// sparseMemoryFile writes a logical-size file holding data bytes in 1 MiB
// runs spread evenly, the rest holes. Each page is half random and half
// constant, which zstd compresses about as well as guest memory (2–2.5×).
func sparseMemoryFile(t *testing.T, dir string, logical, data int64) string {
	t.Helper()
	path := filepath.Join(dir, fmt.Sprintf("mem-%d-%d", logical>>20, data>>20))
	f, err := os.Create(path) //nolint:forbidigo // the test's own file.
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := f.Truncate(logical); err != nil {
		t.Fatal(err)
	}
	const run = 1 << 20
	runs := data / run
	stride := logical / runs
	rng := rand.New(rand.NewPCG(1, uint64(logical+data)))
	buf := make([]byte, run)
	for i := range runs {
		for p := 0; p < run; p += 4096 {
			for j := 0; j < 2048; j += 8 {
				v := rng.Uint64()
				for k := range 8 {
					buf[p+j+k] = byte(v >> (8 * k))
				}
			}
			for j := 2048; j < 4096; j++ {
				buf[p+j] = byte(i)
			}
		}
		if _, err := f.WriteAt(buf, i*stride); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
	return path
}
