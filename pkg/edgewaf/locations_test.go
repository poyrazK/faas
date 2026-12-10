package edgewaf

import (
	"slices"
	"strings"
	"testing"

	"github.com/corazawaf/coraza/v3/types"
	"github.com/corazawaf/coraza/v3/types/variables"

	"github.com/onebox-faas/faas/pkg/api"
)

type fakeMatchData struct {
	v          variables.RuleVariable
	key, value string
}

func (d fakeMatchData) Variable() variables.RuleVariable { return d.v }
func (d fakeMatchData) Key() string                      { return d.key }
func (d fakeMatchData) Value() string                    { return d.value }
func (d fakeMatchData) Message() string                  { return "" }
func (d fakeMatchData) Data() string                     { return "" }
func (d fakeMatchData) ChainLevel() int                  { return 0 }

// ADR-831 amendment 27: a location names the variable and, when it is a
// plain field name, the key. Never the value, and never a key that may be
// attack text.
func TestMatchLocation(t *testing.T) {
	for name, tc := range map[string]struct {
		d    fakeMatchData
		want string
	}{
		"arg":                 {fakeMatchData{variables.Args, "q", "1' OR 1=1--"}, "ARGS:q"},
		"json arg":            {fakeMatchData{variables.ArgsPost, "json.user.name", "<script>"}, "ARGS_POST:json.user.name"},
		"header":              {fakeMatchData{variables.RequestHeaders, "X-Api-Version", "${jndi:ldap://x/a}"}, "REQUEST_HEADERS:x-api-version"},
		"body, no key":        {fakeMatchData{variables.RequestBody, "", "${jndi:ldap://x/a}"}, "REQUEST_BODY"},
		"uri":                 {fakeMatchData{variables.RequestURI, "", "/?q=x"}, "REQUEST_URI"},
		"names: key is value": {fakeMatchData{variables.ArgsNames, "${jndi:ldap://x/a}", "${jndi:ldap://x/a}"}, "ARGS_NAMES"},
		"header names":        {fakeMatchData{variables.RequestHeadersNames, "x-evil", "x-evil"}, "REQUEST_HEADERS_NAMES"},
		"key is the value":    {fakeMatchData{variables.Args, "b", "b"}, "ARGS"},
		"short value in key":  {fakeMatchData{variables.Args, "k1", "1"}, "ARGS:k1"},
		"key not a name":      {fakeMatchData{variables.Args, "json.${jndi:x}", "1"}, "ARGS"},
		"key with a space":    {fakeMatchData{variables.RequestCookies, "a b", "1"}, "REQUEST_COOKIES"},
		"key too long":        {fakeMatchData{variables.Args, strings.Repeat("k", api.EdgeWAFMatchLocationKeyMaxBytes+1), "1"}, "ARGS"},
		"key at the bound":    {fakeMatchData{variables.Args, strings.Repeat("k", api.EdgeWAFMatchLocationKeyMaxBytes), "1"}, "ARGS:" + strings.Repeat("k", api.EdgeWAFMatchLocationKeyMaxBytes)},
		"file field":          {fakeMatchData{variables.Files, "upload", "${jndi:x}.txt"}, "FILES:upload"},
		"rule's own TX":       {fakeMatchData{variables.TX, "anomaly_score", "5"}, ""},
		"matched var":         {fakeMatchData{variables.MatchedVar, "", "x"}, ""},
	} {
		if got := matchLocation(tc.d); got != tc.want {
			t.Errorf("%s: location = %q, want %q", name, got, tc.want)
		}
	}
}

// The emergency engine names where each rule matched; the matched value is
// never part of it.
func TestEmergencyMatchLocations(t *testing.T) {
	e, err := CompileEmergency(api.EdgeWAFEmergencyRuleSet{Rules: []api.EdgeWAFEmergencyRule{
		emergencyRule("GM-0001", api.EdgeWAFEmergencyModeBlock, jndiRule),
	}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Check(emergencySample(map[string]string{"X-Api-Version": "${jndi:ldap://x/a}"}, "/", ""), nil)
	if err != nil || len(got) != 1 {
		t.Fatalf("matches = %+v, %v", got, err)
	}
	if !slices.Contains(got[0].Locations, "REQUEST_HEADERS:x-api-version") {
		t.Errorf("locations = %q, want REQUEST_HEADERS:x-api-version", got[0].Locations)
	}
	for _, l := range got[0].Locations {
		if strings.Contains(l, "jndi") {
			t.Errorf("location %q holds the payload", l)
		}
	}
}

// At most api.EdgeWAFMatchLocationsMax locations, distinct; variables that
// are not request parts add none.
func TestMatchLocationsBounded(t *testing.T) {
	var matched []types.MatchData
	for i := range 20 {
		matched = append(matched, fakeMatchData{variables.Args, "k" + strings.Repeat("x", i), "v"},
			fakeMatchData{variables.Args, "k", "v"}, fakeMatchData{variables.TX, "score", "5"})
	}
	locs := addMatchLocations(nil, matched)
	if len(locs) != api.EdgeWAFMatchLocationsMax || slices.Contains(locs, "") {
		t.Fatalf("locations = %q", locs)
	}
	if got := sortedLocations(addMatchLocations(nil, matched[2:3])); got != nil {
		t.Errorf("TX only = %q, want nil", got)
	}
	if got := sortedLocations([]string{"REQUEST_URI", "ARGS:q"}); !slices.Equal(got, []string{"ARGS:q", "REQUEST_URI"}) {
		t.Errorf("sorted = %q", got)
	}
}
