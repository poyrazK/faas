package api

import "strings"

// EdgeWAFInlineBodyInspectable reports whether a warn or block WAF rule
// scores a request body with this Content-Encoding in-path (ADR-831
// amendment 22); a body it does not score is still sampled off-path. A body
// under gzip, deflate or br, as Express's body parsers inflate, is
// decompressed for the check (ADR-20261202210153 amendment 9); any other
// coding is not scored.
//
// Every Content-Type is scored. An app may parse a body whatever type the
// client declares, so skipping by type would let a client hide a JSON payload
// behind application/octet-stream; and CRS parses a body of an unknown type
// as one URL-encoded argument (rule 901340), which is cheap. Which bodies are
// read at all (not streams the client expects a reply to before it ends) is
// the gateway's call, as it follows upload admission.
func EdgeWAFInlineBodyInspectable(contentEncoding string) bool {
	_, ok := EdgeWAFInlineBodyCodings(contentEncoding)
	return ok
}

// EdgeWAFInlineBodyCodings parses a request's Content-Encoding into the
// codings the WAF undoes, in the order they were applied: none for an
// unencoded body, ok=false for a coding it cannot undo or for more than
// EdgeWAFInlineBodyMaxCodings of them.
func EdgeWAFInlineBodyCodings(contentEncoding string) ([]string, bool) {
	var codings []string
	for part := range strings.SplitSeq(contentEncoding, ",") {
		switch c := strings.ToLower(strings.TrimSpace(part)); c {
		case "", "identity":
		case "gzip", "x-gzip", "deflate", "br":
			codings = append(codings, c)
		default:
			return nil, false
		}
	}
	if len(codings) > EdgeWAFInlineBodyMaxCodings {
		return nil, false
	}
	return codings, true
}
