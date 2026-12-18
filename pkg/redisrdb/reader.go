package redisrdb

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// Value types (Redis rdb.h). Values are copied, not decoded, so only their
// extent matters here.
const (
	typeString          = 0
	typeList            = 1
	typeSet             = 2
	typeZSet            = 3
	typeHash            = 4
	typeZSet2           = 5
	typeModulePreGA     = 6
	typeModule2         = 7
	typeHashZipmap      = 9
	typeListZiplist     = 10
	typeSetIntset       = 11
	typeZSetZiplist     = 12
	typeHashZiplist     = 13
	typeListQuicklist   = 14
	typeStreamListpacks = 15
	typeHashListpack    = 16
	typeZSetListpack    = 17
	typeListQuicklist2  = 18
	typeStream2         = 19
	typeSetListpack     = 20
	typeStream3         = 21
)

// maxString bounds one string in a file: Valkey's proto-max-bulk-len.
const maxString = 512 << 20

// Record is one key of an RDB file.
type Record struct {
	Key string
	// ExpireAtMS is the absolute expiry in Unix milliseconds, 0 for none.
	ExpireAtMS int64
	// Payload is the key's DUMP payload, ready for RESTORE.
	Payload []byte
}

// Reader reads the keys of an RDB file.
type Reader struct {
	r       *bufio.Reader
	version uint16
	crc     uint64
	rec     *bytes.Buffer // the current value's bytes, while one is read
	// Functions counts function libraries skipped: RESTORE cannot load
	// them; FUNCTION RESTORE would, and is not used.
	Functions int
	done      bool
}

// ErrUnsupported is a file feature a cache cannot load.
var ErrUnsupported = errors.New("unsupported in a cache")

// NewReader reads the header of an RDB file.
func NewReader(r io.Reader) (*Reader, error) {
	rd := &Reader{r: bufio.NewReaderSize(r, 1<<16)}
	magic, err := rd.readN(9)
	if err != nil {
		return nil, fmt.Errorf("read the RDB header: %w", err)
	}
	prefix := string(magic[:5])
	digits := string(magic[5:])
	if prefix == "VALKE" && magic[5] == 'Y' {
		// Valkey 9 writes "VALKEY" and a three-digit version.
		digits = string(magic[6:])
	} else if prefix != "REDIS" {
		return nil, errors.New("not an RDB file")
	}
	version, err := strconv.ParseUint(digits, 10, 16)
	if err != nil || version == 0 {
		return nil, errors.New("not an RDB file: bad version")
	}
	rd.version = uint16(version)
	return rd, nil
}

// Version is the file's RDB version.
func (r *Reader) Version() uint16 { return r.version }

// Next returns the next key, or io.EOF after the last one.
func (r *Reader) Next() (Record, error) {
	var expireAt int64
	for {
		if r.done {
			return Record{}, io.EOF
		}
		op, err := r.readByte()
		if err != nil {
			return Record{}, unexpected(err)
		}
		switch op {
		case opEOF:
			r.done = true
			return Record{}, r.checkTrailer()
		case opSelectDB:
			db, err := r.readLength()
			if err != nil {
				return Record{}, unexpected(err)
			}
			if db != 0 {
				return Record{}, fmt.Errorf("the file has keys in database %d; a cache holds database 0 only: %w", db, ErrUnsupported)
			}
		case opResizeDB:
			if err := r.skipLengths(2); err != nil {
				return Record{}, err
			}
		case opSlotInfo:
			if err := r.skipLengths(3); err != nil {
				return Record{}, err
			}
		case opAux:
			if err := r.skipStrings(2); err != nil {
				return Record{}, err
			}
		case opIdle:
			if err := r.skipLengths(1); err != nil {
				return Record{}, err
			}
		case opFreq:
			if _, err := r.readN(1); err != nil {
				return Record{}, unexpected(err)
			}
		case opExpireTimeMS:
			b, err := r.readN(8)
			if err != nil {
				return Record{}, unexpected(err)
			}
			expireAt = int64(binary.LittleEndian.Uint64(b))
		case opExpireTime:
			b, err := r.readN(4)
			if err != nil {
				return Record{}, unexpected(err)
			}
			expireAt = int64(binary.LittleEndian.Uint32(b)) * 1000
		case opFunction2:
			if err := r.skipStrings(1); err != nil {
				return Record{}, err
			}
			r.Functions++
		case opFunctionPreGA, opModuleAux:
			return Record{}, fmt.Errorf("the file holds module or pre-release function data: %w", ErrUnsupported)
		default:
			return r.record(op, expireAt)
		}
	}
}

func (r *Reader) record(valueType byte, expireAt int64) (Record, error) {
	key, err := r.readString()
	if err != nil {
		return Record{}, err
	}
	r.rec = &bytes.Buffer{}
	err = r.skipValue(valueType)
	value := r.rec.Bytes()
	r.rec = nil
	if err != nil {
		return Record{}, fmt.Errorf("key %q: %w", key, err)
	}
	return Record{Key: string(key), ExpireAtMS: expireAt, Payload: DumpPayload(valueType, value, r.version)}, nil
}

func (r *Reader) skipValue(t byte) error {
	switch t {
	case typeString, typeHashZipmap, typeListZiplist, typeSetIntset, typeZSetZiplist,
		typeHashZiplist, typeHashListpack, typeZSetListpack, typeSetListpack:
		return r.skipStrings(1)
	case typeList, typeSet, typeListQuicklist:
		return r.skipCounted(func() error { return r.skipStrings(1) })
	case typeHash:
		return r.skipCounted(func() error { return r.skipStrings(2) })
	case typeZSet:
		return r.skipCounted(func() error {
			if err := r.skipStrings(1); err != nil {
				return err
			}
			return r.skipDoubleV1()
		})
	case typeZSet2:
		return r.skipCounted(func() error {
			if err := r.skipStrings(1); err != nil {
				return err
			}
			return r.skipBytes(8)
		})
	case typeListQuicklist2:
		return r.skipCounted(func() error {
			if err := r.skipLengths(1); err != nil {
				return err
			}
			return r.skipStrings(1)
		})
	case typeStreamListpacks, typeStream2, typeStream3:
		return r.skipStream(t)
	case typeModulePreGA, typeModule2:
		return fmt.Errorf("module value: %w", ErrUnsupported)
	}
	return fmt.Errorf("value type %d (newer than this client reads, or a Redis-only type): %w", t, ErrUnsupported)
}

// skipStream skips a stream value (rdbLoadObject, RDB_TYPE_STREAM_LISTPACKS*).
func (r *Reader) skipStream(t byte) error {
	if err := r.skipCounted(func() error { return r.skipStrings(2) }); err != nil {
		return err
	}
	header := 3 // length, last id ms, last id seq
	if t >= typeStream2 {
		header += 5 // first id, max deleted id, entries added
	}
	if err := r.skipLengths(header); err != nil {
		return err
	}
	return r.skipCounted(func() error { // consumer groups
		if err := r.skipStrings(1); err != nil {
			return err
		}
		ids := 2
		if t >= typeStream2 {
			ids++ // entries read
		}
		if err := r.skipLengths(ids); err != nil {
			return err
		}
		if err := r.skipCounted(func() error { // group PEL
			if err := r.skipBytes(16 + 8); err != nil {
				return err
			}
			return r.skipLengths(1)
		}); err != nil {
			return err
		}
		return r.skipCounted(func() error { // consumers
			if err := r.skipStrings(1); err != nil {
				return err
			}
			times := 8
			if t >= typeStream3 {
				times += 8
			}
			if err := r.skipBytes(times); err != nil {
				return err
			}
			return r.skipCounted(func() error { return r.skipBytes(16) })
		})
	})
}

func (r *Reader) checkTrailer() error {
	want := r.crc // covers every byte through the EOF opcode
	if r.version < 5 {
		return io.EOF
	}
	b := make([]byte, 8)
	if _, err := io.ReadFull(r.r, b); err != nil {
		return unexpected(err)
	}
	// A file written with rdbchecksum off stores 0.
	if got := binary.LittleEndian.Uint64(b); got != 0 && got != want {
		return errors.New("the RDB file's checksum does not match; the file is damaged")
	}
	return io.EOF
}

func (r *Reader) readByte() (byte, error) {
	b, err := r.r.ReadByte()
	if err != nil {
		return 0, err
	}
	r.crc = crcUpdate(r.crc, []byte{b})
	if r.rec != nil {
		r.rec.WriteByte(b)
	}
	return b, nil
}

func (r *Reader) readN(n int) ([]byte, error) {
	buf := make([]byte, n)
	if _, err := io.ReadFull(r.r, buf); err != nil {
		return nil, err
	}
	r.crc = crcUpdate(r.crc, buf)
	if r.rec != nil {
		r.rec.Write(buf)
	}
	return buf, nil
}

func (r *Reader) skipBytes(n int) error {
	_, err := r.readN(n)
	return unexpected(err)
}

// readLength reads a length; encoded reports a special string encoding,
// whose kind is n.
func (r *Reader) readLengthEnc() (n uint64, encoded bool, err error) {
	b, err := r.readByte()
	if err != nil {
		return 0, false, unexpected(err)
	}
	switch b >> 6 {
	case 0:
		return uint64(b & 0x3f), false, nil
	case 1:
		next, err := r.readByte()
		if err != nil {
			return 0, false, unexpected(err)
		}
		return uint64(b&0x3f)<<8 | uint64(next), false, nil
	case 2:
		switch b {
		case 0x80:
			v, err := r.readN(4)
			if err != nil {
				return 0, false, unexpected(err)
			}
			return uint64(binary.BigEndian.Uint32(v)), false, nil
		case 0x81:
			v, err := r.readN(8)
			if err != nil {
				return 0, false, unexpected(err)
			}
			return binary.BigEndian.Uint64(v), false, nil
		}
		return 0, false, fmt.Errorf("malformed length byte 0x%02x", b)
	}
	return uint64(b & 0x3f), true, nil
}

func (r *Reader) readLength() (uint64, error) {
	n, encoded, err := r.readLengthEnc()
	if err == nil && encoded {
		err = errors.New("malformed length: a string encoding where a length belongs")
	}
	return n, err
}

func (r *Reader) skipLengths(n int) error {
	for range n {
		if _, err := r.readLength(); err != nil {
			return err
		}
	}
	return nil
}

// skipCounted reads a count and calls each that many times.
func (r *Reader) skipCounted(each func() error) error {
	n, err := r.readLength()
	if err != nil {
		return err
	}
	for i := uint64(0); i < n; i++ {
		if err := each(); err != nil {
			return err
		}
	}
	return nil
}

func (r *Reader) skipStrings(n int) error {
	for range n {
		if _, err := r.string(false); err != nil {
			return err
		}
	}
	return nil
}

func (r *Reader) readString() ([]byte, error) { return r.string(true) }

// string reads one string, decoded when decode is set (a key name) and only
// skipped otherwise (a value's bytes, copied raw).
func (r *Reader) string(decode bool) ([]byte, error) {
	n, encoded, err := r.readLengthEnc()
	if err != nil {
		return nil, err
	}
	if encoded {
		switch n {
		case 0, 1, 2:
			size := 1 << n
			b, err := r.readN(size)
			if err != nil {
				return nil, unexpected(err)
			}
			var v int64
			switch size {
			case 1:
				v = int64(int8(b[0]))
			case 2:
				v = int64(int16(binary.LittleEndian.Uint16(b)))
			default:
				v = int64(int32(binary.LittleEndian.Uint32(b)))
			}
			return strconv.AppendInt(nil, v, 10), nil
		case 3:
			clen, err := r.readLength()
			if err != nil {
				return nil, err
			}
			ulen, err := r.readLength()
			if err != nil {
				return nil, err
			}
			if clen > maxString || ulen > maxString {
				return nil, errors.New("a compressed string is too large")
			}
			data, err := r.readN(int(clen))
			if err != nil {
				return nil, unexpected(err)
			}
			if !decode {
				return nil, nil
			}
			return lzfDecompress(data, int(ulen))
		}
		return nil, fmt.Errorf("unknown string encoding %d", n)
	}
	if n > maxString {
		return nil, errors.New("a string is larger than 512 MB")
	}
	b, err := r.readN(int(n))
	return b, unexpected(err)
}

// skipDoubleV1 skips a zset score of the old string form.
func (r *Reader) skipDoubleV1() error {
	n, err := r.readByte()
	if err != nil {
		return unexpected(err)
	}
	if n >= 253 { // NaN, +inf, -inf
		return nil
	}
	return r.skipBytes(int(n))
}

func unexpected(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// lzfDecompress is liblzf's decompressor.
func lzfDecompress(in []byte, outLen int) ([]byte, error) {
	out := make([]byte, 0, outLen)
	for i := 0; i < len(in); {
		ctrl := int(in[i])
		i++
		if ctrl < 32 {
			n := ctrl + 1
			if i+n > len(in) || len(out)+n > outLen {
				return nil, errors.New("corrupt LZF data")
			}
			out = append(out, in[i:i+n]...)
			i += n
			continue
		}
		n := ctrl >> 5
		if n == 7 {
			if i >= len(in) {
				return nil, errors.New("corrupt LZF data")
			}
			n += int(in[i])
			i++
		}
		if i >= len(in) {
			return nil, errors.New("corrupt LZF data")
		}
		back := len(out) - ((ctrl&0x1f)<<8 | int(in[i])) - 1
		i++
		n += 2
		if back < 0 || len(out)+n > outLen {
			return nil, errors.New("corrupt LZF data")
		}
		for j := range n {
			out = append(out, out[back+j])
		}
	}
	if len(out) != outLen {
		return nil, errors.New("corrupt LZF data: wrong length")
	}
	return out, nil
}
