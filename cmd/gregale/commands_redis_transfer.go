package main

// `gregale redis export` and `import` (ADR-20261116192126 amendment 8): an
// RDB file of a cache, read and written through the same session tunnel as
// `redis connect`. Export walks the keys with SCAN, DUMP and PTTL; import
// replays the file with RESTORE (pkg/redisrdb). Neither needs SYNC, which the
// cache proxy refuses to customer sessions.

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/redisrdb"
)

const (
	redisExportUsage = "usage: gregale redis export NAME [--output FILE] [--app APP] [--environment ENV] [--wait-timeout D]"
	redisImportUsage = "usage: gregale redis import NAME FILE|- [--merge | --replace [--yes]] [--app APP] [--environment ENV] [--wait-timeout D]"
)

// redisTunnel is a local listener relayed to a cache through a session task.
type redisTunnel struct {
	ln      net.Listener
	created api.RedisSessionResponse
	session *appTaskStreamSession
	forward func(context.Context) error
	close   func()
	failure string // what failed, for printErr, when err != nil
}

// openRedisTunnel opens a session of cache and a local listener relayed to
// it. A failed attach ends the session task.
func openRedisTunnel(ctx context.Context, client *api.Client, cache string, req api.CreateRedisSessionRequest, address string, port int, wait time.Duration) (redisTunnel, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort(address, strconv.Itoa(port)))
	if err != nil {
		return redisTunnel{failure: "Could not listen locally"}, err
	}
	created, err := client.CreateRedisSession(ctx, cache, req)
	if err != nil {
		_ = ln.Close()
		return redisTunnel{failure: "Could not open a Redis session"}, err
	}
	PrintProgress(osStderr, "Connecting to %s through %s%s", created.Cache, created.App, redisSessionLabel(created))
	session, closeSession, err := attachAppTaskStreamSession(ctx, client, created.App, created.Task, wait, func() {
		cancelRedisSession(ctx, client, created)
	})
	if err != nil {
		_ = ln.Close()
		return redisTunnel{failure: "Could not start the tunnel"}, err
	}
	return redisTunnel{
		ln: ln, created: created, session: session,
		forward: func(forwardCtx context.Context) error {
			return forwardAppTaskSession(forwardCtx, ln, session, session.stdout, closeSession)
		},
		close: func() {
			_ = ln.Close()
			closeSession()
		},
	}, nil
}

// withRedisConn runs fn over a connection through the tunnel, then closes
// the tunnel. Cancelling ctx (Ctrl-C) ends the session, which fails fn.
func withRedisConn(ctx context.Context, tunnel redisTunnel, fn func(net.Conn) error) error {
	forwardCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); _ = tunnel.forward(forwardCtx) }()
	defer func() {
		cancel()
		_ = tunnel.session.CloseStdin()
		<-done
	}()
	host, port := tunnelEndpoint(tunnel.ln.Addr())
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	defer func() { _ = conn.Close() }()
	return fn(conn)
}

type redisTransferArgs struct {
	cache, app, environment, output, file string
	merge, replace, yes                   bool
	waitTimeout                           time.Duration
}

func parseRedisTransferArgs(name string, args []string, importing bool) (redisTransferArgs, error) {
	out := redisTransferArgs{}
	fs := newFlagSet("redis-"+name, flag.ContinueOnError)
	fs.StringVar(&out.app, "app", "", "bound app that carries the session")
	fs.StringVar(&out.environment, "environment", "", "environment whose binding to use (default production)")
	fs.DurationVar(&out.waitTimeout, "wait-timeout", appExecInteractiveStartupWait, "maximum time to wait for the session VM to start")
	usage, want, bools := redisExportUsage, 1, []string{}
	if importing {
		fs.BoolVar(&out.merge, "merge", false, "keep the cache's keys and overwrite those in the file")
		fs.BoolVar(&out.replace, "replace", false, "empty the cache first")
		fs.BoolVar(&out.yes, "yes", false, "skip the typed confirmation of --replace")
		usage, want, bools = redisImportUsage, 2, []string{"merge", "replace", "yes"}
	} else {
		fs.StringVar(&out.output, "output", "", "file to write (default standard output)")
	}
	flags, positionals := splitArgsForFlags(args, bools...)
	if err := fs.Parse(flags); err != nil {
		return out, err
	}
	if len(positionals) != want || strings.TrimSpace(positionals[0]) == "" || out.merge && out.replace {
		return out, errors.New(usage)
	}
	out.cache = positionals[0]
	if importing {
		out.file = positionals[1]
	}
	return out, nil
}

func cmdRedisExport(args []string) int {
	parsed, err := parseRedisTransferArgs("export", args, false)
	if err != nil {
		PrintUsage(osStderr, redisExportUsage, "redis")
		return 1
	}
	if parsed.output == "" && stdoutIsTTY() {
		return printErr("Refusing to write a binary dump to the terminal", errors.New("pass --output FILE or redirect standard output"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	out, commit, err := redisExportTarget(parsed.output)
	if err != nil {
		return printErr("Could not create the dump file", err)
	}
	defer commit(false)
	req := api.CreateRedisSessionRequest{App: parsed.app, Environment: parsed.environment, ReadOnly: true}
	tunnel, err := openRedisTunnel(ctx, client, parsed.cache, req, "127.0.0.1", 0, parsed.waitTimeout)
	if err != nil && apiErrorCodeIs(err, "redis_read_only_unavailable") {
		// Read-only sessions are not switched on yet; a deploy:write key
		// still exports through a full session. Export sends reads only.
		req.ReadOnly = false
		tunnel, err = openRedisTunnel(ctx, client, parsed.cache, req, "127.0.0.1", 0, parsed.waitTimeout)
	}
	if err != nil {
		return printErr(tunnel.failure, redisCacheNotFound(parsed.cache, err))
	}
	defer tunnel.close()
	var stats redisrdb.ExportStats
	progress := redisTransferProgress("Exported %d keys")
	err = withRedisConn(ctx, tunnel, func(conn net.Conn) error {
		stats, err = redisrdb.Export(ctx, bufferedConn(conn), out, time.Now, func(s redisrdb.ExportStats) { progress(s.Keys) })
		return err
	})
	if err != nil {
		return printErr("Export failed", redisExportFailure(parsed.output, err))
	}
	if err := commit(true); err != nil {
		return printErr("Could not write the dump file", redisExportFailure(parsed.output, err))
	}
	if jsonOutput {
		return jsonOut(writeJSONTo(redisExportJSONTarget(parsed.output), map[string]any{"cache": tunnel.created.Cache, "keys": stats.Keys, "bytes": stats.Bytes, "file": parsed.output}))
	}
	PrintOK(osStderr, "Exported %d keys of %s (%s)%s", stats.Keys, tunnel.created.Cache, formatIECBytes(stats.Bytes), redisExportDest(parsed.output))
	_, _ = fmt.Fprintln(osStderr, "Keys written while the export ran may be missing or newer; stop writers for an exact copy.")
	return 0
}

// redisExportJSONTarget is where export's --json result goes: standard
// output, unless the dump itself is written there.
func redisExportJSONTarget(output string) io.Writer {
	if output == "" {
		return osStderr
	}
	return osStdout
}

// redisExportFailure notes, for a dump written to standard output, that what
// was already written there is partial: unlike --output, a redirect cannot be
// taken back.
func redisExportFailure(output string, err error) error {
	if output != "" {
		return err
	}
	return fmt.Errorf("%w; standard output holds a partial dump, delete it", err)
}

func redisExportDest(path string) string {
	if path == "" {
		return ""
	}
	return " to " + path
}

// redisExportTarget is where the dump goes: standard output, or a temporary
// file beside path renamed over it only once the export succeeds, so a
// failed export never leaves a partial dump under the name.
func redisExportTarget(path string) (io.Writer, func(ok bool) error, error) {
	if path == "" {
		w := bufio.NewWriterSize(osStdout, 1<<16)
		return w, func(ok bool) error {
			if ok {
				return w.Flush()
			}
			return nil
		}, nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return nil, nil, err
	}
	w := bufio.NewWriterSize(tmp, 1<<16)
	done := false
	return w, func(ok bool) error {
		if done {
			return nil
		}
		done = true
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
			return nil
		}
		err := w.Flush()
		if err == nil {
			err = tmp.Sync()
		}
		if closeErr := tmp.Close(); err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(tmp.Name(), path)
		}
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
		return err
	}, nil
}

func cmdRedisImport(args []string) int {
	parsed, err := parseRedisTransferArgs("import", args, true)
	if err != nil {
		PrintUsage(osStderr, redisImportUsage, "redis")
		return 1
	}
	if code := redisImportPreflight(parsed); code != 0 {
		return code
	}
	in, closeIn, err := redisImportSource(parsed.file, osStdin, parsed.replace)
	if err != nil {
		return printErr("Could not read the dump", err)
	}
	defer closeIn()
	if parsed.replace && !parsed.yes {
		_, _ = fmt.Fprintf(osStderr, "Empty Redis cache %q and load %s into it?\n", parsed.cache, parsed.file)
		if !requireTyped(parsed.cache) {
			return 130
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	tunnel, err := openRedisTunnel(ctx, client, parsed.cache, api.CreateRedisSessionRequest{
		App: parsed.app, Environment: parsed.environment,
	}, "127.0.0.1", 0, parsed.waitTimeout)
	if err != nil {
		return printErr(tunnel.failure, redisCacheNotFound(parsed.cache, err))
	}
	defer tunnel.close()
	var stats redisrdb.ImportStats
	progress := redisTransferProgress("Imported %d keys")
	err = withRedisConn(ctx, tunnel, func(conn net.Conn) error {
		stats, err = redisrdb.Import(ctx, bufferedConn(conn), in, redisImportMode(parsed), time.Now, func(s redisrdb.ImportStats) { progress(s.Keys) })
		return err
	})
	return reportRedisImport(tunnel.created.Cache, stats, err)
}

// redisImportPreflight refuses what cannot be confirmed before anything
// starts. --replace from standard input needs --yes: the typed confirmation
// would read the dump.
func redisImportPreflight(parsed redisTransferArgs) int {
	if !parsed.replace {
		return 0
	}
	if code := requireAutomationConfirmation(parsed.yes, "--yes"); code != 0 {
		return code
	}
	if !parsed.yes && jsonOutput {
		return printErr("Confirmation required", errors.New("redis import --replace requires --yes in JSON mode"))
	}
	if !parsed.yes && parsed.file == "-" {
		return printErr("Confirmation required", errors.New("redis import - --replace reads the dump from standard input, so it cannot ask; pass --yes"))
	}
	return 0
}

func redisImportMode(parsed redisTransferArgs) redisrdb.ImportMode {
	switch {
	case parsed.merge:
		return redisrdb.ImportMerge
	case parsed.replace:
		return redisrdb.ImportReplace
	}
	return redisrdb.ImportIntoEmpty
}

func reportRedisImport(cache string, stats redisrdb.ImportStats, err error) int {
	switch {
	case errors.Is(err, redisrdb.ErrNotEmpty):
		return printErr("Import refused", fmt.Errorf("%w; add --merge to overwrite matching keys, or --replace to empty the cache first", err))
	case err != nil && stats.Keys == 0:
		return printErr("Import failed", err)
	case err != nil:
		return printErr(fmt.Sprintf("Import stopped; %d keys were loaded", stats.Keys), err)
	}
	return printRedisImport(cache, stats)
}

func printRedisImport(cache string, stats redisrdb.ImportStats) int {
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"cache": cache, "keys": stats.Keys, "expired": stats.Expired, "functions_skipped": stats.Functions, "rdb_version": stats.Version}))
	}
	PrintOK(osStdout, "Imported %d keys into %s", stats.Keys, cache)
	if stats.Expired > 0 {
		_, _ = fmt.Fprintf(osStdout, "Skipped %d keys whose expiry had passed.\n", stats.Expired)
	}
	if stats.Functions > 0 {
		PrintWarn(osStderr, "the dump holds %d function libraries; they were not loaded", stats.Functions)
	}
	return 0
}

// redisImportSource opens the dump (- is standard input) before a session VM
// is started for it. A regular file is read whole first (redisrdb.Validate),
// so a damaged one, or one holding what a cache cannot load, is refused
// before anything starts; it is returned seekable, and Import checks it again
// before it writes. Standard input can be read only once. With spool
// (--replace, which empties the cache before loading) it is copied to a
// temporary file and checked whole like a file, so a damaged stream never
// empties the cache; otherwise it is checked for an RDB header here and the
// rest as it loads.
func redisImportSource(path string, stdin io.Reader, spool bool) (io.Reader, func(), error) {
	if path == "-" && spool {
		return spoolRedisImport(stdin)
	}
	if path == "-" {
		r := bufio.NewReaderSize(stdin, 1<<16)
		head, err := r.Peek(9)
		if err != nil || !isRDBHeader(head) {
			return nil, nil, errors.New("standard input is not an RDB file")
		}
		return r, func() {}, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	closeIn := func() { _ = f.Close() }
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		closeIn()
		return nil, nil, fmt.Errorf("%s is not a regular file; pipe it with - instead", path)
	}
	return validatedRedisImportFile(f, path, closeIn)
}

// spoolRedisImport copies standard input to a temporary file, removed when
// the import closes it, and checks it whole.
func spoolRedisImport(stdin io.Reader) (io.Reader, func(), error) {
	tmp, err := os.CreateTemp("", "gregale-redis-import-*.rdb")
	if err != nil {
		return nil, nil, fmt.Errorf("spool standard input: %w", err)
	}
	closeIn := func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}
	if _, err := io.Copy(tmp, stdin); err != nil {
		closeIn()
		return nil, nil, fmt.Errorf("spool standard input: %w", err)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		closeIn()
		return nil, nil, err
	}
	return validatedRedisImportFile(tmp, "standard input", closeIn)
}

// validatedRedisImportFile checks f's header and whole content and returns it
// rewound.
func validatedRedisImportFile(f *os.File, path string, closeIn func()) (io.Reader, func(), error) {
	head := make([]byte, 9)
	if _, err := io.ReadFull(f, head); err != nil || !isRDBHeader(head) {
		closeIn()
		return nil, nil, fmt.Errorf("%s is not an RDB file", path)
	}
	if _, err := f.Seek(0, io.SeekStart); err == nil {
		_, err = redisrdb.Validate(bufio.NewReaderSize(f, 1<<16))
		if err != nil {
			closeIn()
			return nil, nil, fmt.Errorf("%s cannot be loaded: %w", path, err)
		}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		closeIn()
		return nil, nil, err
	}
	return f, closeIn, nil
}

func isRDBHeader(head []byte) bool {
	return strings.HasPrefix(string(head), "REDIS") || strings.HasPrefix(string(head), "VALKEY")
}

// redisTransferProgress prints a progress line at most every two seconds.
func redisTransferProgress(format string) func(int) {
	last := time.Now()
	return func(keys int) {
		if jsonOutput || time.Since(last) < 2*time.Second {
			return
		}
		last = time.Now()
		PrintProgress(osStderr, format, keys)
	}
}

// bufferedConn buffers reads; writes go straight to the connection.
func bufferedConn(conn net.Conn) io.ReadWriter {
	return struct {
		io.Reader
		io.Writer
	}{bufio.NewReaderSize(conn, 1<<16), conn}
}
