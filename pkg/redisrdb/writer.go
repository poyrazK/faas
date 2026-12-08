package redisrdb

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// RDB opcodes (Redis rdb.h).
const (
	opSlotInfo      = 0xF4
	opFunction2     = 0xF5
	opFunctionPreGA = 0xF6
	opModuleAux     = 0xF7
	opIdle          = 0xF8
	opFreq          = 0xF9
	opAux           = 0xFA
	opResizeDB      = 0xFB
	opExpireTimeMS  = 0xFC
	opExpireTime    = 0xFD
	opSelectDB      = 0xFE
	opEOF           = 0xFF
)

// DefaultVersion is the RDB version of a file with no keys: Valkey 8's.
const DefaultVersion = 11

var (
	errMalformedDump = errors.New("malformed DUMP payload")
	errDumpChecksum  = errors.New("DUMP payload checksum mismatch")
)

// Writer writes an RDB file of database 0 from DUMP payloads.
type Writer struct {
	w       io.Writer
	crc     uint64
	version uint16
	started bool
	keys    int
}

// NewWriter writes an RDB file to w. The header is written with the first
// key, whose payload names the RDB version.
func NewWriter(w io.Writer) *Writer { return &Writer{w: w} }

func (w *Writer) write(p []byte) error {
	w.crc = crcUpdate(w.crc, p)
	_, err := w.w.Write(p)
	return err
}

// valkeyMagicVersion is the first RDB version Valkey 9 writes under its own
// "VALKEY" magic with three digits; earlier versions keep "REDIS" and four.
const valkeyMagicVersion = 80

// rdbMagic is the file header for version, the one the server that made the
// payloads writes, so that server can load the file back.
func rdbMagic(version uint16) []byte {
	if version >= valkeyMagicVersion {
		return fmt.Appendf(nil, "VALKEY%03d", version)
	}
	return fmt.Appendf(nil, "REDIS%04d", version)
}

func (w *Writer) start(version uint16) error {
	w.started, w.version = true, version
	header := rdbMagic(version)
	header = appendAux(header, "gregale-export", "1")
	header = append(header, opSelectDB, 0)
	return w.write(header)
}

// WriteKey writes one key from its DUMP payload. expireAtMS is the key's
// absolute expiry in Unix milliseconds, 0 for none.
func (w *Writer) WriteKey(key string, dump []byte, expireAtMS int64) error {
	valueType, value, version, err := SplitDumpPayload(dump)
	if err != nil {
		return fmt.Errorf("key %q: %w", key, err)
	}
	if !w.started {
		if err := w.start(version); err != nil {
			return err
		}
	} else if version != w.version {
		return fmt.Errorf("key %q: DUMP payload is RDB version %d, the file is %d", key, version, w.version)
	}
	rec := make([]byte, 0, 9+len(key)+9+1+len(value))
	if expireAtMS > 0 {
		rec = append(rec, opExpireTimeMS)
		rec = binary.LittleEndian.AppendUint64(rec, uint64(expireAtMS))
	}
	rec = append(rec, valueType)
	rec = appendString(rec, key)
	rec = append(rec, value...)
	w.keys++
	return w.write(rec)
}

// Keys is the number of keys written.
func (w *Writer) Keys() int { return w.keys }

// Close writes the end of the file and its checksum. It does not close the
// underlying writer.
func (w *Writer) Close() error {
	if !w.started {
		if err := w.start(DefaultVersion); err != nil {
			return err
		}
	}
	if err := w.write([]byte{opEOF}); err != nil {
		return err
	}
	_, err := w.w.Write(binary.LittleEndian.AppendUint64(nil, w.crc))
	return err
}

func appendAux(b []byte, key, value string) []byte {
	b = append(b, opAux)
	b = appendString(b, key)
	return appendString(b, value)
}

func appendString(b []byte, s string) []byte {
	b = appendLength(b, uint64(len(s)))
	return append(b, s...)
}

func appendLength(b []byte, n uint64) []byte {
	switch {
	case n < 1<<6:
		return append(b, byte(n))
	case n < 1<<14:
		return append(b, 0x40|byte(n>>8), byte(n))
	case n <= 0xFFFFFFFF:
		b = append(b, 0x80)
		return binary.BigEndian.AppendUint32(b, uint32(n))
	default:
		b = append(b, 0x81)
		return binary.BigEndian.AppendUint64(b, n)
	}
}
