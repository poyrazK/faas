package main_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

func TestWarnIgnoredFunctionConfig(t *testing.T) {
	for _, tc := range []struct {
		name, file, source, handler string
		want                        []string
	}{
		{"python concurrency", "handler.py", "config = {\"concurrency\": 4}\n", "handler.handler",
			[]string{"handler.py", "concurrency", "gregale app shop --function-concurrency N"}},
		{"node cron, same runtime", "handler.js", "export const config = { runtime: \"node24\", cron: \"0 8 * * *\" };\n", "handler.handler",
			[]string{"handler.js", "apply: cron."}},
		{"another runtime", "handler.js", "export const config = { runtime: \"node22\" };\n", "handler.handler", []string{"apply: runtime."}},
		{"only the same runtime", "handler.js", "export const config = { runtime: \"node24\" };\n", "handler.handler", nil},
		{"no config", "handler.py", "def handler(event, ctx):\n    return {}\n", "handler.handler", nil},
		{"another file's config", "other.py", "config = {\"concurrency\": 4}\n", "handler.handler", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.source), 0o600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			main.WarnIgnoredFunctionConfig(&out, dir, "shop", "node24", tc.handler)
			if tc.want == nil && out.Len() > 0 {
				t.Fatalf("warned: %s", out.String())
			}
			for _, want := range tc.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("warning %q does not say %q", out.String(), want)
				}
			}
		})
	}
}

func TestDeployKeepsTheProfileItStartedWith(t *testing.T) {
	main.SetupConnectionProfiles(t)
	unpin := main.PinActiveProfile()
	cfg, err := main.LoadCLIConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.ActiveProfile = "staging" // another terminal runs `config profile use staging`
	if err := main.SaveCLIConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if got, base := main.CurrentProfile(), main.ApiBase(); got != "default" || base != "https://default.example" {
		t.Errorf("mid-deploy connection = %s %s, want the one it started with", got, base)
	}
	unpin()
	if got, base := main.CurrentProfile(), main.ApiBase(); got != "staging" || base != "https://staging.example" {
		t.Errorf("next command's connection = %s %s, want staging", got, base)
	}
}
