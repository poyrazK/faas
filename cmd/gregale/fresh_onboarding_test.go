package main_test

import (
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// The fresh onboarding test of 2027-01-01: a new account on the Free plan,
// from signup to a second deploy.

func TestFreshSignupIsToldToVerifyItsEmailFirst(t *testing.T) {
	deadline := time.Now().Add(24 * time.Hour)
	for name, tc := range map[string]struct {
		account api.AccountResponse
		verify  bool
	}{
		"unverified": {api.AccountResponse{Email: "new@example.test", Plan: "free", EmailVerificationGraceEndsAt: &deadline}, true},
		"verified":   {api.AccountResponse{Email: "new@example.test", Plan: "free", EmailVerified: true}, false},
		"not said":   {api.AccountResponse{Email: "new@example.test", Plan: "free"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			clearCapabilityReleaseAll(t)
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("FAAS_TOKEN", "")
			main.SetFakeKeyring(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/v1/account" {
					_ = json.NewEncoder(w).Encode(tc.account)
					return
				}
				_, _ = w.Write([]byte("[]"))
			}))
			defer server.Close()
			stdout, _, restore := main.SwapIO(t)
			defer restore()
			if code := main.FinalizeLogin(context.Background(), main.NewClient(server.URL, ""), main.TestAPIKey('a'), "", tc.account); code != 0 {
				t.Fatalf("code = %d", code)
			}
			out := stdout.String()
			verify, start := strings.Index(out, "account email verify"), strings.LastIndex(out, " start\n")
			if start < 0 || (verify >= 0) != tc.verify || verify > start {
				t.Fatalf("verify at %d, start at %d, want verify first = %v:\n%s", verify, start, tc.verify, out)
			}
		})
	}
}

func TestSourceDirectoryArgumentKeepsLaterFlags(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		args []string
		path string
		dry  bool
		left int
	}{
		"directory":             {[]string{dir}, dir, false, 0},
		"flags after it":        {[]string{dir, "--dry-run"}, dir, true, 0},
		"flags before it":       {[]string{"--dry-run", dir}, dir, true, 0},
		"no argument":           {nil, ".", false, 0},
		"a file is refused":     {[]string{file, "--dry-run"}, ".", false, 2},
		"a slug is refused":     {[]string{"my-app", "--dry-run"}, ".", false, 2},
		"two arguments refused": {[]string{dir, "extra"}, ".", false, 2},
		"trailing argument":     {[]string{dir, "--dry-run", "extra"}, dir, true, 1},
		"source already named":  {[]string{"--path", "other", dir}, "other", false, 1},
	} {
		t.Run(name, func(t *testing.T) {
			fs := flag.NewFlagSet("deploy", flag.ContinueOnError)
			path, dry := fs.String("path", ".", ""), fs.Bool("dry-run", false, "")
			if err := fs.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			if err := main.AcceptSourceDirArgument(fs); err != nil {
				t.Fatal(err)
			}
			if *path != tc.path || *dry != tc.dry || fs.NArg() != tc.left {
				t.Fatalf("path=%q dry-run=%v left=%v, want %q %v %d", *path, *dry, fs.Args(), tc.path, tc.dry, tc.left)
			}
		})
	}
}

func TestNodeToolchainWarningNamesThePlanThatCannotHoldIt(t *testing.T) {
	pkg := func(body string) fstest.MapFS { return fstest.MapFS{"package.json": {Data: []byte(body)}} }
	node22, node24 := pkg(`{"engines":{"node":"22"}}`), pkg(`{"engines":{"node":"24"}}`)
	free, _ := api.LimitsFor(api.PlanFree)
	hobby, _ := api.LimitsFor(api.PlanHobby)
	if got := main.NodeToolchainWarning(node22, "free", free.AppLayerMaxMB); !strings.Contains(got, `Node "22"`) || !strings.Contains(got, "Declare Node 24") || !strings.Contains(got, "free plan's 256 MB") {
		t.Fatalf("Node 22 on Free = %q", got)
	}
	for name, got := range map[string]string{
		"Node 24 on Free":       main.NodeToolchainWarning(node24, "free", free.AppLayerMaxMB),
		"no version on Free":    main.NodeToolchainWarning(pkg(`{}`), "free", free.AppLayerMaxMB),
		"Node 22 on Hobby":      main.NodeToolchainWarning(node22, "hobby", hobby.AppLayerMaxMB),
		"Python with an .nvmrc": main.NodeToolchainWarning(fstest.MapFS{".nvmrc": {Data: []byte("22")}, "requirements.txt": {Data: []byte("flask")}}, "free", free.AppLayerMaxMB),
		"plan that is unknown":  main.NodeToolchainWarning(node22, "", 0),
	} {
		if got != "" {
			t.Errorf("%s warned: %q", name, got)
		}
	}
}

// `deploy ./a --path ./b` must not ship b without a word.
func TestSourceNamedTwiceIsRefused(t *testing.T) {
	dir := t.TempDir()
	for name, tc := range map[string]struct {
		rest    []string
		refused bool
	}{
		"another path": {[]string{"--path", "other"}, true},
		"same path":    {[]string{"--path", dir}, false},
		"an image":     {[]string{"--image", "ghcr.io/acme/api"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			_, stderr, restore := main.SwapIO(t)
			defer restore()
			fs := flag.NewFlagSet("deploy", flag.ContinueOnError)
			fs.String("path", ".", "")
			fs.String("image", "", "")
			if err := fs.Parse(append([]string{dir}, tc.rest...)); err != nil {
				t.Fatal(err)
			}
			err := main.AcceptSourceDirArgument(fs)
			if (err != nil) != tc.refused || strings.Contains(stderr(), "named twice") != tc.refused {
				t.Fatalf("err = %v, stderr = %q, want refused = %v", err, stderr(), tc.refused)
			}
		})
	}
}

// `deploy --app my-app` names an app by mistake, as other commands spell it. A
// folder of that name must not become the source.
func TestBareNameAfterAShapeFlagIsNotTheSource(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("my-app", 0o750); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		args []string
		path string
	}{
		"--app name":       {[]string{"--app", "my-app"}, "."},
		"--project name":   {[]string{"--project", "my-app"}, "."},
		"--app directory":  {[]string{"--app", "./my-app"}, "./my-app"},
		"name alone":       {[]string{"my-app"}, "my-app"},
		"name after --yes": {[]string{"--yes", "my-app"}, "my-app"},
	} {
		t.Run(name, func(t *testing.T) {
			fs := flag.NewFlagSet("deploy", flag.ContinueOnError)
			path := fs.String("path", ".", "")
			for _, b := range []string{"app", "function", "project", "yes"} {
				fs.Bool(b, false, "")
			}
			if err := fs.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			if err := main.AcceptSourceDirArgument(fs); err != nil || *path != tc.path {
				t.Fatalf("path = %q, err = %v, want %q", *path, err, tc.path)
			}
		})
	}
}

func TestCanceledRequestIsNotAnOutage(t *testing.T) {
	if p := main.TransportProblem(context.Canceled); p.Title != "Canceled" {
		t.Errorf("canceled title = %q", p.Title)
	}
	if p := main.TransportProblem(context.DeadlineExceeded); p.Title != "Could not reach Gregale" {
		t.Errorf("timeout title = %q", p.Title)
	}
}
