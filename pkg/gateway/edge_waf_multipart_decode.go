package gateway

import (
	"bytes"
	"encoding/base64"
	"slices"
	"strings"
)

// decodeWAFMultipart rewrites a multipart body so each part's value is the
// text a multipart parser hands the app (ADR-831 amendment 28). A part may
// declare its own charset, which busboy (Next.js, Express uploads) decodes,
// or a Content-Transfer-Encoding, which Go's and Django's parsers undo; the
// body's own Content-Type names neither. Parsers disagree on malformed or
// repeated declarations, so a value becomes every distinct reading of it,
// one per line; keepSent puts the value as sent first. ok is false when no
// part changed. The body is read once, front to back.
//
// Parts are delimited as Go's mime/multipart does, which the WAF engine
// parses with: text that only starts like a delimiter belongs to the value.
func decodeWAFMultipart(body []byte, contentType string, keepSent bool) (out []byte, ok bool) {
	if !wafMultipart(contentType) {
		return body, false
	}
	names := wafHeaderParams(contentType, "boundary")
	if len(names) == 0 {
		return body, false
	}
	boundary := []byte("--" + names[0])
	at, newline := firstWAFDelimiter(body, boundary)
	copied := 0
	for at >= 0 {
		// Search from the delimiter's own line end, which may also start
		// the next delimiter.
		from := at + len(boundary)
		next := nextWAFDelimiter(body, from, newline, boundary)
		end := len(body)
		if next >= 0 {
			end = next
		}
		if head := wafBlankLine(body[from:end]); head >= 0 {
			start := from + head
			if readings := wafPartReadings(body[from:start], body[start:end]); len(readings) > 0 {
				if keepSent {
					readings = slices.Insert(readings, 0, body[start:end])
				}
				value := bytes.Join(readings, []byte("\n"))
				// Decoded text must not read as a delimiter, or it would
				// end the part early for the WAF's parser alone. A
				// boundary holds no line feed, so what is left cannot
				// join into another one.
				value = bytes.ReplaceAll(value, boundary, []byte("\n"))
				out = append(append(out, body[copied:start]...), value...)
				copied, ok = end, true
			}
		}
		if next < 0 {
			break
		}
		at = next + len(newline)
	}
	if !ok {
		return body, false
	}
	return append(out, body[copied:]...), true
}

func wafMultipart(contentType string) bool {
	mediaType, _, _ := strings.Cut(contentType, ";")
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(mediaType)), "multipart/")
}

// firstWAFDelimiter finds the first delimiter line and the line ending it
// uses, which then holds for the whole body. at is -1 when there is none.
func firstWAFDelimiter(body, boundary []byte) (at int, newline []byte) {
	for at < len(body) {
		line := body[at:]
		if i := bytes.IndexByte(line, '\n'); i >= 0 {
			line = line[:i+1]
		}
		if rest, found := bytes.CutPrefix(line, boundary); found && wafDelimiterTail(rest) {
			if bytes.HasSuffix(line, []byte("\n")) && !bytes.HasSuffix(line, []byte("\r\n")) {
				return at, []byte("\n")
			}
			return at, []byte("\r\n")
		}
		at += len(line)
	}
	return -1, nil
}

// nextWAFDelimiter returns where the next delimiter's leading newline
// starts at or after from, or -1.
func nextWAFDelimiter(body []byte, from int, newline, boundary []byte) int {
	delimiter := slices.Concat(newline, boundary)
	for {
		i := bytes.Index(body[from:], delimiter)
		if i < 0 {
			return -1
		}
		if wafDelimiterTail(body[from+i+len(delimiter):]) {
			return from + i
		}
		from += i + len(delimiter)
	}
}

// wafDelimiterTail reports whether what follows a boundary makes it a
// delimiter: "--", the end of the line after optional blanks, or the end of
// the body.
func wafDelimiterTail(rest []byte) bool {
	if bytes.HasPrefix(rest, []byte("--")) {
		return true
	}
	for i, c := range rest {
		switch c {
		case ' ', '\t':
			// A run of blanks is part of the tail; a bound keeps the search
			// linear.
			if i >= wafDelimiterMaxBlanks {
				return false
			}
		case '\n':
			return true
		case '\r':
			return i+1 == len(rest) || rest[i+1] == '\n'
		default:
			return false
		}
	}
	return true
}

const wafDelimiterMaxBlanks = 64

// wafBlankLine returns the offset just past the empty line that ends a
// part's headers, or -1.
func wafBlankLine(part []byte) int {
	for i := 0; i < len(part); i++ {
		n := bytes.IndexByte(part[i:], '\n')
		if n < 0 {
			return -1
		}
		i += n
		rest := part[i+1:]
		if bytes.HasPrefix(rest, []byte("\r\n")) {
			return i + 3
		}
		if bytes.HasPrefix(rest, []byte("\n")) {
			return i + 2
		}
	}
	return -1
}

// wafPartReadings returns the distinct texts a parser may read value as, by
// the part's header lines, leaving out value itself.
func wafPartReadings(head, value []byte) [][]byte {
	var charsets, transfers []string
	unfolded := strings.NewReplacer("\r\n ", " ", "\r\n\t", " ", "\n ", " ", "\n\t", " ").Replace(string(head))
	for line := range strings.Lines(unfolded) {
		name, v, found := strings.Cut(strings.TrimRight(line, "\r\n"), ":")
		if !found {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "content-type":
			charsets = append(charsets, wafHeaderParams(v, "charset")...)
		case "content-transfer-encoding":
			v, _, _ = strings.Cut(v, ";")
			transfers = append(transfers, strings.ToLower(strings.TrimSpace(v)))
		}
	}
	// Some parsers undo only the charset, some only the transfer encoding.
	texts := [][]byte{value}
	add := func(readings ...[]byte) {
		for _, r := range readings {
			if len(r) > 0 && !slices.ContainsFunc(texts, func(t []byte) bool { return bytes.Equal(t, r) }) {
				texts = append(texts, r)
			}
		}
	}
	for _, transfer := range firstAndLast(transfers) {
		switch transfer {
		case "base64":
			add(wafBase64Readings(value)...)
		case "quoted-printable":
			add(decodeWAFQuotedPrintable(value))
		}
	}
	for _, text := range slices.Clone(texts) {
		for _, charset := range firstAndLast(charsets) {
			if normalizeWAFCharset(charset) == "base64" {
				add(wafBase64Readings(text)...) // busboy takes base64 as a charset
				continue
			}
			add(decodeWAFCharsetNamed(text, charset))
		}
	}
	return texts[1:]
}

// firstAndLast bounds the declarations of a part that are read: a parser
// takes the first or the last of a repeated one.
func firstAndLast(v []string) []string {
	if len(v) > 2 {
		return []string{v[0], v[len(v)-1]}
	}
	return v
}

// wafHeaderParams returns every value header parameter name has in v, in
// order. It is lenient where mime.ParseMediaType refuses the header
// (repeated or malformed parameters), since app parsers are.
func wafHeaderParams(v, name string) []string {
	var out []string
	_, rest, _ := strings.Cut(v, ";")
	for rest != "" {
		i := strings.IndexAny(rest, ";=")
		if i < 0 {
			break
		}
		key, sep := strings.ToLower(strings.TrimSpace(rest[:i])), rest[i]
		rest = rest[i+1:]
		if sep == ';' {
			continue
		}
		var value string
		value, rest = cutWAFParamValue(strings.TrimLeft(rest, " \t"))
		switch key {
		case name:
		case name + "*": // RFC 2231: charset'language'value
			value = value[strings.LastIndexByte(value, '\'')+1:]
		default:
			continue
		}
		if value != "" {
			out = append(out, value)
		}
	}
	return out
}

// cutWAFParamValue cuts a token or quoted string and the ';' after it.
func cutWAFParamValue(s string) (value, rest string) {
	if !strings.HasPrefix(s, `"`) {
		value, rest, _ = strings.Cut(s, ";")
		return strings.TrimSpace(value), rest
	}
	var b strings.Builder
	i := 1
	for ; i < len(s) && s[i] != '"'; i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	_, rest, _ = strings.Cut(s[min(i+1, len(s)):], ";")
	return b.String(), rest
}

// wafBase64Readings decodes standard or URL-safe base64, skipping bytes
// outside the alphabet, as Node and Python do. Decoders differ on a stray
// '=': one reading skips it (Python), one starts a new group after it. Both
// begin with what a decoder that stops there (Node) reads.
func wafBase64Readings(value []byte) [][]byte {
	joined := make([]byte, 0, len(value))
	var grouped, group []byte
	flush := func() {
		grouped = append(grouped, decodeWAFBase64(group)...)
		group = group[:0]
	}
	for _, c := range value {
		switch c {
		case '-':
			c = '+'
		case '_':
			c = '/'
		case '=':
			flush()
			continue
		}
		if isUTF7Base64(c, '/') {
			joined, group = append(joined, c), append(group, c)
		}
	}
	flush()
	return [][]byte{decodeWAFBase64(joined), grouped}
}

// decodeWAFBase64 decodes bytes of the standard alphabet without padding.
func decodeWAFBase64(kept []byte) []byte {
	if len(kept)%4 == 1 {
		kept = kept[:len(kept)-1]
	}
	out := make([]byte, base64.RawStdEncoding.DecodedLen(len(kept)))
	n, _ := base64.RawStdEncoding.Decode(out, kept)
	return out[:n]
}

// decodeWAFQuotedPrintable undoes =XX escapes and soft line breaks, and
// keeps a malformed escape as it is, where Go's reader would stop.
func decodeWAFQuotedPrintable(value []byte) []byte {
	out := make([]byte, 0, len(value))
	for i := 0; i < len(value); i++ {
		if value[i] != '=' {
			out = append(out, value[i])
			continue
		}
		rest := value[i+1:]
		if len(rest) >= 2 {
			hi, ok1 := hexNibble(rest[0])
			lo, ok2 := hexNibble(rest[1])
			if ok1 && ok2 {
				out = append(out, hi<<4|lo)
				i += 2
				continue
			}
		}
		switch {
		case bytes.HasPrefix(rest, []byte("\r\n")):
			i += 2
		case bytes.HasPrefix(rest, []byte("\n")):
			i++
		default:
			out = append(out, '=')
		}
	}
	return out
}

func hexNibble(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}
