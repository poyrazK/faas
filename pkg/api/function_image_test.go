package api

import (
	"strings"
	"testing"
)

func TestFunctionImageCommandsPerRuntime(t *testing.T) {
	image := &FunctionImage{Packages: []string{"ffmpeg", "libpq5=17.2-1"}, Run: []string{"echo 'hi'"}}
	for runtime, install := range map[string]string{
		"node24": "apt-get update && ", "python312": "apt-get update && ",
		"node22": "apk add --no-cache ffmpeg libpq5=17.2-1", "python313": "apk add ", "go124-alpine": "apk add ",
	} {
		got, err := image.Commands(runtime)
		if err != nil {
			t.Fatalf("%s: %v", runtime, err)
		}
		if len(got) != 2 || !strings.HasPrefix(got[0], install) || got[1] != "echo 'hi'" {
			t.Errorf("%s commands = %q", runtime, got)
		}
	}
}

func TestFunctionImageValidate(t *testing.T) {
	many := make([]string, FunctionImageMaxPackages+1)
	for i := range many {
		many[i] = "curl"
	}
	for name, tc := range map[string]struct {
		image   *FunctionImage
		runtime string
		want    string
	}{
		"nil":              {nil, "go124", ""},
		"empty":            {&FunctionImage{}, "go124", ""},
		"runtime unknown":  {&FunctionImage{Packages: []string{"curl"}}, "", ""},
		"c++ library":      {&FunctionImage{Packages: []string{"libstdc++6"}}, "node24", ""},
		"minimal base":     {&FunctionImage{Run: []string{"true"}}, "go124", "minimal base"},
		"option":           {&FunctionImage{Packages: []string{"--allow-untrusted"}}, "node22", "not a package name"},
		"shell":            {&FunctionImage{Packages: []string{"curl;id"}}, "node22", "not a package name"},
		"two in one":       {&FunctionImage{Packages: []string{"curl git"}}, "node22", "not a package name"},
		"too many":         {&FunctionImage{Packages: many}, "node22", "FunctionImageMaxPackages"},
		"blank command":    {&FunctionImage{Run: []string{" "}}, "node22", "is empty"},
		"oversize command": {&FunctionImage{Run: []string{strings.Repeat("a", FunctionImageCommandMaxBytes+1)}}, "node22", "FunctionImageCommandMaxBytes"},
	} {
		err := tc.image.Validate(tc.runtime)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

func TestFunctionImageDigestAndEquality(t *testing.T) {
	var none *FunctionImage
	a := &FunctionImage{Packages: []string{"curl"}}
	b := &FunctionImage{Run: []string{"curl"}}
	if none.SHA256() != "" || (&FunctionImage{}).SHA256() != "" || a.SHA256() == b.SHA256() || len(a.SHA256()) != 64 {
		t.Fatalf("digests: %q %q %q", none.SHA256(), a.SHA256(), b.SHA256())
	}
	if !none.Equal(&FunctionImage{}) || a.Equal(b) || a.Equal(nil) || !a.Equal(&FunctionImage{Packages: []string{"curl"}}) {
		t.Fatal("equality ignores a field or tells nil from empty")
	}
}
