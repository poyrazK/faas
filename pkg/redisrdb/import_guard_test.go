package redisrdb_test

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/rediscli"
	"github.com/onebox-faas/faas/pkg/redisrdb"
)

// fakeServer answers RESP commands with reply(name, key) and records them.
type fakeServer struct {
	mu       sync.Mutex
	commands []string
}

func (f *fakeServer) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.commands...)
}

func startFake(t *testing.T, reply func(name, key string) string) (net.Conn, *fakeServer) {
	t.Helper()
	// A loopback socket, not net.Pipe: Import pipelines a batch before it
	// reads the replies, which an unbuffered pipe would deadlock.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	client, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	server, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeServer{}
	go func() {
		defer func() { _ = server.Close() }()
		r := rediscli.NewReader(server, 1<<20)
		for {
			cmd, err := r.Read()
			if err != nil {
				return
			}
			parts := cmd.Elements()
			name, key := strings.ToUpper(parts[0].Text()), ""
			if len(parts) > 1 {
				key = parts[1].Text()
			}
			f.mu.Lock()
			f.commands = append(f.commands, name+" "+key)
			f.mu.Unlock()
			if _, err := server.Write([]byte(reply(name, key))); err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() { _ = client.Close() })
	return client, f
}

func acceptAll(name, _ string) string {
	if name == "DBSIZE" {
		return ":0\r\n"
	}
	return "+OK\r\n"
}

// A damaged file is refused before anything reaches the cache, so
// --replace never empties a cache for a file that cannot load.
func TestImportRefusesADamagedFileBeforeWriting(t *testing.T) {
	raw, err := os.ReadFile("testdata/redis84.rdb")
	if err != nil {
		t.Fatal(err)
	}
	damaged := bytes.Clone(raw)
	damaged[len(damaged)-1] ^= 0xff
	conn, f := startFake(t, acceptAll)
	if _, err := redisrdb.Import(context.Background(), conn, bytes.NewReader(damaged), redisrdb.ImportReplace, time.Now, nil); err == nil {
		t.Fatal("a damaged file imported")
	}
	if got := f.seen(); len(got) != 0 {
		t.Fatalf("commands sent for a damaged file: %q", got)
	}
}

// A version the cache cannot read is refused by the probe, before FLUSHALL,
// also for a stream that cannot be read twice.
func TestImportProbesTheVersionBeforeFlushing(t *testing.T) {
	raw, err := os.ReadFile("testdata/redis84.rdb")
	if err != nil {
		t.Fatal(err)
	}
	conn, f := startFake(t, func(name, key string) string {
		if name == "RESTORE" && strings.HasPrefix(key, "gregale:import-probe:") {
			return "-ERR DUMP payload version or checksum are wrong\r\n"
		}
		return acceptAll(name, key)
	})
	stream := io.MultiReader(bytes.NewReader(raw)) // not an io.ReadSeeker
	_, err = redisrdb.Import(context.Background(), conn, stream, redisrdb.ImportReplace, time.Now, nil)
	if err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("Import = %v, want the version refused", err)
	}
	for _, cmd := range f.seen() {
		if strings.HasPrefix(cmd, "FLUSHALL") {
			t.Fatalf("FLUSHALL sent before the version was known to load: %q", f.seen())
		}
	}
}

// A key the cache refuses stops the import, and the count includes every
// key of the batch it did load, on both sides of the refused one.
func TestImportCountsTheKeysOfAFailedBatch(t *testing.T) {
	raw, err := os.ReadFile("testdata/redis84.rdb")
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := startFake(t, func(name, key string) string {
		if name == "RESTORE" && key == "str" {
			return "-OOM command not allowed when used memory > 'maxmemory'.\r\n"
		}
		return acceptAll(name, key)
	})
	stats, err := redisrdb.Import(context.Background(), conn, bytes.NewReader(raw), redisrdb.ImportIntoEmpty, func() time.Time { return time.Unix(0, 0) }, nil)
	if err == nil || !strings.Contains(err.Error(), `"str"`) {
		t.Fatalf("Import = %v, want key str refused", err)
	}
	if want := len(fixtureKeys) - 1; stats.Keys != want {
		t.Fatalf("loaded = %d, want %d (every key but the refused one)", stats.Keys, want)
	}
}
