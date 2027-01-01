package main

// Bringing home the commits a handed-off task made (ADR-20261227143703,
// "Bringing it back"). They come as a Git bundle and go to a branch of their
// own. The checked-out branch, the index and the remotes are not touched, and
// a branch that holds something else is never moved.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// How the sandbox's commits came back.
const (
	sandboxCommitsNone      = "none"      // nothing this repository lacks
	sandboxCommitsReturned  = "returned"  // Branch holds them
	sandboxCommitsUnrelated = "unrelated" // that repository did not start from this one
	sandboxCommitsFailed    = "failed"    // they are still only in the sandbox
)

// sandboxHandoffCommits reports the commits' way back.
type sandboxHandoffCommits struct {
	Status string `json:"status"`
	Branch string `json:"branch,omitempty"`
	Head   string `json:"head,omitempty"`
	// Count is how many commits the sandbox made on its checked-out branch,
	// Others how many only its other branches hold, which stay there.
	Count  int    `json:"count,omitempty"`
	Others int    `json:"other_commits,omitempty"`
	Reason string `json:"reason,omitempty"`
	// ahead: the branch continues the commit checked out here.
	ahead bool
	// known: the branch held them before this.
	known bool
}

// sandboxHandoffBundleScript bundles what HEAD has beyond the last synced
// commit, in parts. It answers the parts, HEAD's new commits and those only
// other branches hold; or none, or unrelated. $1 staging directory, $2 the
// repository, $3 the last synced commit, $4 the largest size, $5 a part's.
const sandboxHandoffBundleScript = `set -e
umask 077
staged=$1 dir=$2 base=$3 max=$4 part=$5
cd -- "$dir" 2>/dev/null || { echo none; exit 0; }
if [ ! -e .git ] || ! command -v git >/dev/null || ! git rev-parse -q --verify 'HEAD^{commit}' >/dev/null; then echo none; exit 0; fi
if [ -z "$base" ] || ! git cat-file -e "$base^{commit}" 2>/dev/null; then echo unrelated; exit 0; fi
count=$(git rev-list --count HEAD --not "$base")
others=$(git rev-list --count --branches --not HEAD "$base")
if [ "$count" = 0 ]; then echo "0 0 $others"; exit 0; fi
mkdir -p -- "$staged"
git bundle create -q "$staged/bundle" HEAD --not "$base"
size=$(($(wc -c < "$staged/bundle")))
if [ "$size" -gt "$max" ]; then echo "they are $size bytes as a bundle, over the limit of $max" >&2; exit 3; fi
split -b "$part" -a 5 "$staged/bundle" "$staged/part-"
rm -f -- "$staged/bundle"
echo "$(($(ls "$staged" | wc -l))) $count $others"
`

// returnSandboxHandoffCommits brings the sandbox's commits into a branch
// here. A failure is part of the answer: files and conversation still come.
func returnSandboxHandoffCommits(ctx context.Context, client *Client, record sandboxHandoffRecord) sandboxHandoffCommits {
	out, err := fetchSandboxHandoffCommits(ctx, client, record)
	if err != nil {
		out.Status, out.Branch, out.Reason = sandboxCommitsFailed, "", gitFirstLine(err.Error())
	}
	return out
}

func fetchSandboxHandoffCommits(ctx context.Context, client *Client, record sandboxHandoffRecord) (sandboxHandoffCommits, error) {
	out := sandboxHandoffCommits{Status: sandboxCommitsNone}
	base := ""
	local, workdir := record.synced()
	repo, isRepo := openLocalGitRepo(local)
	if isRepo {
		rel, _ := sandboxproto.WorkspacePath("/workspace", workdir)
		_, synced := loadSandboxSyncBase(record.SandboxID, local, rel)
		base = synced.GitHead
	}
	connection, err := openSandboxSessionNoResume(ctx, client, record.SandboxID)
	if err != nil {
		return out, err
	}
	session := connection.session
	staging := path.Join("/workspace", wsync.StagingPrefix+"handoff-"+uuid.NewString())
	defer func() {
		_, _ = sandboxGitExec(context.WithoutCancel(ctx), client, session, `rm -rf -- "$1"`, staging)
	}()
	res, err := sandboxGitExec(ctx, client, session, sandboxHandoffBundleScript, staging, workdir, base,
		strconv.Itoa(sandboxSyncBundleMaxBytes), strconv.Itoa(sandboxHandoffPartBytes))
	if err != nil {
		return out, err
	}
	switch answer := strings.TrimSpace(res.Stdout); answer {
	case sandboxCommitsNone, sandboxCommitsUnrelated:
		out.Status = answer
		return out, nil
	}
	var parts int
	if _, err := fmt.Sscanf(res.Stdout, "%d %d %d", &parts, &out.Count, &out.Others); err != nil || min(parts, out.Count, out.Others) < 0 {
		return out, errors.New("the sandbox gave an unexpected answer")
	}
	if out.Count == 0 {
		return out, nil
	}
	bundle, err := os.CreateTemp("", "gregale-handoff-*.bundle")
	if err != nil {
		return out, err
	}
	defer func() {
		_ = bundle.Close()
		_ = os.Remove(bundle.Name())
	}()
	n, err := io.Copy(bundle, io.LimitReader(readSandboxHandoffParts(ctx, client, session, staging, parts), sandboxSyncBundleMaxBytes+1))
	if err == nil {
		err = bundle.Close()
	}
	if err != nil {
		return out, err
	}
	if n > sandboxSyncBundleMaxBytes {
		return out, fmt.Errorf("they are over %s as a bundle", sandboxSessionBytes(sandboxSyncBundleMaxBytes))
	}
	return out, repo.takeSandboxCommits(bundle.Name(), record.SandboxID, base, &out)
}

// readSandboxHandoffParts reads the staged parts as one stream.
func readSandboxHandoffParts(ctx context.Context, client *Client, session api.Sandbox, staging string, count int) *sandboxHandoffPartReader {
	return &sandboxHandoffPartReader{count: count, read: func(n int) (data []byte, err error) {
		data, _, err = client.ReadSandboxFile(ctx, session.ID, session.Token, path.Join(staging, sandboxHandoffPartName(n)), int64(sandboxHandoffPartBytes))
		return data, err
	}}
}

// sandboxHandoffPartName is the name split gives part n with -a 5: part-aaaaa,
// part-aaaab and on. The sandbox's BusyBox split has no numeric suffixes.
func sandboxHandoffPartName(n int) string {
	suffix := []byte("aaaaa")
	for i := len(suffix) - 1; i >= 0; i-- {
		suffix[i] += byte(n % 26)
		n /= 26
	}
	return "part-" + string(suffix)
}

// takeSandboxCommits puts the bundle's HEAD on a branch named after the
// session. The bundle is untrusted: Git checks its objects and that their
// history is complete before any ref names them.
func (r localGitRepo) takeSandboxCommits(bundle, sandboxID, base string, out *sandboxHandoffCommits) error {
	incoming := "refs/gregale/handoff/" + sandboxID
	defer func() { _, _ = r.git("update-ref", "-d", incoming) }()
	if _, err := r.git("-c", "fetch.fsckObjects=true", "fetch", "-q", "--no-tags", "--no-prune", "--no-recurse-submodules",
		"--no-write-fetch-head", "--no-auto-maintenance", bundle, "+HEAD:"+incoming); err != nil {
		return err
	}
	head, err := r.git("rev-parse", "--verify", "-q", incoming+"^{commit}")
	if err != nil || !sandboxSyncCommit.MatchString(head) {
		return errors.New("the bundle holds no commit")
	}
	// The sandbox's own count is only its word.
	count, err := r.git("rev-list", "--count", head, "--not", base)
	if err != nil {
		return err
	}
	if out.Count, err = strconv.Atoi(count); err != nil {
		return err
	}
	out.Head = head
	if r.contains("HEAD", head) {
		return nil // taken over already, by a merge for example
	}
	if out.Branch, out.known, err = r.placeSandboxCommits("gregale/"+sandboxID, head); err != nil {
		return err
	}
	out.Status, out.ahead = sandboxCommitsReturned, r.contains(head, "HEAD")
	return nil
}

// placeSandboxCommits makes branch hold head, or, when that would drop
// commits or move a branch that is checked out, makes another one. known
// says the branch held head already.
func (r localGitRepo) placeSandboxCommits(branch, head string) (at string, known bool, err error) {
	old, _ := r.git("rev-parse", "--verify", "-q", "refs/heads/"+branch)
	switch {
	case old == "":
	case r.contains(old, head):
		return branch, true, nil
	case !r.contains(head, old) || r.checkedOut(branch):
		branch, old = branch+"-"+head[:12], ""
		if at, _ := r.git("rev-parse", "--verify", "-q", "refs/heads/"+branch); at != "" && r.contains(at, head) {
			return branch, true, nil
		}
	}
	// With the expected old value, a branch someone moves meanwhile stays.
	_, err = r.git("update-ref", "-m", "gregale: commits from sandbox", "refs/heads/"+branch, head, old)
	return branch, false, err
}

// contains answers whether commit is in the history of rev.
func (r localGitRepo) contains(rev, commit string) bool {
	_, err := r.git("merge-base", "--is-ancestor", commit, rev)
	return err == nil
}

// checkedOut answers whether a worktree has branch checked out, or might.
func (r localGitRepo) checkedOut(branch string) bool {
	list, err := r.git("worktree", "list", "--porcelain")
	return err != nil || strings.Contains(list+"\n", "\nbranch refs/heads/"+branch+"\n")
}

// staysThere answers whether the sandbox holds commits that did not come.
func (c sandboxHandoffCommits) staysThere() bool {
	return c.Status == sandboxCommitsFailed || c.Status == sandboxCommitsUnrelated || c.Others > 0
}

// saySandboxHandoffCommits: filesCame says the working tree already holds
// what the commits hold.
func saySandboxHandoffCommits(w io.Writer, local string, c sandboxHandoffCommits, filesCame bool) {
	say := func(format string, args ...any) { _, _ = fmt.Fprintf(w, format+"\n", args...) }
	dir := recoveryArgument(local)
	switch c.Status {
	case sandboxCommitsUnrelated:
		say("The sandbox's Git repository did not start from yours, so its commits stay there.")
	case sandboxCommitsReturned:
		say("The sandbox's commits (%d) are on branch %s. Your own branch is unchanged.\n  See them:  git -C %s log HEAD..%s", c.Count, c.Branch, dir, c.Branch)
		if c.ahead && filesCame {
			say("  Take them into your branch, keeping your files as they are (it unstages what you staged):\n    git -C %s reset %s", dir, c.Branch)
		}
	}
	if c.Others > 0 {
		say("Other branches in the sandbox hold %d more commit(s). They stay there.", c.Others)
	}
}
