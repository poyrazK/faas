package main_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

func TestDataAPIMoveRefusesBadArguments(t *testing.T) {
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FAAS_API", "http://127.0.0.1:1")
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	t.Setenv("GREGALE_MOVE_SOURCE_URL", "postgres://u:p@127.0.0.1:1/db")
	for _, args := range [][]string{
		{"move", "supabase"},
		{"move", "firebase", "shop-data"},
		{"move", "supabase", "Shop Data"},
		{"move", "supabase", "shop-data", "--verify", "--since", "state.json"},
		{"move", "postgres", "shop-data", "--migration-app", "Bad App"},
		{"move", "postgres", "shop-data", "--db-url-env", ""},
		{"move", "supabase", "shop-data", "--storage"},
		{"move", "postgres", "shop-data", "--storage", "--project", "abcdefghijklmnopqrst"},
		{"move", "supabase", "shop-data", "--storage", "--project", "abcdefghijklmnopqrst", "--verify"},
	} {
		if code := main.CmdDataAPI(args); code == 0 {
			t.Errorf("%v was accepted", args)
		}
	}
}

// The source URL comes only from the environment, and its password never
// appears in an error.
func TestDataAPIMoveKeepsTheSourceURLOutOfErrors(t *testing.T) {
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FAAS_API", "http://127.0.0.1:1")
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	t.Setenv("GREGALE_MOVE_SOURCE_URL", "")
	stderr := captureMoveStderr(t, func() {
		if code := main.CmdDataAPI([]string{"move", "supabase", "shop-data"}); code == 0 {
			t.Error("a move without a source URL was accepted")
		}
	})
	if !strings.Contains(stderr, "GREGALE_MOVE_SOURCE_URL") {
		t.Errorf("stderr %q does not name the variable", stderr)
	}
	t.Setenv("SOURCE_DB", "postgres://admin:hunter2-secret@127.0.0.1:1/db?sslmode=disable&connect_timeout=1")
	stderr = captureMoveStderr(t, func() {
		if code := main.CmdDataAPI([]string{"move", "postgres", "shop-data", "--db-url-env", "SOURCE_DB"}); code == 0 {
			t.Error("an unreachable source was accepted")
		}
	})
	if strings.Contains(stderr, "hunter2") {
		t.Errorf("stderr leaks the source password: %q", stderr)
	}
}

// A second copy into the same API is refused: its objects already exist.
func TestDataAPIMoveRefusesASecondCopy(t *testing.T) {
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FAAS_API", "http://127.0.0.1:1")
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, "gregale-move-shop-data-default.json"), []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GREGALE_MOVE_SOURCE_URL", "postgres://u:p@127.0.0.1:1/db?connect_timeout=1")
	stderr := captureMoveStderr(t, func() {
		if code := main.CmdDataAPI([]string{"move", "supabase", "shop-data"}); code == 0 {
			t.Error("a second copy was accepted")
		}
	})
	if !strings.Contains(stderr, "already records a move") {
		t.Errorf("stderr = %q", stderr)
	}
}

func captureMoveStderr(t *testing.T, fn func()) string {
	t.Helper()
	var stderr bytes.Buffer
	previous := *main.OsStderr
	*main.OsStderr = &stderr
	defer func() { *main.OsStderr = previous }()
	fn()
	return stderr.String()
}

// A storage move with failed files is not done, so a script must not
// switch traffic on it.
func TestDataAPIMoveStorageFailuresExitNonZero(t *testing.T) {
	_, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.DataAPIMoveStorageExit(0); code != 0 {
		t.Fatalf("clean storage move exit %d", code)
	}
	if code := main.DataAPIMoveStorageExit(2); code == 0 {
		t.Fatal("a storage move with failed files exited 0")
	}
}

// The service-role key travels in clear text only to this machine.
func TestDataAPIMoveProjectURLs(t *testing.T) {
	for project, ok := range map[string]bool{
		"abcdefghijklmnopqrst":             true,
		"https://supabase.example.com/":    true,
		"http://localhost:54321":           true,
		"http://127.0.0.1:54321":           true,
		"http://[::1]:54321":               true,
		"http://localhost.example.net":     false,
		"http://127.0.0.1.example.net":     false,
		"http://supabase.example.com":      false,
		"https://user:pw@supabase.example": false,
		"ftp://localhost":                  false,
	} {
		if _, err := main.SupabaseStorageURL(project); (err == nil) != ok {
			t.Errorf("%s: accepted=%v, want %v", project, err == nil, ok)
		}
	}
}

// A top-up that left changed tables unmerged has not caught up.
func TestDataAPIMoveTopUpUnmergedExitNonZero(t *testing.T) {
	out, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.DataAPIMoveTopUpExit(0); code != 0 || !strings.Contains(out.String(), "Nothing changed") {
		t.Fatalf("clean top-up exit %d: %s", code, out.String())
	}
	if code := main.DataAPIMoveTopUpExit(1); code == 0 || !strings.Contains(out.String(), "Nothing merged") {
		t.Fatalf("an unmerged table exited %d: %s", code, out.String())
	}
}

func TestDataAPIMoveNextFlags(t *testing.T) {
	for _, c := range []struct {
		args         []string
		again, state string
	}{
		{[]string{"supabase", "shop-data"}, "", ""},
		{[]string{"supabase", "shop-data", "--scope", "staging"}, " --env staging", ""},
		{[]string{"postgres", "shop-data", "--db-url-env", "OLD_DB", "--migration-app", "shop", "--state", "move.json"}, " --db-url-env OLD_DB --migration-app shop", " --state move.json"},
	} {
		again, state := main.DataAPIMoveNextFlags(c.args...)
		if again != c.again || state != c.state {
			t.Errorf("%v: got (%q, %q), want (%q, %q)", c.args, again, state, c.again, c.state)
		}
	}
}
