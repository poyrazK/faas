package main

// A handed-off repository whose origin the sandbox cannot fetch (a private
// one, or none) sends its last commit from here (ADR-20261227143703
// amendment 4), so that the sandbox's commits continue a commit this
// repository has and can come back.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// sandboxHandoffSnapshotMaxBytes is a variable for tests.
var sandboxHandoffSnapshotMaxBytes = api.SandboxHandoffSnapshotMaxBytes

// sandboxHandoffSnapshotScript checks out commit $4 from the pack staged in
// parts under $2 into the empty directory $1, as sandboxGitFetchScript does
// from origin $3 (which may be empty), and cleans up the same way. The
// commit's parents were not sent, so it is marked shallow.
const sandboxHandoffSnapshotScript = sandboxGitLineEndings + `set -e
dir=$1 staged=$2 url=$3 commit=$4
ok=
own=
cleanup() {
  rm -rf -- "$staged"
  if [ -z "$ok" ] && [ -n "$own" ]; then find . -mindepth 1 -maxdepth 1 ! -name lost+found -exec rm -rf -- {} +; fi
}
trap cleanup EXIT
mkdir -p -- "$dir"
cd -- "$dir"
if [ -n "$(find . -mindepth 1 -maxdepth 1 ! -name lost+found ! -name "${staged##*/}")" ]; then echo "the directory is not empty" >&2; exit 3; fi
command -v git >/dev/null || { echo "git is not installed in the sandbox" >&2; exit 4; }
own=1
git init -q .
: > .git/gregale-sync-fetch
line_endings "$5" "$6"
printf '%s\n' /lost+found/ '` + wsync.StagingPrefix + `*' >> .git/info/exclude
cat -- "$staged"/part-* | git index-pack --stdin >/dev/null
rm -rf -- "$staged"
echo "$commit" > .git/shallow
[ -z "$url" ] || git remote add origin "$url"
git -c advice.detachedHead=false checkout -q --detach "$commit"
git rev-parse HEAD
rm -f .git/gregale-sync-fetch
ok=1
`

// sendSandboxGitSnapshot puts the local HEAD, without its history, into the
// empty sandbox directory rel. It answers the commit, or a note on why it did
// not; ran says the sandbox's directory may have changed.
func sendSandboxGitSnapshot(ctx context.Context, client *Client, session api.Sandbox, rel string, repo localGitRepo, matcher *wsync.Matcher) (commit, note string, ran bool) {
	head := repo.head()
	if head == "" {
		return "", "the local repository has no commits", false
	}
	skipped, err := repo.ignoredFile(ctx, head, matcher)
	if err != nil {
		return "", "could not read the last commit (" + gitFirstLine(err.Error()) + ")", false
	}
	if skipped != "" {
		return "", fmt.Sprintf("the last commit holds %q, which your ignore files keep out of the sandbox, so the commit was not sent", skipped), false
	}
	pack, err := os.CreateTemp("", "gregale-handoff-*.pack")
	if err != nil {
		return "", err.Error(), false
	}
	defer func() {
		_ = pack.Close()
		_ = os.Remove(pack.Name())
	}()
	size, err := repo.packCommit(ctx, head, pack)
	if err != nil {
		return "", "could not pack the last commit (" + gitFirstLine(err.Error()) + ")", false
	}
	_, _ = fmt.Fprintf(osStderr, "Sending commit %s (%s)...\n", head[:12], sandboxSessionBytes(size))
	dir := sandboxWorkspaceDir(rel)
	staging := path.Join("/workspace", wsync.StagingPrefix+"handoff-"+uuid.NewString())
	if err := sendSandboxHandoffParts(ctx, client, session, staging, io.NewSectionReader(pack, 0, size)); err != nil {
		return "", "could not send the last commit (" + gitFirstLine(err.Error()) + ")", true
	}
	autocrlf, eol := repo.lineEndings()
	res, err := sandboxGitExec(ctx, client, session, sandboxHandoffSnapshotScript, dir, staging, repo.origin, head, autocrlf, eol)
	if err != nil {
		cleanup := context.WithoutCancel(ctx)
		_, _ = sandboxGitExec(cleanup, client, session, sandboxGitFetchCleanupScript, dir)
		_, _ = sandboxGitExec(cleanup, client, session, `rm -rf -- "$1"`, staging)
		return "", "the sandbox could not read the last commit (" + gitFirstLine(err.Error()) + ")", true
	}
	if strings.TrimSpace(res.Stdout) != head {
		return "", "the sandbox checked out another commit", true
	}
	return head, "", true
}

// sendSandboxHandoffParts writes data to staging in parts.
func sendSandboxHandoffParts(ctx context.Context, client *Client, session api.Sandbox, staging string, data io.Reader) error {
	parts := newSandboxHandoffParts(ctx, client, session, staging)
	_, err := io.Copy(parts, data)
	if err == nil {
		err = parts.flush()
	}
	if err != nil {
		_, _ = sandboxGitExec(context.WithoutCancel(ctx), client, session, `rm -rf -- "$1"`, staging)
	}
	return err
}

// ignoredFile answers a file of commit that sync would skip, if any. Origin's
// own files may include such a one; what leaves this computer must not.
func (r localGitRepo) ignoredFile(ctx context.Context, commit string, matcher *wsync.Matcher) (string, error) {
	var out bytes.Buffer
	if err := r.stream(ctx, nil, &out, "ls-tree", "-r", "-z", "--name-only", commit); err != nil {
		return "", err
	}
	kept := matcher.Walk()
	for name := range strings.SplitSeq(strings.TrimSuffix(out.String(), "\x00"), "\x00") {
		if name != "" && kept.Ignored(name, false) {
			return name, nil
		}
	}
	return "", nil
}

// packCommit writes commit and its files, without its parents, to w.
func (r localGitRepo) packCommit(ctx context.Context, commit string, w io.Writer) (int64, error) {
	out := &sandboxHandoffPack{w: w}
	err := r.stream(ctx, strings.NewReader("--shallow "+commit+"\n"+commit+"\n"), out, "pack-objects", "--revs", "--stdout", "-q")
	if out.over {
		return 0, fmt.Errorf("it is over %s", sandboxSessionBytes(sandboxHandoffSnapshotMaxBytes))
	}
	return out.n, err
}

// sandboxHandoffPack stops a pack that grows over the limit.
type sandboxHandoffPack struct {
	w    io.Writer
	n    int64
	over bool
}

func (p *sandboxHandoffPack) Write(data []byte) (int, error) {
	if p.over = p.n+int64(len(data)) > sandboxHandoffSnapshotMaxBytes; p.over {
		return 0, errors.New("over the limit")
	}
	n, err := p.w.Write(data)
	p.n += int64(n)
	return n, err
}

// stream runs git with its output, which may be large or binary, in out.
func (r localGitRepo) stream(ctx context.Context, in io.Reader, out io.Writer, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, sandboxSyncGitTimeoutMillis*time.Millisecond)
	defer cancel()
	var said bytes.Buffer
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = r.dir, in, out, &said
	cmd.WaitDelay = gitPipeWaitDelay
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	err := cmd.Run()
	if msg := strings.TrimSpace(said.String()); err != nil && msg != "" {
		return errors.New(msg)
	}
	return err
}
