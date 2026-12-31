package main

// The git fast path for `gregale sandbox session sync` (ADR-20261218140941
// slice 5, decision 3). .git is never synced. Instead, on a first sync of a
// repository's top level into an empty sandbox directory, the sandbox
// fetches from origin the commit the local HEAD shares with its upstream
// (a shallow fetch, so a large repository arrives at origin's speed, not
// the uplink's), and sync then sends only what differs from it: local
// commits' changes and the working tree's. After each sync, local commits
// the sandbox lacks travel as a git bundle and the sandbox's branch and
// index move to the local HEAD, so `git status` and `git log` there match
// here. Anything the fast path cannot do (no origin, origin unreachable
// from the sandbox, no git there) falls back to the plain sync.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

const (
	// sandboxSyncGitTimeoutMillis bounds one git step in the sandbox.
	sandboxSyncGitTimeoutMillis = 120_000
	// sandboxSyncBundleMaxBytes caps the local commits sent as a bundle.
	sandboxSyncBundleMaxBytes = 32 << 20
)

var sandboxSyncCommit = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// sandboxSyncGit is the report's git part.
type sandboxSyncGit struct {
	// Fetched is the commit the sandbox fetched from origin.
	Fetched string `json:"fetched,omitempty"`
	// Sent is the commit a handoff sent because the sandbox could not
	// fetch from origin.
	Sent string `json:"sent,omitempty"`
	// Head is the commit the sandbox's HEAD was moved to, Branch its branch.
	Head   string `json:"head,omitempty"`
	Branch string `json:"branch,omitempty"`
	// Note says why the fast path or the HEAD move did not run.
	Note string `json:"note,omitempty"`
}

// localGitRepo is a local directory that is a repository's top level.
type localGitRepo struct {
	dir    string
	origin string
}

// openLocalGitRepo answers the repository whose top level is dir, or false.
func openLocalGitRepo(dir string) (localGitRepo, bool) {
	top, err := runGitCmd(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return localGitRepo{}, false
	}
	a, errA := filepath.EvalSymlinks(strings.TrimSpace(top))
	b, errB := filepath.EvalSymlinks(dir)
	if errA != nil || errB != nil || a != b {
		return localGitRepo{}, false
	}
	origin, err := gitRemoteOrigin(dir)
	if err != nil || origin == "" {
		return localGitRepo{dir: dir}, true
	}
	return localGitRepo{dir: dir, origin: sandboxFetchURL(origin)}, true
}

// sandboxFetchURL is the URL the sandbox fetches origin from: GitHub
// over HTTPS for any GitHub form, other URLs without their credentials.
func sandboxFetchURL(origin string) string {
	if owner, repo, err := parseGitRemoteURL(origin); err == nil && owner != "" {
		return "https://github.com/" + owner + "/" + repo + ".git"
	}
	if u, err := url.Parse(origin); err == nil && u.Scheme != "" {
		u.User = nil
		return u.String()
	}
	return origin
}

func (r localGitRepo) git(args ...string) (string, error) {
	out, err := runGitCmd(r.dir, args...)
	return strings.TrimSpace(out), err
}

func (r localGitRepo) head() string {
	h, err := r.git("rev-parse", "--verify", "-q", "HEAD^{commit}")
	if err != nil || !sandboxSyncCommit.MatchString(h) {
		return ""
	}
	return h
}

func (r localGitRepo) branch() string {
	b, err := r.git("symbolic-ref", "-q", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return b
}

// originBase is the newest commit of HEAD that origin holds, as far as
// the local repository knows: its merge base with the upstream, or with
// origin's default branch.
func (r localGitRepo) originBase() string {
	for _, other := range []string{"@{upstream}", "origin/HEAD"} {
		if b, err := r.git("merge-base", "HEAD", other); err == nil && sandboxSyncCommit.MatchString(b) {
			return b
		}
	}
	return ""
}

// lineEndings answers core.autocrlf and core.eol as Git reads them here, each
// "" when it is not set. The files sync as they are on this disk, so with
// core.autocrlf=true Git in the sandbox has to know that their CRLFs are not
// changes.
func (r localGitRepo) lineEndings() (autocrlf, eol string) {
	out, _ := r.git("config", "--get-regexp", `^core\.(autocrlf|eol)$`) // nothing when neither is set
	for line := range strings.Lines(out) {
		key, value, given := strings.Cut(strings.TrimSpace(line), " ")
		value = strings.ToLower(value)
		switch {
		case key == "core.autocrlf" && (!given || value == "true" || value == "yes" || value == "on" || value == "1"):
			autocrlf = "true"
		case key == "core.autocrlf" && value == "input":
			autocrlf = "input"
		case key == "core.autocrlf":
			autocrlf = "false"
		case key == "core.eol" && (value == "crlf" || value == "lf"):
			eol = value
		case key == "core.eol":
			eol = ""
		}
	}
	if eol == "" && runtime.GOOS == "windows" {
		eol = "crlf" // what the default, native, is here
	}
	return autocrlf, eol
}

// sandboxGitLineEndings defines a function for the scripts that gives the
// repository they are in the line endings lineEndings answers. Git takes a file
// whose size is not the one in its index for changed without reading it, so
// one that was checked out with other line endings stays "modified" after the
// setting is right. Writing such entries to the index again, with the content
// they have there, drops the size, and Git compares the files.
const sandboxGitLineEndings = `line_endings() {
  [ -z "$1" ] || [ "$(git config --local core.autocrlf || :)" = "$1" ] || git config core.autocrlf "$1"
  [ -z "$2" ] || [ "$(git config --local core.eol || :)" = "$2" ] || git config core.eol "$2"
  [ -z "$1$2" ] || git diff-files -z --name-only --diff-filter=M |
    xargs -0 -r git --literal-pathspecs ls-files -s -z -- | git update-index -z --index-info || :
}
`

// sandboxGitExec runs a shell script in the sandbox's workspace root.
func sandboxGitExec(ctx context.Context, client *Client, session api.Sandbox, script string, args ...string) (api.SandboxForegroundExecResult, error) {
	var res api.SandboxForegroundExecResult
	req := sandboxExecRequest{Command: append([]string{"sh", "-c", script, "sh"}, args...), Workdir: "/workspace",
		TimeoutMillis: sandboxSyncGitTimeoutMillis, MaxOutputBytes: 32 << 10}
	raw, err := client.SandboxData(ctx, session.ID, session.Token, http.MethodPost, "/exec", nil, req)
	if err != nil {
		return res, err
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return res, err
	}
	if res.ExitCode != 0 || res.TimedOut || res.Killed {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = fmt.Sprintf("exit %d", res.ExitCode)
		}
		return res, errors.New(msg)
	}
	return res, nil
}

// sandboxGitFetchScript checks out one commit of origin, shallow, into an
// empty directory; it leaves nothing behind when it cannot, a half-written
// checkout included. The marker in .git says the directory was empty when
// the fetch began, so everything in it is the fetch's own:
// sandboxGitFetchCleanupScript reads it when the script was killed (its
// timeout) before it could clean up after itself. /workspace of a persistent
// session is a file system of its own, so it always holds lost+found; Git
// is told to skip that and what sync keeps there.
const sandboxGitFetchScript = sandboxGitLineEndings + `set -e
dir=$1 url=$2 commit=$3
mkdir -p -- "$dir"
cd -- "$dir"
if [ -n "$(find . -mindepth 1 -maxdepth 1 ! -name lost+found)" ]; then echo "the directory is not empty" >&2; exit 3; fi
command -v git >/dev/null || { echo "git is not installed in the sandbox" >&2; exit 4; }
ok=
cleanup() { [ -n "$ok" ] || find . -mindepth 1 -maxdepth 1 ! -name lost+found -exec rm -rf -- {} +; }
trap cleanup EXIT
git init -q .
: > .git/gregale-sync-fetch
line_endings "$4" "$5"
printf '%s\n' /lost+found/ '` + wsync.StagingPrefix + `*' >> .git/info/exclude
if ! { git remote add origin "$url" && GIT_TERMINAL_PROMPT=0 git fetch -q --depth=1 origin "$commit" &&
       git -c advice.detachedHead=false checkout -q --detach FETCH_HEAD; }; then
  exit 5
fi
git rev-parse HEAD
rm -f .git/gregale-sync-fetch
ok=1
`

// sandboxGitFetchCleanupScript empties a directory a killed
// sandboxGitFetchScript left half checked out; it touches nothing else.
const sandboxGitFetchCleanupScript = `dir=$1
cd -- "$dir" 2>/dev/null || exit 0
[ -f .git/gregale-sync-fetch ] || exit 0
find . -mindepth 1 -maxdepth 1 ! -name lost+found -exec rm -rf -- {} +
`

// sandboxGitFastPath fetches origin's base commit into the empty sandbox
// directory rel. It answers the commit, or a note on why it did not; ran
// says the sandbox was asked to fetch, so its directory may have changed.
func sandboxGitFastPath(ctx context.Context, client *Client, session api.Sandbox, rel string, repo localGitRepo) (commit, note string, ran bool) {
	if repo.origin == "" {
		return "", "the repository has no origin", false
	}
	base := repo.originBase()
	if base == "" {
		return "", "no commit of HEAD is known to be on origin", false
	}
	_, _ = fmt.Fprintf(osStderr, "Fetching %s from origin in the sandbox...\n", base[:12])
	autocrlf, eol := repo.lineEndings()
	res, err := sandboxGitExec(ctx, client, session, sandboxGitFetchScript, sandboxWorkspaceDir(rel), repo.origin, base, autocrlf, eol)
	if err != nil {
		// A fetch killed at its timeout, or one whose connection dropped,
		// did not clean up after itself.
		_, _ = sandboxGitExec(ctx, client, session, sandboxGitFetchCleanupScript, sandboxWorkspaceDir(rel))
		return "", "the sandbox could not fetch from origin (" + gitFirstLine(err.Error()) + "); sending the whole tree", true
	}
	if strings.TrimSpace(res.Stdout) != base {
		return "", "the sandbox checked out another commit; sending the whole tree", true
	}
	return base, "", true
}

// sandboxGitMoveScript fetches a bundle of local commits (when given) and
// moves HEAD, as a branch or detached, to the local HEAD without touching
// the working tree, then resets the index to it. It refuses when that would
// drop commits the sandbox made: its HEAD is neither the one the last sync
// left nor part of the local HEAD's history. Where HEAD is there already it
// changes nothing, so what an agent has staged stays staged and a branch it
// made stays checked out. A commit older than the sandbox's shallow history
// is fetched from origin. It answers the checked-out branch.
const sandboxGitMoveScript = sandboxGitLineEndings + `set -e
dir=$1 expect=$2 head=$3 branch=$4 bundle=$5
cd -- "$dir"
cleanup() { [ -z "$bundle" ] || rm -f -- "$bundle"; }
trap cleanup EXIT
line_endings "$6" "$7"
cur=$(git rev-parse -q --verify HEAD || :)
if [ "$cur" = "$head" ] && { [ -z "$branch" ] || git symbolic-ref -q HEAD >/dev/null; }; then
  git symbolic-ref -q --short HEAD || :
  exit 0
fi
if [ -n "$bundle" ]; then
  git fetch -q -- "$bundle" HEAD
  [ "$(git rev-parse FETCH_HEAD)" = "$head" ] || { echo "the bundle holds another commit" >&2; exit 4; }
fi
if ! git cat-file -e "$head^{commit}" 2>/dev/null && ! GIT_TERMINAL_PROMPT=0 git fetch -q --depth=1 origin "$head" 2>/dev/null; then
  echo "it does not have commit $head and could not fetch it from origin" >&2; exit 4
fi
if [ "$cur" != "$expect" ] && ! git merge-base --is-ancestor "$cur" "$head" 2>/dev/null; then
  echo "the sandbox's HEAD moved since the last sync" >&2; exit 3
fi
if [ -n "$branch" ]; then
  old=$(git rev-parse -q --verify "refs/heads/$branch" || :)
  if [ -n "$old" ] && [ "$old" != "$expect" ] && ! git merge-base --is-ancestor "$old" "$head"; then
    echo "its branch $branch has commits of its own" >&2; exit 3
  fi
  git update-ref "refs/heads/$branch" "$head"
  git symbolic-ref HEAD "refs/heads/$branch"
else
  git update-ref --no-deref HEAD "$head"
fi
git reset -q
echo "$branch"
`

// moveSandboxGitHead brings the sandbox repository's HEAD to the local
// HEAD after a sync: from expect, the HEAD the last sync left there.
func moveSandboxGitHead(ctx context.Context, client *Client, session api.Sandbox, rel string, repo localGitRepo, expect string) sandboxSyncGit {
	head, branch := repo.head(), repo.branch()
	out := sandboxSyncGit{Head: expect}
	if head == "" {
		out.Note = "the local repository has no commits"
		return out
	}
	if branch != "" {
		if _, err := repo.git("check-ref-format", "--branch", branch); err != nil {
			branch = ""
		}
	}
	bundleArg := ""
	// After a reset to an older commit there is nothing to send: the sandbox
	// has that commit, or fetches it when its history starts later.
	if head != expect && !repo.contains(expect, head) {
		bundle, err := os.CreateTemp("", "gregale-sync-*.bundle")
		if err != nil {
			out.Note = err.Error()
			return out
		}
		_ = bundle.Close()
		defer func() { _ = os.Remove(bundle.Name()) }()
		if _, err := repo.git("bundle", "create", "-q", bundle.Name(), "HEAD", "--not", expect); err != nil {
			out.Note = "could not bundle the local commits (" + gitFirstLine(err.Error()) + ")"
			return out
		}
		data, err := os.ReadFile(bundle.Name())
		if err != nil || len(data) > sandboxSyncBundleMaxBytes {
			out.Note = fmt.Sprintf("the local commits are over %s as a bundle; the sandbox keeps its HEAD", sandboxSessionBytes(sandboxSyncBundleMaxBytes))
			return out
		}
		name := path.Join(sandboxWorkspaceDir(rel), wsync.StagingPrefix+"bundle-"+uuid.NewString())
		if _, err := client.WriteSandboxFile(ctx, session.ID, session.Token, name, data, false); err != nil {
			out.Note = "could not send the local commits (" + gitFirstLine(err.Error()) + ")"
			return out
		}
		bundleArg = name
	}
	autocrlf, eol := repo.lineEndings()
	res, err := sandboxGitExec(ctx, client, session, sandboxGitMoveScript, sandboxWorkspaceDir(rel), expect, head, branch, bundleArg, autocrlf, eol)
	if err != nil {
		out.Note = "the sandbox keeps its HEAD: " + gitFirstLine(err.Error())
		return out
	}
	return sandboxSyncGit{Head: head, Branch: strings.TrimSpace(res.Stdout)}
}

func sandboxWorkspaceDir(rel string) string {
	if rel == "." || rel == "" {
		return "/workspace"
	}
	return "/workspace/" + rel
}

func gitFirstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}
