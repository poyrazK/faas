package redisrdb_test

import (
	"bytes"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/redisrdb"
)

// testdata/redis84.rdb is a SAVE of Redis 8.4 (RDB 12) holding every value
// encoding a cache uses: strings (plain, integer, LZF), small and large lists,
// sets (intset, listpack, hashtable), hashes, zsets, a stream with a consumer
// group and a pending entry, keys with expiries, an integer key and an
// LZF-compressed key name.
var fixtureKeys = []string{
	"str", "12345", "num", "big:compressible", "ttl:key", "ttl:sec",
	"list:small", "set:int", "set:small", "hash:small", "zset:small", "stream",
	"list:big", "set:big", "hash:big", "zset:big", strings.Repeat("k", 80),
}

func readAll(t *testing.T, r io.Reader) (*redisrdb.Reader, []redisrdb.Record) {
	t.Helper()
	rd, err := redisrdb.NewReader(r)
	if err != nil {
		t.Fatalf("NewReader: %v", err)
	}
	var out []redisrdb.Record
	for {
		rec, err := rd.Next()
		if errors.Is(err, io.EOF) {
			return rd, out
		}
		if err != nil {
			t.Fatalf("Next after %d records: %v", len(out), err)
		}
		out = append(out, rec)
	}
}

func TestChecksumIsRedisCRC64(t *testing.T) {
	// Redis's crc64 test vector (src/crc64.c).
	if got := redisrdb.Checksum([]byte("123456789")); got != 0xe9c6d914c4b8d9ca {
		t.Fatalf("Checksum = %#x, want 0xe9c6d914c4b8d9ca", got)
	}
}

func TestReaderReadsARedisSave(t *testing.T) {
	f, err := os.Open("testdata/redis84.rdb")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	rd, recs := readAll(t, f)
	if rd.Version() != 12 {
		t.Fatalf("version = %d, want 12", rd.Version())
	}
	var keys []string
	for _, rec := range recs {
		keys = append(keys, rec.Key)
		typ, _, version, err := redisrdb.SplitDumpPayload(rec.Payload)
		if err != nil || version != 12 {
			t.Fatalf("payload of %q: type %d version %d err %v", rec.Key, typ, version, err)
		}
		wantTTL := strings.HasPrefix(rec.Key, "ttl:")
		if (rec.ExpireAtMS > 0) != wantTTL {
			t.Fatalf("%q expiry = %d, want set=%v", rec.Key, rec.ExpireAtMS, wantTTL)
		}
	}
	slices.Sort(keys)
	want := slices.Clone(fixtureKeys)
	slices.Sort(want)
	if !slices.Equal(keys, want) {
		t.Fatalf("keys = %q\nwant %q", keys, want)
	}
}

// Writing the records back and reading them again gives the same records,
// byte for byte: export writes what import reads.
func TestWriterRoundTrip(t *testing.T) {
	raw, err := os.ReadFile("testdata/redis84.rdb")
	if err != nil {
		t.Fatal(err)
	}
	_, recs := readAll(t, bytes.NewReader(raw))
	var buf bytes.Buffer
	w := redisrdb.NewWriter(&buf)
	for _, rec := range recs {
		if err := w.WriteKey(rec.Key, rec.Payload, rec.ExpireAtMS); err != nil {
			t.Fatalf("WriteKey %q: %v", rec.Key, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	rd, again := readAll(t, bytes.NewReader(buf.Bytes()))
	if rd.Version() != 12 || len(again) != len(recs) {
		t.Fatalf("round trip: version %d, %d records, want 12 and %d", rd.Version(), len(again), len(recs))
	}
	for i := range recs {
		if again[i].Key != recs[i].Key || again[i].ExpireAtMS != recs[i].ExpireAtMS || !bytes.Equal(again[i].Payload, recs[i].Payload) {
			t.Fatalf("record %d differs after the round trip: %q", i, recs[i].Key)
		}
	}
}

// Valkey 9 (RDB 80 and up) writes its own "VALKEY" magic and loads only
// that; earlier versions keep "REDIS".
func TestWriterMagicFollowsTheVersion(t *testing.T) {
	for _, tc := range []struct {
		version uint16
		magic   string
	}{{11, "REDIS0011"}, {12, "REDIS0012"}, {80, "VALKEY080"}} {
		var buf bytes.Buffer
		w := redisrdb.NewWriter(&buf)
		// A string value: type 0, then the length-prefixed bytes.
		if err := w.WriteKey("k", redisrdb.DumpPayload(0, []byte("\x01v"), tc.version), 0); err != nil {
			t.Fatalf("version %d: %v", tc.version, err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if got := buf.String()[:9]; got != tc.magic {
			t.Fatalf("version %d: header %q, want %q", tc.version, got, tc.magic)
		}
		rd, recs := readAll(t, bytes.NewReader(buf.Bytes()))
		if rd.Version() != tc.version || len(recs) != 1 {
			t.Fatalf("version %d: read back version %d, %d records", tc.version, rd.Version(), len(recs))
		}
	}
}

func TestEmptyExportIsAValidFile(t *testing.T) {
	var buf bytes.Buffer
	if err := redisrdb.NewWriter(&buf).Close(); err != nil {
		t.Fatal(err)
	}
	rd, recs := readAll(t, &buf)
	if rd.Version() != redisrdb.DefaultVersion || len(recs) != 0 {
		t.Fatalf("empty file: version %d, %d records", rd.Version(), len(recs))
	}
}

func TestReaderRefusesDamage(t *testing.T) {
	raw, err := os.ReadFile("testdata/redis84.rdb")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		edit func([]byte) []byte
	}{
		{"not an RDB file", func(b []byte) []byte { return append([]byte("HELLO0012"), b[9:]...) }},
		{"truncated", func(b []byte) []byte { return b[:len(b)/2] }},
		{"bad checksum", func(b []byte) []byte {
			b = slices.Clone(b)
			b[len(b)-1] ^= 0xff
			return b
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rd, err := redisrdb.NewReader(bytes.NewReader(tc.edit(raw)))
			for err == nil {
				_, err = rd.Next()
			}
			if errors.Is(err, io.EOF) {
				t.Fatal("a damaged file read cleanly")
			}
		})
	}
}

func TestWriterRefusesABadDumpPayload(t *testing.T) {
	payload := redisrdb.DumpPayload(0, []byte{0x05, 'h', 'e', 'l', 'l', 'o'}, 11)
	payload[2] ^= 0xff
	if err := redisrdb.NewWriter(io.Discard).WriteKey("k", payload, 0); err == nil {
		t.Fatal("a payload with a wrong checksum was written")
	}
}
