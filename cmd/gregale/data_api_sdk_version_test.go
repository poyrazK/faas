package main

import (
	"encoding/json"
	"os"
	"testing"
)

// The CLI installs dataAPISDKVersion from npm by default, so it must be the
// version sdk/data publishes.
func TestDataAPISDKVersionMatchesPackage(t *testing.T) {
	raw, err := os.ReadFile("../../sdk/data/package.json")
	if err != nil {
		t.Fatal(err)
	}
	var pkg struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil {
		t.Fatal(err)
	}
	if pkg.Name != "@gregale/data" || pkg.Version != dataAPISDKVersion {
		t.Fatalf("sdk/data is %s@%s; dataAPISDKVersion is %s", pkg.Name, pkg.Version, dataAPISDKVersion)
	}
}

func TestDefaultDataAPISDKVersionOnlyWithoutASource(t *testing.T) {
	for _, tc := range []struct{ bundle, version, want string }{
		{"", "", dataAPISDKVersion},
		{"", "0.2.0", "0.2.0"},
		{"/approved/data-api-bundle.json", "", ""},
	} {
		got := tc.version
		defaultDataAPISDKVersion(tc.bundle, &got)
		if got != tc.want {
			t.Fatalf("bundle=%q version=%q: got %q want %q", tc.bundle, tc.version, got, tc.want)
		}
	}
}
