package main_test

import (
	"os"
	"path/filepath"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

func TestParseRedisTransferArgs(t *testing.T) {
	cache, _, output, _, _, _, err := main.ParseRedisTransferArgs([]string{"sessions", "--output", "s.rdb", "--app", "web"}, false)
	if err != nil || cache != "sessions" || output != "s.rdb" {
		t.Fatalf("export args = %q %q, %v", cache, output, err)
	}
	cache, file, _, merge, replace, yes, err := main.ParseRedisTransferArgs([]string{"sessions", "dump.rdb", "--replace", "--yes"}, true)
	if err != nil || cache != "sessions" || file != "dump.rdb" || merge || !replace || !yes {
		t.Fatalf("import args = %q %q merge=%v replace=%v yes=%v, %v", cache, file, merge, replace, yes, err)
	}
	for _, bad := range []struct {
		args      []string
		importing bool
	}{
		{[]string{}, false},
		{[]string{"a", "b"}, false},
		{[]string{"sessions"}, true},
		{[]string{"sessions", "dump.rdb", "--merge", "--replace"}, true},
	} {
		if _, _, _, _, _, _, err := main.ParseRedisTransferArgs(bad.args, bad.importing); err == nil {
			t.Errorf("args %q (import=%v) accepted", bad.args, bad.importing)
		}
	}
}

// A file that is not an RDB dump is refused before any session VM starts.
func TestRedisImportRefusesAFileThatIsNotAnRDB(t *testing.T) {
	dir := t.TempDir()
	notRDB := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(notRDB, []byte("hello, this is text"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := main.RedisImportSource(notRDB); err == nil {
		t.Fatal("a text file was accepted as a dump")
	}
	rdb := filepath.Join(dir, "dump.rdb")
	if err := os.WriteFile(rdb, []byte("REDIS0011\xff\x00\x00\x00\x00\x00\x00\x00\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, closeIn, err := main.RedisImportSource(rdb)
	if err != nil {
		t.Fatalf("an RDB file was refused: %v", err)
	}
	closeIn()
}

// An export writes to a temporary file and renames it over the target only
// on success; a failed export leaves neither a partial dump nor the
// temporary file.
func TestRedisExportTargetRenamesOnlyOnSuccess(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.rdb")
	w, commit, err := main.RedisExportTarget(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("partial")); err != nil {
		t.Fatal(err)
	}
	if err := commit(false); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("a failed export left %d files", len(entries))
	}
	w, commit, err = main.RedisExportTarget(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("REDIS0011")); err != nil {
		t.Fatal(err)
	}
	if err := commit(true); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "REDIS0011" {
		t.Fatalf("exported file = %q, %v", got, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("export left %d files, want only the dump", len(entries))
	}
}

// --replace from standard input cannot ask for the typed confirmation, which
// would read the dump; it needs --yes and is refused up front without it.
func TestRedisImportReplaceFromStdinNeedsYes(t *testing.T) {
	if code := main.RedisImportPreflight([]string{"sessions", "-", "--replace"}); code == 0 {
		t.Fatal("--replace from standard input without --yes passed the preflight")
	}
	if code := main.RedisImportPreflight([]string{"sessions", "-", "--replace", "--yes"}); code != 0 {
		t.Fatalf("--replace --yes from standard input refused: %d", code)
	}
	if code := main.RedisImportPreflight([]string{"sessions", "-", "--merge"}); code != 0 {
		t.Fatalf("--merge from standard input refused: %d", code)
	}
}

// A damaged dump file is refused before any session VM starts, so an
// import never empties a cache for a file that cannot load.
func TestRedisImportRefusesADamagedFileUpFront(t *testing.T) {
	raw, err := os.ReadFile("../../pkg/redisrdb/testdata/redis84.rdb")
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 0xff
	path := filepath.Join(t.TempDir(), "damaged.rdb")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := main.RedisImportSource(path); err == nil {
		t.Fatal("a damaged dump was accepted")
	}
}
