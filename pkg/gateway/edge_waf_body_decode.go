package gateway

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"runtime"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/andybalholm/brotli"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/ianaindex"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/encoding/unicode/utf32"

	"github.com/onebox-faas/faas/pkg/api"
)

// decodeWAFBody turns the body bytes read in-path into the text an app's
// framework would parse, so the WAF scores what the app sees (ADR-831
// amendment 22, ADR-20261202210153 amendment 9):
//
//   - a body under the content codings api.EdgeWAFInlineBodyCodings
//     accepts is decompressed, at most limit bytes of output, as Express's
//     body parsers inflate gzip, deflate and (Express 5) br;
//   - a body declared in a charset that is not ASCII-compatible (UTF-16,
//     UTF-32, UTF-7, EBCDIC…) is converted to UTF-8, as body parsers decode
//     the declared charset;
//   - a leading byte order mark is dropped, as body parsers drop it before
//     JSON.parse, so the WAF's JSON parser does not reject the body and its
//     values.
//
// truncated is true when raw was a prefix of the body or the output hit
// limit. changed reports that decompression or the charset changed the
// bytes: not every app decodes what the headers declare (Go and Python
// JSON parsers ignore the charset; most frameworks do not inflate), so the
// caller scores the bytes as sent as well. A complete body that does not
// decode (corrupt stream, unknown charset) is returned as read.
func decodeWAFBody(raw []byte, rawTruncated bool, contentEncoding, contentType string, limit int) (body []byte, truncated, changed bool) {
	body, truncated = raw, rawTruncated
	if codings, ok := api.EdgeWAFInlineBodyCodings(contentEncoding); ok && len(codings) > 0 {
		if out, cut, err := decompressWAFBody(raw, rawTruncated, codings, limit); err == nil {
			body, truncated, changed = out, truncated || cut, true
		}
	}
	if decoded := decodeWAFCharset(body, contentType); !bytes.Equal(decoded, body) {
		body, changed = decoded, true
	}
	body = bytes.TrimPrefix(body, utf8BOM)
	if len(body) > limit {
		body, truncated = body[:limit], true
	}
	return body, truncated, changed
}

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// decompressWAFBody undoes codings, applied in order, so the last is undone
// first. Output is cut at limit, so a small compressed body cannot inflate
// into a large check. A stream that ends early keeps what it decoded only
// when its input was a prefix (prefix, or an earlier layer cut at limit);
// a complete stream that fails is an error, so the body is scored as sent
// rather than as decoder output (raw deflate turns most text into some).
func decompressWAFBody(raw []byte, prefix bool, codings []string, limit int) ([]byte, bool, error) {
	body := raw
	cut := false
	for i := len(codings) - 1; i >= 0; i-- {
		out, err := decodeWAFLayer(codings[i], body, limit)
		if len(out) > limit {
			out, cut = out[:limit], true
		}
		if err != nil {
			if !prefix && !cut || len(out) == 0 {
				return nil, false, err
			}
			cut = true
		}
		body = out
	}
	return body, cut, nil
}

// decodeWAFLayer undoes one coding, reading at most limit+1 bytes of output.
func decodeWAFLayer(coding string, body []byte, limit int) ([]byte, error) {
	if coding == "br" {
		return decodeWAFBrotli(body, limit)
	}
	var r io.Reader
	switch coding {
	case "gzip", "x-gzip":
		zr, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		r = zr
	case "deflate":
		// HTTP deflate is zlib-wrapped; some clients send raw deflate.
		if zr, err := zlib.NewReader(bytes.NewReader(body)); err == nil {
			r = zr
		} else {
			r = flate.NewReader(bytes.NewReader(body))
		}
	default:
		return nil, errors.New("unsupported content coding " + coding)
	}
	return io.ReadAll(io.LimitReader(r, int64(limit)+1))
}

// A brotli stream picks its own ring buffer, up to 16 MiB from a few header
// bytes, whatever output is read. Readers are pooled, since a reader keeps
// its ring buffer across a clean Reset, and at most wafBrotliDecodes run at
// once, which bounds what crafted headers can hold (code review of
// ADR-20261202210153 amendment 9).
var (
	wafBrotliReaders = sync.Pool{New: func() any { return brotli.NewReader(nil) }}
	wafBrotliDecodes = make(chan struct{}, max(runtime.GOMAXPROCS(0), 2))
)

func decodeWAFBrotli(body []byte, limit int) ([]byte, error) {
	wafBrotliDecodes <- struct{}{}
	defer func() { <-wafBrotliDecodes }()
	br := wafBrotliReaders.Get().(*brotli.Reader)
	defer wafBrotliReaders.Put(br)
	if err := br.Reset(bytes.NewReader(body)); err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(br, int64(limit)+1))
}

// decodeWAFCharset converts a body in a non-ASCII-compatible charset to
// UTF-8. ASCII-compatible charsets (UTF-8, Latin-1, Windows-125x…) are left
// alone: an exploit's ASCII is the same bytes in them.
func decodeWAFCharset(body []byte, contentType string) []byte {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return body
	}
	charset := strings.ToLower(strings.TrimSpace(params["charset"]))
	switch charset {
	case "", "utf-8", "utf8", "us-ascii", "ascii", "iso-8859-1", "latin1":
		return body
	case "utf-7", "utf7", "unicode-1-1-utf-7", "csunicode11utf7":
		return decodeUTF7(body)
	}
	enc := wafCharsetEncoding(charset, body)
	if enc == nil {
		return body
	}
	out, err := enc.NewDecoder().Bytes(body)
	if err != nil {
		return body
	}
	return out
}

// wafCharsetEncoding picks the decoder for charset. UTF-16 and UTF-32 with
// no endianness in their name honour a byte order mark and otherwise guess
// from where the zero bytes of ASCII text fall: Node's decoder assumes
// little-endian where the IANA default is big-endian, so a fixed default
// would let one side read what the other cannot.
func wafCharsetEncoding(charset string, body []byte) encoding.Encoding {
	switch charset {
	case "utf-16", "utf16", "ucs-2", "ucs2":
		if wafLittleEndian(body, 2) {
			return unicode.UTF16(unicode.LittleEndian, unicode.UseBOM)
		}
		return unicode.UTF16(unicode.BigEndian, unicode.UseBOM)
	case "utf-16le", "utf16le", "ucs-2le":
		return unicode.UTF16(unicode.LittleEndian, unicode.UseBOM)
	case "utf-16be", "utf16be", "ucs-2be":
		return unicode.UTF16(unicode.BigEndian, unicode.UseBOM)
	case "utf-32", "utf32", "ucs-4":
		if wafLittleEndian(body, 4) {
			return utf32.UTF32(utf32.LittleEndian, utf32.UseBOM)
		}
		return utf32.UTF32(utf32.BigEndian, utf32.UseBOM)
	case "utf-32le", "utf32le":
		return utf32.UTF32(utf32.LittleEndian, utf32.UseBOM)
	case "utf-32be", "utf32be":
		return utf32.UTF32(utf32.BigEndian, utf32.UseBOM)
	}
	enc, err := ianaindex.IANA.Encoding(charset)
	if err != nil || enc == nil {
		return nil
	}
	return enc
}

// wafLittleEndian reports whether body, in units of width bytes, reads as
// little-endian: a byte order mark says so, else ASCII characters put their
// zero bytes last.
func wafLittleEndian(body []byte, width int) bool {
	switch {
	case width == 2 && bytes.HasPrefix(body, []byte{0xFF, 0xFE}),
		width == 4 && bytes.HasPrefix(body, []byte{0xFF, 0xFE, 0, 0}):
		return true
	case width == 2 && bytes.HasPrefix(body, []byte{0xFE, 0xFF}),
		width == 4 && bytes.HasPrefix(body, []byte{0, 0, 0xFE, 0xFF}):
		return false
	}
	low, high := 0, 0
	for i := 0; i+width <= len(body); i += width {
		if body[i] != 0 && body[i+width-1] == 0 {
			low++
		}
		if body[i] == 0 && body[i+width-1] != 0 {
			high++
		}
	}
	return low >= high
}

// decodeUTF7 decodes RFC 2152 UTF-7: "+" starts modified base64 of UTF-16BE
// that runs to the first character outside the base64 alphabet, and a "-"
// right after it is dropped; "+-" is "+". Bytes that do not decode are kept.
func decodeUTF7(body []byte) []byte {
	if bytes.IndexByte(body, '+') < 0 {
		return body
	}
	out := make([]byte, 0, len(body))
	for i := 0; i < len(body); {
		c := body[i]
		if c != '+' {
			out = append(out, c)
			i++
			continue
		}
		j := i + 1
		for j < len(body) && isUTF7Base64(body[j]) {
			j++
		}
		if j == i+1 {
			// "+-" is a literal "+"; a lone "+" is kept as it is.
			out = append(out, '+')
			if j < len(body) && body[j] == '-' {
				j++
			}
			i = j
			continue
		}
		out = appendUTF7Run(out, body[i+1:j])
		if j < len(body) && body[j] == '-' {
			j++
		}
		i = j
	}
	return out
}

func isUTF7Base64(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/'
}

func appendUTF7Run(out, run []byte) []byte {
	// Modified base64 has no padding; a lone trailing character carries
	// no whole byte.
	if len(run)%4 == 1 {
		run = run[:len(run)-1]
	}
	raw, err := base64.RawStdEncoding.DecodeString(string(run))
	if err != nil {
		return append(out, run...)
	}
	units := make([]uint16, 0, len(raw)/2)
	for k := 0; k+1 < len(raw); k += 2 {
		units = append(units, uint16(raw[k])<<8|uint16(raw[k+1]))
	}
	for _, r := range utf16.Decode(units) {
		out = utf8.AppendRune(out, r)
	}
	return out
}
