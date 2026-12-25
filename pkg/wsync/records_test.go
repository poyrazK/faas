package wsync

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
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
	got := DecodeRecords(data, 1<<20)
	if len(got) != 1 || got[0].SandboxID != "s" || got[0].At != 5 || !reflect.DeepEqual(got[0].Entries, []Entry{good}) {
		t.Fatalf("records = %+v", got)
	}
	if DecodeRecords(data, 10) != nil || DecodeRecords([]byte("junk"), 1<<20) != nil {
		t.Fatal("a cut or damaged file held records")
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
	if !reflect.DeepEqual(kept, []string{"same", "sub/same"}) || !reflect.DeepEqual(touched, []string{"edited", "new", "newdir/deep/f"}) {
		t.Fatalf("same %v, touched %v", kept, touched)
	}
}
