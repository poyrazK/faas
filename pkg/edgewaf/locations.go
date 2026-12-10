package edgewaf

// ADR-831 amendment 27: a detection event names where in the request its
// rules matched, as VARIABLE or VARIABLE:key (ARGS:json.q,
// REQUEST_HEADERS:x-api-version, REQUEST_BODY), so a customer can tune an
// exclusion without guessing. Never the matched value: a key that holds or
// may hold the payload is left off.

import (
	"slices"
	"strings"

	"github.com/corazawaf/coraza/v3/types"

	"github.com/onebox-faas/faas/pkg/api"
)

// matchLocationVariables are the variables a location may name: the parts
// of the request. Variables the rules set themselves (TX, MATCHED_VAR) are
// not places in the request.
var matchLocationVariables = []string{"ARGS", "FILES", "MULTIPART_", "QUERY_STRING", "REQUEST_", "XML"}

// addMatchLocations adds a matched rule's variables to locs as locations,
// at most api.EdgeWAFMatchLocationsMax in all.
func addMatchLocations(locs []string, matched []types.MatchData) []string {
	for _, d := range matched {
		if len(locs) >= api.EdgeWAFMatchLocationsMax {
			break
		}
		loc := matchLocation(d)
		if loc != "" && !slices.Contains(locs, loc) {
			locs = append(locs, loc)
		}
	}
	return locs
}

// sortedLocations returns locs sorted, or nil when empty.
func sortedLocations(locs []string) []string {
	if len(locs) == 0 {
		return nil
	}
	slices.Sort(locs)
	return locs
}

// matchLocation renders one matched variable, or "" when it is not a part
// of the request.
func matchLocation(d types.MatchData) string {
	name := d.Variable().Name()
	if !slices.ContainsFunc(matchLocationVariables, func(p string) bool { return strings.HasPrefix(name, p) }) {
		return ""
	}
	key := d.Key()
	// A *_NAMES variable's value is its key: the matched text itself.
	if key == "" || strings.HasSuffix(name, "_NAMES") || !safeLocationKey(key) ||
		d.Value() == key {
		return name
	}
	if name == "REQUEST_HEADERS" {
		// Header names are case-insensitive; one name, one location.
		key = strings.ToLower(key)
	}
	return name + ":" + key
}

// safeLocationKey reports whether a key is short and made only of
// characters field names use. Anything else may be attack text, and the
// location then names the variable alone.
func safeLocationKey(key string) bool {
	if len(key) > api.EdgeWAFMatchLocationKeyMaxBytes {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("._-[]/@", c) >= 0:
		default:
			return false
		}
	}
	return true
}
