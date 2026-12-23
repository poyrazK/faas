package builderd

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// A source with no app at its root fails before any build step runs, so it
// must not get build_failed's "one of your build steps exited non-zero" copy
// (2026-12-11: a GitHub repository with its app in a subfolder). It is
// build_undetected, naming the root searched and the files looked for.
func TestProcessOne_NoAppAtSourceRootIsBuildUndetected(t *testing.T) {
	tests := []struct {
		name       string
		files      []string
		sourceRoot string
		corrupt    bool // the source is not a gzip tarball
		wantCode   string
		wantError  string
		wantWhy    []string
		wantFix    []string
	}{
		{
			name:      "tarball root",
			files:     []string{"README.md", "apps/web/package.json"},
			wantCode:  api.CodeBuildUndetected,
			wantError: "found at the root of the source",
			wantWhy:   []string{"package.json, requirements.txt, pyproject.toml, Pipfile, setup.py, go.mod or Dockerfile", "the repository root"},
			wantFix:   []string{"`gregale deploy --project`", "`gregale deploy --repo <OWNER/NAME> --ref <BRANCH> --project`", "`gregale deploy --path <DIR>`", "add a Dockerfile at the root of the deployed source"},
		},
		{
			name:       "dot source root is the tarball root",
			files:      []string{"README.md"},
			sourceRoot: ".",
			wantCode:   api.CodeBuildUndetected,
			wantError:  "found at the root of the source",
			wantWhy:    []string{"the repository root"},
			wantFix:    []string{"add a Dockerfile at the root of the deployed source"},
		},
		{
			name:       "source root",
			files:      []string{"apps/web/README.md", "apps/api/package.json"},
			sourceRoot: "apps/web",
			wantCode:   api.CodeBuildUndetected,
			wantError:  `found below source root "apps/web"`,
			wantWhy:    []string{"package.json, requirements.txt, pyproject.toml, Pipfile, setup.py, go.mod or Dockerfile", `source root, "apps/web"`},
			wantFix:    []string{"`gregale deploy --project`", "for a project's root app, `gregale github setup src-app --root-dir <DIR>`", `add a Dockerfile in "apps/web"`},
		},
		{
			// A detect error that is not a missing app keeps the class's code.
			name:      "unreadable source",
			corrupt:   true,
			wantCode:  api.CodeBuildFailed,
			wantError: "framework detect: ",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "src.tar.gz")
			if tc.corrupt {
				if err := os.WriteFile(src, []byte("not a tarball"), 0o644); err != nil {
					t.Fatal(err)
				}
			} else {
				makeTarballWithName(t, src, tc.files)
			}
			store := state.NewMemStore()
			buildID, depID := seedDeploymentAtRoot(t, store, src, tc.sourceRoot)
			b := New(store, &fakeNotifier{}, nil, NewCache(t.TempDir()), NewDetector(), nil, Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))

			if _, err := b.ProcessOne(context.Background(), buildID); err == nil {
				t.Fatal("ProcessOne succeeded; want a framework detect failure")
			}
			build, _ := store.BuildByID(context.Background(), buildID)
			if build.FailureClass != state.FailureUserError {
				t.Errorf("failure_class = %s, want %s", build.FailureClass, state.FailureUserError)
			}
			dep, _ := store.DeploymentByID(context.Background(), depID)
			if dep.Status != state.DeployFailed || dep.ErrorCode != tc.wantCode {
				t.Fatalf("deployment status=%s error_code=%q, want %s %q", dep.Status, dep.ErrorCode, state.DeployFailed, tc.wantCode)
			}
			if !strings.Contains(dep.Error, tc.wantError) {
				t.Errorf("error = %q, want it to contain %q", dep.Error, tc.wantError)
			}
			if tc.wantCode != api.CodeBuildUndetected {
				return
			}
			if !strings.Contains(dep.ErrorHint, "no build step ran") {
				t.Errorf("hint = %q, want it to say no build step ran", dep.ErrorHint)
			}
			for field, text := range map[string]string{"hint": dep.ErrorHint, "why": dep.ErrorWhy, "fix": dep.ErrorFix} {
				if strings.Contains(text, "exited non-zero") || strings.Contains(text, "exited with an error") {
					t.Errorf("%s = %q has build-step-exit copy", field, text)
				}
			}
			for _, want := range tc.wantWhy {
				if !strings.Contains(dep.ErrorWhy, want) {
					t.Errorf("why = %q, want it to contain %q", dep.ErrorWhy, want)
				}
			}
			for _, want := range tc.wantFix {
				if !strings.Contains(dep.ErrorFix, want) {
					t.Errorf("fix = %q, want it to contain %q", dep.ErrorFix, want)
				}
			}
		})
	}
}

// seedDeploymentAtRoot is seedDeployment with the deployment's source root.
func seedDeploymentAtRoot(t *testing.T, store state.Store, source, sourceRoot string) (buildID, depID string) {
	t.Helper()
	ctx := context.Background()
	acct, err := store.CreateAccount(ctx, "u@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "src-app", RAMMB: 256, IdleTimeoutS: 60, MaxConcurrency: 5})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{
		AppID: app.ID, Kind: state.DeploymentKindTarball, SourcePath: source, SourceRoot: sourceRoot,
		SourceBytes: 100, LogPath: filepath.Join(t.TempDir(), "build.log"),
	})
	if err != nil {
		t.Fatal(err)
	}
	build, err := store.CreateBuild(ctx, dep.ID, state.DeploymentKindTarball, 100, dep.LogPath)
	if err != nil {
		t.Fatal(err)
	}
	return build.ID, dep.ID
}
