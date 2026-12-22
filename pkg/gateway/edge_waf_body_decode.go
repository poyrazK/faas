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
	"time"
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
//   - a multipart part that declares its own charset or transfer encoding
//     is decoded the same way, as multipart parsers do (ADR-831 amendment
//     28);
//   - a leading byte order mark is dropped, as body parsers drop it before
//     JSON.parse, so the WAF's JSON parser does not reject the body and its
//     values.
//
// truncated is true when raw was a prefix of the body or the output hit
// limit. Sent is set when decoding changed the bytes: not every app decodes
// what the headers declare (Go and Python JSON parsers ignore the charset;
// most frameworks do not inflate), so the caller scores the bytes as sent as
// well. A complete body that does not decode (corrupt stream, unknown
// charset) is returned as read. slots bounds concurrent brotli decodes.
func decodeWAFBody(slots chan struct{}, raw []byte, rawTruncated bool, contentEncoding, contentType string, limit int) wafBodyView {
	body, truncated, changed := raw, rawTruncated, false
	sent := raw
	if codings, ok := api.EdgeWAFInlineBodyCodings(contentEncoding); ok && len(codings) > 0 {
		if out, cut, err := decompressWAFBody(slots, raw, rawTruncated, codings, limit); err == nil {
			// An app that does not inflate still decodes the parts of a
			// multipart body it finds in the bytes as sent.
			sent, _ = decodeWAFMultipart(raw, contentType, true)
			body, truncated, changed = out, truncated || cut, true
		}
	}
	if wafMultipart(contentType) {
		// Multipart parsers read the boundary from this header and take
		// each part's charset from the part, never from here.
		if decoded, ok := decodeWAFMultipart(body, contentType, false); ok {
			body, changed = decoded, true
		}
	} else if decoded := decodeWAFCharset(body, contentType); !bytes.Equal(decoded, body) {
		body, changed = decoded, true
	}
	body = bytes.TrimPrefix(body, utf8BOM)
	if len(body) > limit {
		body, truncated = body[:limit], true
	}
	v := wafBodyView{Body: body, Truncated: truncated}
	if changed {
		v.Sent, v.SentTruncated = sent, rawTruncated
	}
	return v
}

// DecodeBody returns s with Body decoded as the in-path checks decode it,
// and SentBody set to the bytes as sent when they differ. An off-path sample
// carries the body as sent, so the inspector's worker, not the request, pays
// for the decode (ADR-831 amendment 28). A sample already decoded is
// returned as it is.
func (s WAFSample) DecodeBody() WAFSample {
	if len(s.Body) == 0 || s.SentBody != nil {
		return s
	}
	decodeWAFBody(wafBrotliSampleDecodes, s.Body, s.BodyTruncated, s.Header.Get("Content-Encoding"), s.Header.Get("Content-Type"), s.decodedLimit()).apply(&s)
	return s
}

// decodedLimit is the most decoded body DecodeBody returns.
func (s WAFSample) decodedLimit() int {
	limit := s.bodyLimit
	if limit < 1 {
		limit = api.EdgeWAFDefaultInspectBodyBytes
	}
	return max(limit, len(s.Body))
}

// ScoredBodyBytes is how much body an off-path check of s may score, for its
// admission estimate: a compressed body may inflate to the rule's limit, and
// is scored as sent as well.
func (s WAFSample) ScoredBodyBytes() int {
	if codings, ok := api.EdgeWAFInlineBodyCodings(s.Header.Get("Content-Encoding")); len(s.Body) > 0 && ok && len(codings) > 0 {
		return s.decodedLimit() + len(s.Body)
	}
	return len(s.Body)
}

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// decompressWAFBody undoes codings, applied in order, so the last is undone
// first. Output is cut at limit, so a small compressed body cannot inflate
// into a large check. A stream that ends early keeps what it decoded only
// when its input was a prefix (prefix, or an earlier layer cut at limit);
// a complete stream that fails is an error, so the body is scored as sent
// rather than as decoder output (raw deflate turns most text into some).
func decompressWAFBody(slots chan struct{}, raw []byte, prefix bool, codings []string, limit int) ([]byte, bool, error) {
	body := raw
	cut := false
	for i := len(codings) - 1; i >= 0; i-- {
		out, err := decodeWAFLayer(slots, codings[i], body, limit)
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
func decodeWAFLayer(slots chan struct{}, coding string, body []byte, limit int) ([]byte, error) {
	if coding == "br" {
		return decodeWAFBrotli(slots, body, limit)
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
	// The off-path workers have slots of their own, one each, so sampling
	// never makes an in-path check go without its decode.
	wafBrotliSampleDecodes = make(chan struct{}, api.EdgeWAFWorkers)
)

// errWAFDecodeBusy: every brotli decode slot stayed busy for
// api.EdgeWAFBodyDecodeWait. The body is then scored as sent.
var errWAFDecodeBusy = errors.New("brotli decode slots busy")

// errWAFDecodeWindow: the brotli stream declares a window past
// api.EdgeWAFBodyBrotliMaxWindowBits, uses the large-window extension, or has
// no header. The body is then scored as sent.
var errWAFDecodeWindow = errors.New("brotli window too large to decode in-path")

// brotliWindowBits reads WBITS from a brotli stream header (RFC 7932
// section 9.1). ok is false for an empty stream and for the large-window
// extension, which a standard decoder refuses anyway.
func brotliWindowBits(body []byte) (bits int, ok bool) {
	if len(body) == 0 {
		return 0, false
	}
	// Bits are read least significant first. A header needs at most 7 bits.
	h := uint(body[0])
	if len(body) > 1 {
		h |= uint(body[1]) << 8
	}
	if h&1 == 0 {
		return 16, true
	}
	if n := (h >> 1) & 7; n != 0 {
		return 17 + int(n), true
	}
	switch m := (h >> 4) & 7; m {
	case 0:
		return 17, true
	case 1:
		return 0, false
	default:
		return 8 + int(m), true
	}
}

func decodeWAFBrotli(slots chan struct{}, body []byte, limit int) ([]byte, error) {
	if bits, ok := brotliWindowBits(body); !ok || bits > api.EdgeWAFBodyBrotliMaxWindowBits {
		return nil, errWAFDecodeWindow
	}
	select {
	case slots <- struct{}{}:
	default:
		t := time.NewTimer(api.EdgeWAFBodyDecodeWait)
		select {
		case slots <- struct{}{}:
			t.Stop()
		case <-t.C:
			return nil, errWAFDecodeBusy
		}
	}
	defer func() { <-slots }()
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
	return decodeWAFCharsetNamed(body, params["charset"])
}

// decodeWAFCharsetNamed is decodeWAFCharset for a charset name as declared.
func decodeWAFCharsetNamed(body []byte, name string) []byte {
	name = strings.TrimSpace(name)
	charset := normalizeWAFCharset(name)
	switch charset {
	case "", "utf8", "usascii", "ascii", "iso88591", "latin1", "binary":
		return body
	case "utf7", "unicode11utf7", "csunicode11utf7":
		return decodeUTF7(body, '+', '/')
	case "utf7imap":
		return decodeUTF7(body, '&', ',')
	}
	enc := wafCharsetEncoding(name, charset, body)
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
//
// charset is the name normalised by normalizeWAFCharset; name is as sent,
// for the IANA registry, which wants its punctuation.
func wafCharsetEncoding(name, charset string, body []byte) encoding.Encoding {
	switch charset {
	case "utf16":
		if wafLittleEndian(body, 2) {
			return unicode.UTF16(unicode.LittleEndian, unicode.UseBOM)
		}
		return unicode.UTF16(unicode.BigEndian, unicode.UseBOM)
	case "utf16le", "ucs2", "ucs2le": // iconv-lite: ucs2 is UTF-16LE
		return unicode.UTF16(unicode.LittleEndian, unicode.UseBOM)
	case "utf16be", "ucs2be":
		return unicode.UTF16(unicode.BigEndian, unicode.UseBOM)
	case "utf32":
		if wafLittleEndian(body, 4) {
			return utf32.UTF32(utf32.LittleEndian, utf32.UseBOM)
		}
		return utf32.UTF32(utf32.BigEndian, utf32.UseBOM)
	case "utf32le", "ucs4", "ucs4le": // iconv-lite: ucs4 is UTF-32LE
		return utf32.UTF32(utf32.LittleEndian, utf32.UseBOM)
	case "utf32be", "ucs4be":
		return utf32.UTF32(utf32.BigEndian, utf32.UseBOM)
	}
	for _, n := range []string{name, charset} {
		if enc, err := ianaindex.IANA.Encoding(n); err == nil && enc != nil {
			return enc
		}
	}
	return nil
}

// normalizeWAFCharset is a charset name as iconv-lite (Express, Koa) looks
// it up: lower case, letters and digits only, so "UTF_16", "utf 16le" and
// "utf-16le" name what the app decodes them as.
func normalizeWAFCharset(name string) string {
	b := make([]byte, 0, len(name))
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'A' && c <= 'Z':
			b = append(b, c+'a'-'A')
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			b = append(b, c)
		}
	}
	return string(b)
}

// wafLittleEndian reports whether body, in units of width bytes, reads as
// little-endian, deciding as iconv-lite (Node body parsers) does: a byte
// order mark says so, else the first wafEndianUnits units vote, little-
// endian on a tie. Counting further would let a body open in one order and
// pad in the other, so the app and the WAF read different text.
func wafLittleEndian(body []byte, width int) bool {
	switch {
	case width == 2 && bytes.HasPrefix(body, []byte{0xFF, 0xFE}),
		width == 4 && bytes.HasPrefix(body, []byte{0xFF, 0xFE, 0, 0}):
		return true
	case width == 2 && bytes.HasPrefix(body, []byte{0xFE, 0xFF}),
		width == 4 && bytes.HasPrefix(body, []byte{0, 0, 0xFE, 0xFF}):
		return false
	}
	body = body[:min(len(body), wafEndianUnits*width)]
	if width == 4 {
		return utf32LittleEndian(body)
	}
	low, high := 0, 0
	for i := 0; i+2 <= len(body); i += 2 {
		if body[i] != 0 && body[i+1] == 0 {
			low++
		}
		if body[i] == 0 && body[i+1] != 0 {
			high++
		}
	}
	return low >= high
}

// wafEndianUnits is how many code units iconv-lite reads to guess a byte
// order.
const wafEndianUnits = 100

// utf32LittleEndian is iconv-lite's UTF-32 guess: units invalid in one
// order, less those that look like BMP characters in it, count against it.
func utf32LittleEndian(body []byte) bool {
	invalidLE, invalidBE, bmpLE, bmpBE := 0, 0, 0, 0
	for i := 0; i+4 <= len(body); i += 4 {
		b := body[i : i+4]
		if b[0] != 0 || b[1] > 0x10 {
			invalidBE++
		}
		if b[3] != 0 || b[2] > 0x10 {
			invalidLE++
		}
		if b[0] == 0 && b[1] == 0 && (b[2] != 0 || b[3] != 0) {
			bmpBE++
		}
		if (b[0] != 0 || b[1] != 0) && b[2] == 0 && b[3] == 0 {
			bmpLE++
		}
	}
	return invalidBE-bmpBE >= invalidLE-bmpLE
}

// decodeUTF7 decodes RFC 2152 UTF-7 (shift '+', slash '/'): shift starts
// modified base64 of UTF-16BE that runs to the first character outside the
// base64 alphabet, and a "-" right after it is dropped; shift then "-" is
// the shift character. UTF-7-IMAP (RFC 3501) is the same with shift '&'
// and ',' for '/'. Bytes that do not decode are kept.
func decodeUTF7(body []byte, shift, slash byte) []byte {
	if bytes.IndexByte(body, shift) < 0 {
		return body
	}
	out := make([]byte, 0, len(body))
	for i := 0; i < len(body); {
		c := body[i]
		if c != shift {
			out = append(out, c)
			i++
			continue
		}
		j := i + 1
		for j < len(body) && isUTF7Base64(body[j], slash) {
			j++
		}
		if j == i+1 {
			// "+-" is a literal "+"; a lone "+" is kept as it is.
			out = append(out, shift)
			if j < len(body) && body[j] == '-' {
				j++
			}
			i = j
			continue
		}
		out = appendUTF7Run(out, body[i+1:j], slash)
		if j < len(body) && body[j] == '-' {
			j++
		}
		i = j
	}
	return out
}

func isUTF7Base64(c, slash byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == slash
}

func appendUTF7Run(out, run []byte, slash byte) []byte {
	if slash != '/' {
		run = bytes.ReplaceAll(run, []byte{slash}, []byte{'/'})
	}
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
