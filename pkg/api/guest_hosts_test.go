// adr: 20261208090000
package api

import (
	"strings"
	"testing"
)

func TestValidateGuestHostname(t *testing.T) {
	for _, ok := range []string{"", "api", "api-1", "api.internal", strings.Repeat("a", 63)} {
		if err := ValidateGuestHostname(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"-api", "api-", "a_b", "a..b", "has space", strings.Repeat("a", 65)} {
		if err := ValidateGuestHostname(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestValidateHostEntries(t *testing.T) {
	good := []HostEntry{{Host: "db.internal", IP: "203.0.113.7"}, {Host: "v6", IP: "2001:db8::1"}}
	if err := ValidateHostEntries(good); err != nil {
		t.Fatal(err)
	}
	for name, entries := range map[string][]HostEntry{
		"bad host":      {{Host: "a b", IP: "203.0.113.7"}},
		"bad ip":        {{Host: "a", IP: "host-gateway"}},
		"zone":          {{Host: "a", IP: "fe80::1%eth0"}},
		"non-canonical": {{Host: "a", IP: "2001:DB8::1"}},
		"too many":      make([]HostEntry, ExtraHostsMax+1),
	} {
		if err := ValidateHostEntries(entries); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if !EqualHostEntries(good, CloneHostEntries(good)) || EqualHostEntries(good, good[:1]) {
		t.Fatal("EqualHostEntries")
	}
}
