package redisrdb_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/rediscli"
	"github.com/onebox-faas/faas/pkg/redisrdb"
)

// TestTransferAgainstAServer runs import and export against a real Redis or
// Valkey at REDISRDB_LIVE_ADDR (host:port; its data is flushed): the
// fixture imports, a non-empty cache is refused, and an export imports back
// to the same keys.
func TestTransferAgainstAServer(t *testing.T) {
	addr := os.Getenv("REDISRDB_LIVE_ADDR")
	if addr == "" {
		t.Skip("set REDISRDB_LIVE_ADDR to a disposable Redis or Valkey")
	}
	ctx := context.Background()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	dbsize := func() int64 {
		t.Helper()
		if _, err := conn.Write(rediscli.Request([]string{"DBSIZE"})); err != nil {
			t.Fatal(err)
		}
		reply, err := rediscli.NewReader(conn, 1<<10).Read()
		if err != nil {
			t.Fatal(err)
		}
		n, err := reply.Int()
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	fixture, err := os.ReadFile("testdata/redis84.rdb")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := redisrdb.Import(ctx, conn, bytes.NewReader(fixture), redisrdb.ImportReplace, time.Now, nil); err != nil {
		t.Fatalf("import the fixture: %v", err)
	}
	loaded := dbsize()
	if loaded == 0 {
		t.Fatal("nothing loaded")
	}
	if _, err := redisrdb.Import(ctx, conn, bytes.NewReader(fixture), redisrdb.ImportIntoEmpty, time.Now, nil); !errors.Is(err, redisrdb.ErrNotEmpty) {
		t.Fatalf("import into a non-empty cache = %v, want ErrNotEmpty", err)
	}
	if _, err := redisrdb.Import(ctx, conn, bytes.NewReader(fixture), redisrdb.ImportMerge, time.Now, nil); err != nil {
		t.Fatalf("merge import: %v", err)
	}
	var exported bytes.Buffer
	stats, err := redisrdb.Export(ctx, conn, &exported, time.Now, nil)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if int64(stats.Keys) != loaded {
		t.Fatalf("exported %d keys, the server holds %d", stats.Keys, loaded)
	}
	got, err := redisrdb.Import(ctx, conn, bytes.NewReader(exported.Bytes()), redisrdb.ImportReplace, time.Now, nil)
	if err != nil || int64(got.Keys) != loaded || dbsize() != loaded {
		t.Fatalf("re-import of the export: %+v, %v; want %d keys", got, err, loaded)
	}
	// REDISRDB_LIVE_EXPORT keeps the export, to load it with redis-server.
	if path := os.Getenv("REDISRDB_LIVE_EXPORT"); path != "" {
		if err := os.WriteFile(path, exported.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
