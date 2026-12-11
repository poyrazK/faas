package builderd

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// railpackMiseFailure is a Railpack build whose `mise install` refused a tool
// its registry lacked (production, 2026-12-10).
const railpackMiseFailure = "[build]\n" +
	"+ exec /usr/local/bin/buildctl --addr unix:///run/buildkit/buildkitd.sock build --frontend gateway.v0 --progress plain\n" +
	"#12 create mise config\n#12 DONE 0.0s\n\n" +
	"#13 install mise packages: rust\n" +
	"#13 0.126 mise WARN  failed to read lockfile /app/mise.lock (possible corruption): \n" +
	"#13 0.126    0: \x1b[91munsupported lockfile version 3; this mise supports up to version 1\x1b[0m\n" +
	"#13 0.151 mise ERROR cargo-deny not found in mise tool registry\n" +
	"#13 0.151 \n#13 0.151 Did you mean?\n#13 0.151   cargo-dist\n#13 0.151   aqua:EmbarkStudios/cargo-deny\n" +
	"#13 0.151 mise ERROR Run with --verbose or MISE_VERBOSE=1 for more information\n" +
	"#13 ERROR: process \"mise install\" did not complete successfully: exit code: 1\n" +
	"------\n > install mise packages: rust:\n" +
	"0.151 mise ERROR cargo-deny not found in mise tool registry\n0.151 \n0.151 Did you mean?\n" +
	"0.151   cargo-dist\n0.151   aqua:EmbarkStudios/cargo-deny\n" +
	"0.151 mise ERROR Run with --verbose or MISE_VERBOSE=1 for more information\n" +
	"------\n" +
	"error: failed to solve: process \"mise install\" did not complete successfully: exit code: 1\n" +
	"[buildkitd]\ngithub.com/moby/buildkit/solver/llbsolver/ops.(*ExecOp).Exec\n" +
	"time=\"2026-12-10T14:04:10Z\" level=debug msg=\"session finished: <nil>\"\n"

// dockerfileSecretFailure is a Dockerfile RUN step reading a secret mount the
// deploy did not declare; another stage's output interleaves (production,
// 2026-12-10, names replaced).
const dockerfileSecretFailure = "[build]\n" +
	"#20 [backend-build 6/7] RUN --mount=type=secret,id=private_dep_token     set -eu;     token=\"$(cat /run/secrets/private_dep_token)\";     git clone https://github.com/example/private-dep.git /dep\n" +
	"#20 0.056 cat: /run/secrets/private_dep_token: No such file or directory\n" +
	"#20 ERROR: process \"/bin/sh -c set -eu;     token=\\\"$(cat /run/secrets/private_dep_token)\\\"\" did not complete successfully: exit code: 1\n\n" +
	"#17 [frontend-build 4/6] RUN npm ci\n#17 6.877 added 52 packages\n#17 DONE 8.7s\n" +
	"------\n > [backend-build 6/7] RUN --mount=type=secret,id=private_dep_token     set -eu;     token=\"$(cat /run/secrets/private_dep_token)\";     git clone https://github.com/example/private-dep.git /dep:\n" +
	"0.056 cat: /run/secrets/private_dep_token: No such file or directory\n" +
	"------\n" +
	"error: failed to solve: process \"/bin/sh -c set -eu\" did not complete successfully: exit code: 1\n" +
	"[buildkitd]\ntime=\"2026-12-10T16:14:17Z\" level=debug msg=\"session finished\"\n"

func TestReadBuildFailure(t *testing.T) {
	tests := []struct {
		name      string
		log       string
		wantStep  string
		wantLine  string
		wantLines int
		wantHint  string
		wantFix   string
	}{
		{
			name:      "railpack mise registry miss uses buildctl's failed-step summary",
			log:       railpackMiseFailure,
			wantStep:  "install mise packages: rust",
			wantLine:  "mise ERROR cargo-deny not found in mise tool registry",
			wantLines: 5,
			wantHint:  "mise has no tool named `cargo-deny`",
			wantFix:   "write `aqua:EmbarkStudios/cargo-deny` instead of `cargo-deny` in mise.toml",
		},
		{
			name:      "undeclared Dockerfile build secret",
			log:       dockerfileSecretFailure,
			wantStep:  `[backend-build 6/7] RUN --mount=type=secret,id=private_dep_token`,
			wantLine:  "cat: /run/secrets/private_dep_token: No such file or directory",
			wantLines: 1,
			wantHint:  "the build reads secret `private_dep_token`",
			wantFix:   "      - id: private_dep_token\n",
		},
		{
			name: "required build secret BuildKit refuses before the step runs",
			log: "[build]\n#9 [build 3/4] RUN --mount=type=secret,id=NPM_TOKEN,required npm ci\n" +
				"#9 ERROR: secret NPM_TOKEN: not found\n------\n > [build 3/4] RUN --mount=type=secret,id=NPM_TOKEN,required npm ci:\n------\n" +
				"error: failed to solve: secret NPM_TOKEN: not found\n",
			wantStep: "[build 3/4] RUN --mount=type=secret,id=NPM_TOKEN,required npm ci",
			wantLine: "secret NPM_TOKEN: not found",
			wantHint: "the build reads secret `NPM_TOKEN`",
			wantFix:  "      - id: NPM_TOKEN\n",
		},
		{
			name: "no buildctl summary: the step whose progress shows ERROR",
			log: "[build]\n#7 [4/5] RUN python manage.py collectstatic --noinput\n" +
				"#7 1.20 Traceback (most recent call last):\n#7 1.20   File \"/app/manage.py\", line 3, in <module>\n" +
				"#7 1.21 ModuleNotFoundError: No module named 'django'\n" +
				"#7 ERROR: process \"/bin/sh -c python manage.py collectstatic --noinput\" did not complete successfully: exit code: 1\n",
			wantStep:  "[4/5] RUN python manage.py collectstatic --noinput",
			wantLine:  "ModuleNotFoundError: No module named 'django'",
			wantLines: 3,
		},
		{
			name:      "a failure outside BuildKit keeps the end of the build output",
			log:       "[build]\n+ /usr/local/bin/railpack prepare /build/src\n./main.go:3:2: undefined: foo\n",
			wantLine:  "./main.go:3:2: undefined: foo",
			wantLines: 1,
		},
		{
			name: "buildkitd's daemon log is never read",
			log:  "[build]\n\n[buildkitd]\nerror: failed to solve: process exited\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := readBuildFailure(tc.log)
			if !strings.HasPrefix(got.Step, tc.wantStep) || (tc.wantStep == "" && got.Step != "") {
				t.Errorf("Step = %q, want prefix %q", got.Step, tc.wantStep)
			}
			if tc.wantLine != "" && got.Line != tc.wantLine {
				t.Errorf("Line = %q, want %q", got.Line, tc.wantLine)
			}
			if tc.wantLines != 0 && len(got.Lines) != tc.wantLines {
				t.Errorf("Lines = %q, want %d lines", got.Lines, tc.wantLines)
			}
			if (tc.wantHint == "" && got.Hint != "") || !strings.Contains(got.Hint, tc.wantHint) {
				t.Errorf("Hint = %q, want it to contain %q", got.Hint, tc.wantHint)
			}
			if !strings.Contains(got.Fix, tc.wantFix) {
				t.Errorf("Fix = %q, want it to contain %q", got.Fix, tc.wantFix)
			}
			for _, line := range got.Lines {
				if strings.Contains(line, "\x1b") || strings.HasPrefix(line, "0.151 ") {
					t.Errorf("line %q keeps an ANSI escape or BuildKit's elapsed time", line)
				}
			}
		})
	}
}

func TestReadBuildFailureReasonWithoutSummary(t *testing.T) {
	got := readBuildFailure("[build]\n#9 [build 3/4] RUN --mount=type=secret,id=NPM_TOKEN,required npm ci\n" +
		"#9 ERROR: secret NPM_TOKEN: not found\n")
	if got.Line != "secret NPM_TOKEN: not found" || !strings.Contains(got.Hint, "`NPM_TOKEN`") {
		t.Fatalf("Line/Hint = %q / %q, want BuildKit's reason and the build-secret hint", got.Line, got.Hint)
	}
}

func TestBuildFailureDetailMessage(t *testing.T) {
	long := buildFailureDetail{Step: "[backend-build 6/7] RUN " + strings.Repeat("x", 200), Line: "boom"}
	msg := long.message()
	if !strings.HasPrefix(msg, `step "[backend-build 6/7] RUN xxx`) || !strings.HasSuffix(msg, `…" failed: boom`) {
		t.Fatalf("message = %q, want a shortened step and the line", msg)
	}
	if got := (buildFailureDetail{Line: "./main.go:3:2: undefined: foo"}).message(); got != "./main.go:3:2: undefined: foo" {
		t.Fatalf("message without a step = %q", got)
	}
	if got := (buildFailureDetail{}).message(); got != "" {
		t.Fatalf("empty detail message = %q", got)
	}
}

func TestBuildFailureDetailRelevantLogs(t *testing.T) {
	d := readBuildFailure(railpackMiseFailure)
	logs := d.relevantLogs(time.Date(2026, 12, 10, 14, 4, 10, 0, time.UTC))
	if len(logs) != len(d.Lines) {
		t.Fatalf("relevant logs = %d, want %d", len(logs), len(d.Lines))
	}
	errors := 0
	for _, l := range logs {
		if l.Timestamp != "2026-12-10T14:04:10Z" || l.Source != "build" || len(l.Message) > buildFailureLineBytes {
			t.Errorf("relevant log %+v", l)
		}
		if l.Level == "error" {
			errors++
			if l.Message != d.Line {
				t.Errorf("error-level log %q, want the telling line %q", l.Message, d.Line)
			}
		}
	}
	if errors != 1 {
		t.Errorf("error-level logs = %d, want 1", errors)
	}
	if (buildFailureDetail{}).relevantLogs(time.Now()) != nil {
		t.Error("an empty detail should attach no relevant logs")
	}
}

func TestTidyBuildOutputCapsLines(t *testing.T) {
	var lines []string
	for i := 0; i < 30; i++ {
		lines = append(lines, strings.Repeat("é", 400)+string(rune('a'+i%26)))
	}
	got := tidyBuildOutput(lines)
	if len(got) != buildFailureMaxLines {
		t.Fatalf("kept %d lines, want %d", len(got), buildFailureMaxLines)
	}
	for _, line := range got {
		if len(line) > buildFailureLineBytes || !strings.HasSuffix(line, "é") {
			t.Fatalf("line of %d bytes not cut on a rune boundary", len(line))
		}
	}
}

// TestProcessOne_BuildFailureNamesStep: a failed build's deployment row says
// which step failed and why, carries the step's output as relevant logs, and
// a proven cause replaces the generic build_failed guidance.
func TestProcessOne_BuildFailureNamesStep(t *testing.T) {
	store := state.NewMemStore()
	src := filepath.Join(t.TempDir(), "src.tar.gz")
	makeTarballWithName(t, src, []string{"package.json"})
	buildID, depID, _ := seedDeployment(t, store, src)
	fvm := &fakeVM{out: BuildOutcome{OCIImage: "/dev/null", ExitCode: 1, FailureClass: "FailureUserError", LogTail: dockerfileSecretFailure}}
	b := New(store, &fakeNotifier{}, fvm, NewCache(t.TempDir()), NewDetector(), nil, Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	if _, err := b.ProcessOne(context.Background(), buildID); err == nil {
		t.Fatal("expected error on non-zero VM exit")
	}
	dep, _ := store.DeploymentByID(context.Background(), depID)
	if dep.ErrorCode != api.CodeBuildFailed {
		t.Errorf("error_code = %q, want %q", dep.ErrorCode, api.CodeBuildFailed)
	}
	want := `build exited 1: step "[backend-build 6/7] RUN --mount=type=secret,id=private_dep_token set -eu; token…" failed: cat: /run/secrets/private_dep_token: No such file or directory`
	if dep.Error != want {
		t.Errorf("error = %q\nwant      %q", dep.Error, want)
	}
	if !strings.Contains(dep.ErrorHint, "`private_dep_token`") || !strings.Contains(dep.ErrorFix, "build:\n    secrets:") {
		t.Errorf("hint/fix = %q / %q, want the build-secret guidance", dep.ErrorHint, dep.ErrorFix)
	}
	if len(dep.ErrorRelevantLogs) != 1 || dep.ErrorRelevantLogs[0].Level != "error" {
		t.Errorf("relevant logs = %+v, want the failing line at level error", dep.ErrorRelevantLogs)
	}
}
