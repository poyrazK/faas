package sharedruntime

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReleaseNpxBins(t *testing.T) {
	for _, tc := range []struct {
		name    string
		command []string
		want    []string
	}{
		{"npx shell", []string{"npx prisma migrate deploy"}, []string{"prisma"}},
		{"npx argv", []string{"npx", "prisma", "migrate", "deploy"}, []string{"prisma"}},
		{"quiet flag", []string{"npx -y drizzle-kit migrate"}, []string{"drizzle-kit"}},
		{"two uses", []string{"npx prisma migrate deploy && npx tsx seed.ts && npx prisma db seed"}, []string{"prisma", "tsx"}},
		{"sh -c argv", []string{"sh", "-c", "cd db && npx knex migrate:latest"}, []string{"knex"}},
		{"env wrapper", []string{"/usr/bin/env", "NODE_ENV=production", "npx", "prisma", "migrate", "deploy"}, []string{"prisma"}},
		{"npm too", []string{"npx prisma generate && npm run migrate"}, nil},
		{"versioned", []string{"npx prisma@6 migrate deploy"}, nil},
		{"scoped", []string{"npx @mikro-orm/cli migration:up"}, nil},
		{"package flag", []string{"npx -p tsx tsx migrate.ts"}, nil},
		{"bare npx", []string{"npx"}, nil},
		{"no npx", []string{"node migrate.js"}, nil},
	} {
		got, ok := ReleaseNpxBins(tc.command)
		if ok != (tc.want != nil) || !slices.Equal(got, tc.want) {
			t.Errorf("%s: ReleaseNpxBins(%q) = %q, %v; want %q", tc.name, tc.command, got, ok, tc.want)
		}
	}
}

// The shim runs the nearest installed binary with its arguments and refuses
// what npx would download.
func TestNpxShim(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	shim := filepath.Join(dir, "npx")
	if err := os.WriteFile(shim, []byte(NpxShim), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "app", "node_modules", ".bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "prisma"), []byte("#!/bin/sh\necho \"prisma $*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "app", "db")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		ok   bool
		out  string
	}{
		{[]string{"prisma", "migrate", "deploy"}, true, "prisma migrate deploy"},
		{[]string{"--yes", "prisma", "db seed"}, true, "prisma db seed"},
		{[]string{"tsx", "seed.ts"}, false, "not installed"},
		{[]string{"prisma@6", "migrate"}, false, "ships without npm"},
		{[]string{"-p", "tsx", "tsx"}, false, "not available"},
	} {
		cmd := exec.Command(sh, append([]string{shim}, tc.args...)...)
		cmd.Dir = sub
		out, err := cmd.CombinedOutput()
		if (err == nil) != tc.ok || !strings.Contains(string(out), tc.out) {
			t.Errorf("npx %q = %v %q; want ok=%v containing %q", tc.args, err, out, tc.ok, tc.out)
		}
	}
}

func TestReleaseNeedsPackageManager(t *testing.T) {
	for _, tc := range []struct {
		name    string
		runtime string
		command []string
		shell   bool
		want    bool
	}{
		{"no release", "node24", nil, false, false},
		{"npm shell", "node24", []string{"npm run migrate"}, true, true},
		{"npm later in script", "node24", []string{"cd db && npm run migrate"}, true, true},
		{"npx in subshell", "node24", []string{"(npx prisma migrate deploy)"}, true, true},
		{"node script", "node24", []string{"node tasks-migrate.js apply"}, true, false},
		{"local bin", "node24", []string{"prisma migrate deploy"}, true, false},
		{"npm argv", "node24", []string{"/usr/local/bin/npm", "run", "migrate"}, false, true},
		{"node argv", "node24", []string{"node", "migrate.js"}, false, false},
		{"sh -c argv", "node24", []string{"sh", "-c", "npm run migrate"}, false, true},
		{"env wrapper argv", "node24", []string{"/usr/bin/env", "NODE_ENV=production", "npx", "prisma", "migrate", "deploy"}, false, true},
		{"word containing npm", "node24", []string{"./npm-migrate.sh"}, true, false},
		{"python uv", "python313", []string{"uv run alembic upgrade head"}, true, true},
		{"python direct", "python313", []string{"python -m alembic upgrade head"}, true, false},
		{"npm on python runtime", "python313", []string{"npm run x"}, true, false},
	} {
		if got := ReleaseNeedsPackageManager(tc.runtime, tc.command, tc.shell); got != tc.want {
			t.Errorf("%s: ReleaseNeedsPackageManager(%q, %q, %v) = %v, want %v", tc.name, tc.runtime, tc.command, tc.shell, got, tc.want)
		}
	}
}
