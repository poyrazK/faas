package main_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

func TestAuthInitLocalWiresTheProjectToAuthDev(t *testing.T) {
	t.Setenv("FAAS_APPLICATION_AUTH_ENABLED", "1")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"dependencies":{"vite":"6","react":"19"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &out
	t.Cleanup(func() { *main.OsStdout = previous })
	if code := main.Run([]string{"auth", "init", "--local", "--dir", dir}); code != 0 {
		t.Fatalf("auth init --local: exit %d\n%s", code, out.String())
	}
	env, err := os.ReadFile(filepath.Join(dir, ".env.local"))
	if err != nil || !strings.Contains(string(env), "VITE_GREGALE_AUTH_URL=http://localhost:9999") {
		t.Fatalf(".env.local: %q %v", env, err)
	}
	if !strings.Contains(out.String(), "gregale auth dev") {
		t.Errorf("next steps do not say to start gregale auth dev:\n%s", out.String())
	}
	// Another port is wired into the project and into the command it gives.
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "package.json"), []byte(`{"dependencies":{"vite":"6","react":"19"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := main.Run([]string{"auth", "init", "--local", "--port", "9998", "--dir", other}); code != 0 {
		t.Fatalf("auth init --local --port: exit %d\n%s", code, out.String())
	}
	if env, err := os.ReadFile(filepath.Join(other, ".env.local")); err != nil || !strings.Contains(string(env), "VITE_GREGALE_AUTH_URL=http://localhost:9998") {
		t.Fatalf(".env.local: %q %v", env, err)
	}
	out.Reset()
	if code := main.Run([]string{"auth", "init", "--local", "--port", "9998", "--dir", other, "--site-url", "http://localhost:5173/app?x=1&y=2"}); code != 0 {
		t.Fatalf("auth init --local --site-url: exit %d\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "--site-url 'http://localhost:5173/app?x=1&y=2'") {
		t.Errorf("the site URL is not quoted for the shell:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "gregale auth dev --port 9998") {
		t.Errorf("next steps do not start gregale auth dev on the wired port:\n%s", out.String())
	}
	for _, args := range [][]string{{"auth", "init", "--local", "--yes", "--dir", dir}, {"auth", "init", "--local", "--database", "db", "--dir", dir}, {"auth", "init", "--port", "9998", "--dir", dir}} {
		if code := main.Run(args); code == 0 {
			t.Errorf("%v: a flag that does not go with --local (or needs it) was accepted", args)
		}
	}
}

func TestAuthDevRefusesBadFlags(t *testing.T) {
	t.Setenv("FAAS_APPLICATION_AUTH_ENABLED", "1")
	for _, args := range [][]string{{"--port", "0"}, {"--org-claims", "maybe"}, {"extra"}, {"--test-code", "12"}} {
		if code := main.Run(append([]string{"auth", "dev", "--dir", t.TempDir()}, args...)); code == 0 {
			t.Errorf("auth dev %v was accepted", args)
		}
	}
}
