package journeys

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func testPostgresSchemaArtifactFetch(t *testing.T, tg *target, source, pin, approvedPath, proposedPath string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the GitHub CLI fixture uses a POSIX executable")
	}
	root := t.TempDir()
	const commit = "1111111111111111111111111111111111111111"
	env := []string{
		"PATH=" + root + string(os.PathListSeparator) + os.Getenv("PATH"),
		"GITHUB_REPOSITORY=example-org/shop", "GITHUB_REPOSITORY_ID=999", "GITHUB_RUN_ID=12345", "GITHUB_RUN_ATTEMPT=2",
		"GITHUB_SHA=" + commit, "GITHUB_WORKFLOW_REF=example-org/shop/.github/workflows/review.yml@refs/heads/main",
	}
	const fakeGitHub = `#!/bin/sh
set -eu
[ "$#" = 4 ] && [ "$1" = api ] && [ "$2" = --hostname ] && [ "$3" = github.com ]
[ "${FAAS_TOKEN+x}" != x ]
case "$4" in
  repos/example-org/shop/actions/runs/12345/attempts/2) file=run.json ;;
  repos/example-org/shop/actions/artifacts/333) file=artifact.json ;;
  repos/example-org/shop/actions/artifacts/333/zip) file=handoff.zip ;;
  *) exit 99 ;;
esac
[ -f "$file" ] || { echo 'private-fixture-github-error' >&2; exit 1; }
cat "$file"
`
	write := func(name string, data []byte, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), data, mode); err != nil {
			t.Fatal(err)
		}
	}
	write("gh", []byte(fakeGitHub), 0700)
	write("run.json", []byte(fmt.Sprintf(`{"id":12345,"run_attempt":2,"head_sha":%q,"path":".github/workflows/review.yml","status":"in_progress","repository":{"id":999,"full_name":"example-org/shop"}}`, commit)), 0600)
	archive := zipPostgresSchemaHandoff(t, source, "")
	write("handoff.zip", archive, 0600)
	metadata := func(artifactID int, expired bool, body []byte) []byte {
		return []byte(fmt.Sprintf(`{"id":%d,"expired":%t,"size_in_bytes":%d,"digest":"sha256:%x","workflow_run":{"id":12345,"repository_id":999,"head_sha":%q}}`,
			artifactID, expired, len(body), sha256.Sum256(body), commit))
	}
	write("artifact.json", metadata(333, false, archive), 0600)
	receiptPath := filepath.Join(root, "artifact-receipt.json")
	prepared := tg.execInEnv(t, "", root, "", env, time.Minute, "postgres", "schema", "handoff", "prepare",
		"--artifact-id", "333", "--handoff-sha256", pin, "--out", receiptPath, "--json")
	if prepared.exit != 0 || !bytes.Contains(prepared.stdout, []byte(pin)) {
		t.Fatalf("prepare artifact receipt: exit=%d stdout=%s stderr=%s", prepared.exit, prepared.stdout, prepared.stderr)
	}
	fetch := func(t *testing.T, out string) cliResult {
		t.Helper()
		return tg.execInEnv(t, "fixture-gregale-token", root, "", env, time.Minute, "postgres", "schema", "handoff", "fetch",
			"--receipt", receiptPath, "--out", out, "--json")
	}
	output := filepath.Join(root, "fetched handoff")
	fetched := fetch(t, output)
	var result struct {
		Code         string
		ActionInputs map[string]string `json:"action_inputs"`
	}
	if fetched.exit != 0 || json.Unmarshal(fetched.stdout, &result) != nil || result.Code != "handoff_artifact_verified" ||
		result.ActionInputs["handoff-dir"] != output || result.ActionInputs["expected-handoff-sha256"] != pin ||
		strings.Contains(string(fetched.stdout), "private_after_marker") {
		t.Fatalf("fetch artifact: exit=%d stdout=%s stderr=%s", fetched.exit, fetched.stdout, fetched.stderr)
	}
	verified := tg.exec(t, "", root, time.Minute, "postgres", "schema", "review", "--handoff", output,
		"--expected-handoff-sha256", pin, "--manifest", approvedPath, "--proposed-manifest", proposedPath, "--json")
	if verified.exit != 0 || !bytes.Contains(verified.stdout, []byte(`"proposal_verified"`)) {
		t.Fatalf("review fetched evidence: exit=%d stdout=%s stderr=%s", verified.exit, verified.stdout, verified.stderr)
	}
	for _, tc := range []struct {
		name, code string
		configure  func()
	}{
		{"artifact expired", "handoff_artifact_expired", func() { write("artifact.json", metadata(333, true, archive), 0600) }},
		{"artifact identity moved", "handoff_artifact_identity_mismatch", func() { write("artifact.json", metadata(334, false, archive), 0600) }},
		{"artifact unavailable", "handoff_artifact_unavailable", func() {
			write("artifact.json", metadata(333, false, archive), 0600)
			_ = os.Remove(filepath.Join(root, "handoff.zip"))
		}},
		{"wrong archive digest", "handoff_artifact_invalid", func() {
			write("artifact.json", metadata(333, false, []byte("other")), 0600)
			write("handoff.zip", archive, 0600)
		}},
		{"archive file differs from receipt", "handoff_file_mismatch", func() {
			changed := zipPostgresSchemaHandoff(t, source, "candidate/review.json")
			write("artifact.json", metadata(333, false, changed), 0600)
			write("handoff.zip", changed, 0600)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.configure()
			out := filepath.Join(t.TempDir(), "received")
			result := fetch(t, out)
			if result.exit == 0 || result.problemCode() != tc.code || strings.Contains(string(result.stderr), "private-fixture-github-error") {
				t.Fatalf("fetch: exit=%d stdout=%s stderr=%s", result.exit, result.stdout, result.stderr)
			}
			if _, err := os.Lstat(out); !os.IsNotExist(err) {
				t.Fatalf("failed fetch published a directory: %v", err)
			}
		})
	}
}

func zipPostgresSchemaHandoff(t *testing.T, source, change string) []byte {
	t.Helper()
	var body bytes.Buffer
	writer := zip.NewWriter(&body)
	root := os.DirFS(source)
	err := fs.WalkDir(root, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		if entry.IsDir() {
			_, err := writer.Create(name + "/")
			return err
		}
		data, err := fs.ReadFile(root, name)
		if err != nil {
			return err
		}
		if name == change {
			data = append(data, '\n')
		}
		file, err := writer.Create(name)
		if err != nil {
			return err
		}
		_, err = file.Write(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes()
}
