package gateway

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/textproto"
	"strings"
)

// decodeWAFMultipart rewrites a multipart body so each part's value is the
// text a multipart parser hands the app (ADR-831 amendment 28). A part may
// declare its own charset, which busboy (Next.js, Express uploads) decodes,
// or a Content-Transfer-Encoding, which Go's and Django's parsers undo; the
// body's own Content-Type names neither. ok is false when no part changed.
func decodeWAFMultipart(body []byte, contentType string) (out []byte, ok bool) {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.HasPrefix(mediaType, "multipart/") || params["boundary"] == "" {
		return body, false
	}
	boundary := []byte("--" + params["boundary"])
	delimiter := append([]byte("\r\n"), boundary...)
	pos := bytes.Index(body, boundary)
	copied := 0
	for pos >= 0 {
		pos += len(boundary)
		head := bytes.Index(body[pos:], []byte("\r\n\r\n"))
		if head < 0 {
			break
		}
		// A delimiter before the blank line starts another part.
		if next := bytes.Index(body[pos:pos+head], delimiter); next >= 0 {
			pos += next + len("\r\n")
			continue
		}
		start := pos + head + len("\r\n\r\n")
		end := bytes.Index(body[start:], delimiter)
		last := end < 0
		if last {
			end = len(body) - start
		}
		end += start
		if value, changed := decodeWAFPart(body[pos:start], body[start:end]); changed {
			// Decoded text must not read as a delimiter, or it would end
			// the part early for the WAF's parser alone.
			value = bytes.ReplaceAll(value, boundary, nil)
			out = append(append(out, body[copied:start]...), value...)
			copied, ok = end, true
		}
		if last {
			break
		}
		pos = end + len("\r\n")
	}
	if !ok {
		return body, false
	}
	return append(out, body[copied:]...), true
}

// decodeWAFPart decodes one part's value by the part's own header lines.
func decodeWAFPart(head, value []byte) (out []byte, changed bool) {
	var contentType, transfer string
	for line := range strings.SplitSeq(string(head), "\r\n") {
		name, v, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		switch textproto.CanonicalMIMEHeaderKey(strings.TrimSpace(name)) {
		case "Content-Type":
			contentType = strings.TrimSpace(v)
		case "Content-Transfer-Encoding":
			transfer = strings.ToLower(strings.TrimSpace(v))
		}
	}
	out = value
	switch transfer {
	case "base64":
		out = decodeWAFBase64(out)
	case "quoted-printable":
		// The text before a malformed escape is kept.
		if dec, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(out))); err == nil || len(dec) > 0 {
			out = dec
		}
	}
	if _, params, err := mime.ParseMediaType(contentType); err == nil && normalizeWAFCharset(params["charset"]) == "base64" {
		out = decodeWAFBase64(out) // busboy takes base64 as a charset
	} else {
		out = decodeWAFCharset(out, contentType)
	}
	return out, !bytes.Equal(out, value)
}

// decodeWAFBase64 decodes standard or URL-safe base64, skipping bytes
// outside the alphabet and stopping at padding, as Node does. A value that
// yields nothing is returned as it is.
func decodeWAFBase64(value []byte) []byte {
	kept := make([]byte, 0, len(value))
	for _, c := range value {
		switch {
		case c == '-':
			c = '+'
		case c == '_':
			c = '/'
		}
		if c == '=' {
			break
		}
		if isUTF7Base64(c, '/') {
			kept = append(kept, c)
		}
	}
	if len(kept)%4 == 1 {
		kept = kept[:len(kept)-1]
	}
	out := make([]byte, base64.RawStdEncoding.DecodedLen(len(kept)))
	n, err := base64.RawStdEncoding.Decode(out, kept)
	if err != nil || n == 0 {
		return value
	}
	return out[:n]
}
