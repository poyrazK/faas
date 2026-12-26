package sandboxtransfer

import (
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/wsync"
)

// TestLargeFilesSendOnlyWhatChanged: an edit in a large file costs the
// chunks around it, a limit counts what is sent, and a session that knows no
// chunks gets the file whole.
func TestLargeFilesSendOnlyWhatChanged(t *testing.T) {
	was := chunkRetryDelay
	chunkRetryDelay = func(int) time.Duration { return 0 }
	t.Cleanup(func() { chunkRetryDelay = was })
	f, run := setup(t)
	f.chunks, f.indexes = map[string]map[string][]byte{}, map[string]*wsync.ChunkIndex{}
	big := make([]byte, 4<<20)
	_, _ = rand.New(rand.NewSource(1)).Read(big)
	f.put("a", map[string]string{"app/big": string(big), "app/small": "s"})
	f.fork("a", "fork")
	f.guestPoint("fork", "a", false)
	copy(big[2<<20:], "an edit in the middle")
	f.put("fork", map[string]string{"app/big": string(big), "app/small": "edited"})

	if _, err := run("fork", "a", Options{MaxEntries: 100, MaxBytes: 10}); err == nil || !strings.Contains(err.Error(), "over the 10") || f.sent != 0 {
		t.Fatalf("over the limit: %v, %d chunks sent", err, f.sent)
	}
	f.dropPuts = 1
	res, err := run("fork", "a", Options{MaxEntries: 100, MaxBytes: 1 << 20}) // less than the file
	if res = applied(t, res, err); f.get("a", "app/big") != string(big) || f.get("a", "app/small") != "edited" {
		t.Fatalf("the files did not arrive: %+v", res)
	}
	if c := res.Chunks; c == nil || c.Transferred == 0 || c.Transferred > 3 || c.Reused < 10 || f.sent != c.Transferred {
		t.Fatalf("chunks = %+v, %d sent", res.Chunks, f.sent)
	}

	f.indexes = nil
	copy(big, "another")
	f.put("fork", map[string]string{"app/big": string(big)})
	res, err = run("fork", "a", Options{MaxEntries: 100, MaxBytes: 5 << 20})
	if res = applied(t, res, err); res.Chunks != nil || f.get("a", "app/big") != string(big) {
		t.Fatalf("whole: %+v", res)
	}
}

func TestEmptyDirectoriesTransfer(t *testing.T) {
	f, run := setup(t)
	mkdir := func(id, name string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(f.dirs[id], name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	exists := func(id, name string) bool {
		_, err := os.Stat(filepath.Join(f.dirs[id], name))
		return err == nil
	}
	f.put("a", map[string]string{"app/x": "x"})
	mkdir("a", "app/both")
	f.fork("a", "fork")
	f.guestPoint("fork", "a", false)
	mkdir("fork", "app/new/deep")
	mkdir("a", "app/own")
	if err := os.Remove(filepath.Join(f.dirs["fork"], "app/both")); err != nil {
		t.Fatal(err)
	}
	res, err := run("fork", "a", Options{})
	if res = applied(t, res, err); !exists("a", "app/new/deep") || exists("a", "app/both") || !exists("a", "app/own") || len(res.Changes) != 2 {
		t.Fatalf("directories: %+v", res)
	}
	res, err = run("fork", "a", Options{})
	if res = applied(t, res, err); len(res.Changes) != 0 {
		t.Fatalf("again: %+v", res)
	}
	// Into a directory that does not exist, and one taken with only.
	f.dirs["new"] = t.TempDir()
	res, err = run("fork", "new", Options{})
	if applied(t, res, err); !exists("new", "app/new/deep") {
		t.Fatalf("a new directory: %+v", res)
	}
}
