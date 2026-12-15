package main_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFlagsInit(t *testing.T) {
	tests := []struct {
		name     string
		files    []string
		args     []string
		existing bool
		wantCode int
		wantOut  []string
		created  bool
	}{
		{name: "node by default, creates the flag", args: []string{"init"}, created: true,
			wantOut: []string{"Created new-feature", "process.env.GREGALE_API_URL", "flags.boolean('new-feature'", "gregale flag rollout set new-feature 10", "'@gregale/sdk-node/flags'"}},
		{name: "go detected", files: []string{"go.mod"}, args: []string{"init", "checkout-v2"}, created: true,
			wantOut: []string{"Created checkout-v2", `os.Getenv("GREGALE_API_URL")`, `"checkout-v2"`, `"github.com/gregale-dev/gregale-go/flags"`, "flags.NewGregaleFlags("}},
		{name: "python detected, existing flag kept", files: []string{"requirements.txt"}, args: []string{"init", "new-feature"}, existing: true,
			wantOut: []string{"already exists", `os.environ["GREGALE_API_URL"]`}},
		{name: "no-create prints only", args: []string{"init", "--no-create", "--lang", "python"}, wantOut: []string{"from gregale.flags import"}},
		{name: "unknown language", args: []string{"init", "--lang", "ruby"}, wantCode: 1},
		{name: "invalid key", args: []string{"init", "Bad Key"}, wantCode: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, f := range tt.files {
				if err := os.WriteFile(filepath.Join(dir, f), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			t.Chdir(dir)
			api := &fakeFlagsAPI{}
			if tt.existing {
				if code, _ := runFlagsCLI(t, api, "create", "new-feature"); code != 0 {
					t.Fatal("seed create")
				}
			}
			puts := api.puts
			code, out := runFlagsCLI(t, api, tt.args...)
			if code != tt.wantCode {
				t.Fatalf("code %d, out %q", code, out)
			}
			for _, want := range tt.wantOut {
				if !strings.Contains(out, want) {
					t.Fatalf("output lacks %q:\n%s", want, out)
				}
			}
			if gotCreated := api.puts > puts; gotCreated != tt.created {
				t.Fatalf("created = %v, want %v", gotCreated, tt.created)
			}
		})
	}
}
