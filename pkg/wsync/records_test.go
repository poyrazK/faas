package wsync

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRecordFilesRoundTrip(t *testing.T) {
	good := Entry{Path: "a", Type: TypeFile, Mode: 0o644, Size: 1, Hash: hashBytes([]byte("a"))}
	data, err := EncodeRecords([]Record{{ID: "1", SandboxID: "s", At: 5, Entries: []Entry{good, {Path: "../x", Type: TypeFile, Hash: good.Hash}, {Path: ".git/hooks/x", Type: TypeFile, Hash: good.Hash}}}, {SandboxID: "no id"}})
	if err != nil {
		t.Fatal(err)
	}
	most := RecordLimits{Entries: 10, Bytes: 1 << 20}
	got := DecodeRecords(data, most, nil)
	if len(got) != 1 || got[0].SandboxID != "s" || got[0].At != 5 || !reflect.DeepEqual(got[0].Entries, []Entry{good}) {
		t.Fatalf("records = %+v", got)
	}
	if DecodeRecords(data, RecordLimits{Entries: 10, Bytes: 10}, nil) != nil || DecodeRecords(data, RecordLimits{Entries: 2, Bytes: 1 << 20}, nil) != nil || DecodeRecords([]byte("junk"), most, nil) != nil {
		t.Fatal("a cut or damaged file held records")
	}

	if got = DecodeRecords(data, most, func(r Record) bool { return r.SandboxID != "s" }); len(got) != 1 || got[0].ID != "1" || got[0].Entries != nil {
		t.Fatalf("a record that was not picked = %+v", got)
	}

	var texts Texts
	texts.Add(hashBytes([]byte("text")), []byte("text"))
	texts.Add(hashBytes([]byte{0xff}), []byte{0xff})
	texts.Add("forged", []byte("lie"))
	big := []byte(strings.Repeat("x", MergeMaxBytes+1))
	texts.Add(hashBytes(big), big)
	if data, err = EncodeTexts(texts.Map()); err != nil {
		t.Fatal(err)
	}
	if got := DecodeTexts(data); len(got) != 1 || string(got[hashBytes([]byte("text"))]) != "text" {
		t.Fatalf("texts = %v", got)
	}
	if !IsSyncState(ForkRecordDir) || !IsSyncState(PairRecordDir("a", "peer", "b")) || PairRecordDir("a", "peer", "b") == PairRecordDir("b", "peer", "a") {
		t.Fatal("a record's directory is not sync state of its own")
	}
}

// TestUntouchedSince: a file written, renamed or in a directory renamed
// after the time is not vouched for, whatever its modification time says.
func TestUntouchedSince(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("no change times here")
	}
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"same", "sub/same", "edited", "old", "olddir/deep/f"} {
		write(name, name)
	}
	time.Sleep(30 * time.Millisecond)
	since := time.Now()
	time.Sleep(30 * time.Millisecond)
	write("edited", "edited again")
	write("sub/new", "new") // sub gained an entry; it was not renamed
	past := since.Add(-time.Hour)
	for _, err := range []error{
		os.Chtimes(filepath.Join(dir, "edited"), past, past),
		os.Rename(filepath.Join(dir, "old"), filepath.Join(dir, "new")),
		os.Rename(filepath.Join(dir, "olddir"), filepath.Join(dir, "newdir")),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	res, err := Scan(t.Context(), root, ".", ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	same, touched := UntouchedSince(root, res.Entries, since)
	var kept []string
	for _, e := range same {
		kept = append(kept, e.Path)
	}
	if !reflect.DeepEqual(kept, []string{"same", "sub/same"}) || !reflect.DeepEqual(touched, []string{"edited", "new", "newdir/deep/f", "sub/new"}) {
		t.Fatalf("same %v, touched %v", kept, touched)
	}
}

// TestDecodeRecordsHoldsNoLargeValue: a sandbox can write any file; one value
// of it is not read into memory whole.
func TestDecodeRecordsHoldsNoLargeValue(t *testing.T) {
	for _, field := range []string{"id", "other"} {
		data, err := encodeRecordFile(map[string]any{"records": []any{map[string]any{field: strings.Repeat("x", 4*recordValueBytes)}}, "version": 1})
		if err != nil {
			t.Fatal(err)
		}
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		in := &valueLimit{r: gz}
		in.dec = json.NewDecoder(in)
		d := &recordDecoder{dec: in.dec, limits: RecordLimits{Entries: 1}}
		err = d.object(func(string) error { return d.array(d.record) })
		if !errors.Is(err, errDamagedRecord) || in.n > 3*recordValueBytes {
			t.Fatalf("%s: read %d bytes, %v", field, in.n, err)
		}
	}
}

// TestTextsSurviveEscapes: what Texts takes is read back, whatever JSON makes
// of it.
func TestTextsSurviveEscapes(t *testing.T) {
	for _, line := range []string{"<li><b>&amp;</b></li>\n", "\x01\x1b\n", "\"\\\t\n", "\u2028\u2029\n", "\u007f\n"} {
		var texts Texts
		for i := range 60 {
			data := []byte(strings.Repeat(line, 200_000/len(line)) + strconv.Itoa(i))
			texts.Add(hashBytes(data), data)
		}
		data, err := EncodeTexts(texts.Map())
		if err != nil {
			t.Fatal(err)
		}
		if got := DecodeTexts(data); len(texts.Map()) == 0 || len(got) != len(texts.Map()) {
			t.Errorf("%q: %d of %d texts came back", line, len(got), len(texts.Map()))
		}
	}
}

func TestSecretFile(t *testing.T) {
	for p, want := range map[string]bool{".env": true, "app/.env.local": true, "deploy/prod.ENV": true, "keys/server.pem": true, ".ssh/id_ed25519": true, ".npmrc": true,
		"env.go": false, "src/secret_test.go": false, "app/key.go": false, "README.md": false} {
		if SecretFile(p) != want {
			t.Errorf("SecretFile(%q) = %v", p, !want)
		}
	}
}

func TestKeepForkPoints(t *testing.T) {
	var ids []string
	for _, r := range KeepForkPoints([]Record{{ID: "1", SandboxID: "a"}, {ID: "2", SandboxID: "a"}, {ID: "3", SandboxID: "a"}, {ID: "4", SandboxID: "a"}, {ID: "5", SandboxID: "b"}}) {
		ids = append(ids, r.ID)
	}
	if !reflect.DeepEqual(ids, []string{"1", "2", "3", "5"}) {
		t.Fatalf("kept %v, want the session's own origin too", ids)
	}
}
