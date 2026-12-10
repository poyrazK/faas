package redisrdb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/rediscli"
)

const (
	// maxReply bounds one reply: a DUMP of the largest value a 512 MB
	// cache can hold.
	maxReply = 600 << 20
	// scanCount is SCAN's COUNT hint; each batch's DUMPs are pipelined.
	scanCount = 500
	// restoreBatchKeys and restoreBatchBytes bound one pipelined RESTORE batch.
	restoreBatchKeys  = 256
	restoreBatchBytes = 16 << 20
)

// ExportStats is what an export wrote.
type ExportStats struct {
	Keys  int
	Bytes int64
}

// countingWriter counts bytes written.
type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// Export writes the keys of the database conn is connected to as an RDB file
// to out: SCAN, then DUMP and PTTL for each key. A key changed during the
// export is copied as one DUMP saw it; the file as a whole is no
// point-in-time copy. progress, if set, is called after each batch.
func Export(ctx context.Context, conn io.ReadWriter, out io.Writer, now func() time.Time, progress func(ExportStats)) (ExportStats, error) {
	replies := rediscli.NewReader(conn, maxReply)
	counted := &countingWriter{w: out}
	w := NewWriter(counted)
	seen := map[string]struct{}{}
	cursor := "0"
	for {
		if err := ctx.Err(); err != nil {
			return ExportStats{}, err
		}
		next, keys, err := scan(conn, replies, cursor)
		if err != nil {
			return ExportStats{}, err
		}
		batch := keys[:0]
		for _, key := range keys {
			if _, dup := seen[key]; !dup { // SCAN may return a key twice
				seen[key] = struct{}{}
				batch = append(batch, key)
			}
		}
		if err := exportBatch(conn, replies, w, batch, now); err != nil {
			return ExportStats{}, err
		}
		if progress != nil {
			progress(ExportStats{Keys: w.Keys(), Bytes: counted.n})
		}
		if cursor = next; cursor == "0" {
			break
		}
	}
	if err := w.Close(); err != nil {
		return ExportStats{}, err
	}
	return ExportStats{Keys: w.Keys(), Bytes: counted.n}, nil
}

func scan(conn io.Writer, replies *rediscli.Reader, cursor string) (string, []string, error) {
	if _, err := conn.Write(rediscli.Request([]string{"SCAN", cursor, "COUNT", strconv.Itoa(scanCount)})); err != nil {
		return "", nil, err
	}
	reply, err := replies.Read()
	if err != nil {
		return "", nil, err
	}
	if reply.IsError() {
		return "", nil, fmt.Errorf("SCAN: %s", reply.Text())
	}
	parts := reply.Elements()
	if len(parts) != 2 {
		return "", nil, errors.New("SCAN: unexpected reply")
	}
	var keys []string
	for _, key := range parts[1].Elements() {
		keys = append(keys, key.Text())
	}
	return parts[0].Text(), keys, nil
}

func exportBatch(conn io.Writer, replies *rediscli.Reader, w *Writer, keys []string, now func() time.Time) error {
	if len(keys) == 0 {
		return nil
	}
	var req []byte
	for _, key := range keys {
		req = append(req, rediscli.RequestBytes([]byte("DUMP"), []byte(key))...)
		req = append(req, rediscli.RequestBytes([]byte("PTTL"), []byte(key))...)
	}
	if _, err := conn.Write(req); err != nil {
		return err
	}
	at := now().UnixMilli()
	for _, key := range keys {
		dump, err := replies.Read()
		if err != nil {
			return err
		}
		pttl, err := replies.Read()
		if err != nil {
			return err
		}
		if dump.IsError() {
			return fmt.Errorf("DUMP %q: %s", key, dump.Text())
		}
		ttl, err := pttl.Int()
		if err != nil {
			return fmt.Errorf("PTTL %q: %w", key, err)
		}
		if dump.IsNil() || ttl == -2 { // deleted or expired since SCAN
			continue
		}
		expireAt := int64(0)
		if ttl >= 0 {
			expireAt = at + max(ttl, 1)
		}
		if err := w.WriteKey(key, []byte(dump.Text()), expireAt); err != nil {
			return err
		}
	}
	return nil
}

// ImportMode says what an import does with keys already in the cache.
type ImportMode int

const (
	// ImportIntoEmpty refuses a cache that holds keys.
	ImportIntoEmpty ImportMode = iota
	// ImportReplace empties the cache first.
	ImportReplace
	// ImportMerge keeps the cache's keys and overwrites those the file has.
	ImportMerge
)

// ErrNotEmpty refuses an ImportIntoEmpty into a cache with keys.
var ErrNotEmpty = errors.New("the cache is not empty")

// ImportStats is what an import loaded.
type ImportStats struct {
	Keys      int
	Expired   int // keys whose expiry passed before the import, skipped
	Functions int // function libraries in the file, not loaded
	Version   uint16
}

// Validate reads a whole RDB file: its header, every record and its
// checksum. It returns the file's version.
func Validate(in io.Reader) (uint16, error) {
	rd, err := NewReader(in)
	if err != nil {
		return 0, err
	}
	for {
		_, err := rd.Next()
		if errors.Is(err, io.EOF) {
			return rd.Version(), nil
		}
		if err != nil {
			return 0, err
		}
	}
}

// Import loads an RDB file into the database conn is connected to with
// RESTORE. It stops at the first key the cache refuses.
//
// Nothing is written until the file is known to load: the cache must read
// the file's RDB version (a probe RESTORE that creates no key), and a file
// that can be read twice (an io.ReadSeeker) is read whole first, so a
// damaged one or one holding a type the cache cannot load fails before
// --replace empties the cache. A stream is checked as it loads.
func Import(ctx context.Context, conn io.ReadWriter, in io.Reader, mode ImportMode, now func() time.Time, progress func(ImportStats)) (ImportStats, error) {
	if seeker, ok := in.(io.ReadSeeker); ok {
		if _, err := Validate(in); err != nil {
			return ImportStats{}, err
		}
		if _, err := seeker.Seek(0, io.SeekStart); err != nil {
			return ImportStats{}, err
		}
	}
	rd, err := NewReader(in)
	if err != nil {
		return ImportStats{}, err
	}
	replies := rediscli.NewReader(conn, maxReply)
	if err := probeVersion(conn, replies, rd.Version()); err != nil {
		return ImportStats{}, err
	}
	if err := prepareImport(conn, replies, mode); err != nil {
		return ImportStats{}, err
	}
	stats := ImportStats{Version: rd.Version()}
	var batch []Record
	size := 0
	flush := func() error {
		loaded, err := restoreBatch(conn, replies, batch, mode, rd.Version())
		stats.Keys += loaded
		if err != nil {
			return err
		}
		batch, size = batch[:0], 0
		if progress != nil {
			progress(stats)
		}
		return nil
	}
	for {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		rec, err := rd.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return stats, err
		}
		if rec.ExpireAtMS > 0 && rec.ExpireAtMS <= now().UnixMilli() {
			stats.Expired++
			continue
		}
		batch = append(batch, rec)
		size += len(rec.Key) + len(rec.Payload)
		if len(batch) >= restoreBatchKeys || size >= restoreBatchBytes {
			if err := flush(); err != nil {
				return stats, err
			}
		}
	}
	if err := flush(); err != nil {
		return stats, err
	}
	stats.Functions = rd.Functions
	return stats, nil
}

func prepareImport(conn io.Writer, replies *rediscli.Reader, mode ImportMode) error {
	switch mode {
	case ImportReplace:
		return command(conn, replies, "FLUSHALL", "SYNC")
	case ImportIntoEmpty:
		if _, err := conn.Write(rediscli.Request([]string{"DBSIZE"})); err != nil {
			return err
		}
		reply, err := replies.Read()
		if err != nil {
			return err
		}
		n, err := reply.Int()
		if err != nil {
			return fmt.Errorf("DBSIZE: %w", err)
		}
		if n > 0 {
			return fmt.Errorf("%w: it holds %d keys", ErrNotEmpty, n)
		}
	}
	return nil
}

func command(conn io.Writer, replies *rediscli.Reader, args ...string) error {
	if _, err := conn.Write(rediscli.Request(args)); err != nil {
		return err
	}
	reply, err := replies.Read()
	if err != nil {
		return err
	}
	if reply.IsError() {
		return fmt.Errorf("%s: %s", args[0], reply.Text())
	}
	return nil
}

// probeVersion asks the cache whether it reads RDB version: RESTORE checks
// a payload's version before anything else, and an expiry in 1970 makes a
// payload it accepts create no key.
func probeVersion(conn io.Writer, replies *rediscli.Reader, version uint16) error {
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	key := "gregale:import-probe:" + hex.EncodeToString(suffix[:])
	payload := DumpPayload(typeString, []byte{0x01, 'x'}, version)
	if _, err := conn.Write(rediscli.RequestBytes([]byte("RESTORE"), []byte(key), []byte("1"), payload, []byte("ABSTTL"))); err != nil {
		return err
	}
	reply, err := replies.Read()
	if err != nil {
		return err
	}
	if reply.IsError() {
		return fmt.Errorf("the cache cannot load this file, nothing was changed: RDB version %d (written by a newer Redis or Valkey?): %s", version, reply.Text())
	}
	return nil
}

// restoreBatch pipelines one RESTORE per record and returns how many the
// cache accepted: with the error of the first it refused, every other key of
// the batch is still loaded.
func restoreBatch(conn io.Writer, replies *rediscli.Reader, batch []Record, mode ImportMode, version uint16) (int, error) {
	if len(batch) == 0 {
		return 0, nil
	}
	var req []byte
	for _, rec := range batch {
		args := [][]byte{[]byte("RESTORE"), []byte(rec.Key), []byte(strconv.FormatInt(rec.ExpireAtMS, 10)), rec.Payload}
		if mode == ImportMerge {
			args = append(args, []byte("REPLACE"))
		}
		if rec.ExpireAtMS > 0 {
			args = append(args, []byte("ABSTTL"))
		}
		req = append(req, rediscli.RequestBytes(args...)...)
	}
	if _, err := conn.Write(req); err != nil {
		return 0, err
	}
	var first error
	loaded := 0
	for _, rec := range batch { // read every reply, so the connection stays in step
		reply, err := replies.Read()
		if err != nil {
			return loaded, err
		}
		switch {
		case !reply.IsError():
			loaded++
		case first == nil:
			first = restoreError(rec.Key, reply.Text(), version)
		}
	}
	return loaded, first
}

func restoreError(key, text string, version uint16) error {
	switch {
	case strings.Contains(text, "payload version"):
		return fmt.Errorf("key %q: the cache cannot read this file's RDB version %d (written by a newer Redis or Valkey): %s", key, version, text)
	case strings.HasPrefix(text, "BUSYKEY"):
		return fmt.Errorf("key %q is already in the cache: %s", key, text)
	}
	return fmt.Errorf("key %q: %s", key, text)
}
