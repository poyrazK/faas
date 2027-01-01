package main

// `gregale sandbox handoff pull` (ADR-20261227143703 slice 2): bring a
// handed-off task back. The files come with the sandbox's sync, its commits
// on a branch of their own. The
// conversation replaces this computer's copy only when nobody went on with
// it here; otherwise it is saved beside it under a new ID.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/wsync"
)

const sandboxHandoffPullUsage = "usage: gregale sandbox handoff pull <id>"

// How a conversation came back.
const (
	sandboxHandoffUnchanged = "unchanged" // no turn was made in the sandbox
	sandboxHandoffReplaced  = "replaced"  // it took the place of the local copy
	sandboxHandoffRestored  = "restored"  // the local copy was gone
	sandboxHandoffCopied    = "copied"    // saved beside the local copy
	sandboxHandoffMissing   = "missing"   // the sandbox no longer has it
)

// sandboxHandoffReturn reports the conversation's way back.
type sandboxHandoffReturn struct {
	Status string `json:"status"`
	// Conversation is the ID to resume here.
	Conversation string `json:"conversation,omitempty"`
	File         string `json:"file,omitempty"`
	// Reason says why it was saved as a copy.
	Reason string `json:"reason,omitempty"`
	// KeptAs names the replaced local copy, for undo. WroteHere: it held
	// more than was sent.
	KeptAs    string `json:"kept_as,omitempty"`
	WroteHere bool   `json:"wrote_here,omitempty"`
	// Others counts newer conversations in the sandbox, which stay there.
	Others int `json:"other_conversations,omitempty"`
}

type sandboxHandoffPullReport struct {
	SandboxID    string                 `json:"sandbox_id"`
	Files        *sandboxSyncReport     `json:"files,omitempty"`
	Commits      *sandboxHandoffCommits `json:"commits,omitempty"`
	Conversation *sandboxHandoffReturn  `json:"conversation,omitempty"`
}

func cmdSandboxHandoffPull(args []string) int {
	fs := newFlagSet("sandbox handoff pull", flag.ContinueOnError)
	flags, positional := splitArgsForFlags(args)
	if err := fs.Parse(flags); err != nil || rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, sandboxHandoffPullUsage, "sandbox-handoff")
		return 1
	}
	id, err := uuid.Parse(positional[0])
	if err != nil {
		return printErr("Invalid sandbox handoff options", errors.New("the sandbox session ID must be a UUID"))
	}
	record, err := loadSandboxHandoff(id.String())
	if err != nil {
		return printErr("Could not find the handoff", err)
	}
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(sandboxSyncContext(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	terminal, err := runningSandboxHandoffTerminal(ctx, client, record, nil)
	if err != nil {
		return printErr("Could not reach the sandbox session", err)
	}
	if terminal != nil {
		_, _ = fmt.Fprintln(osStderr, "Claude Code is still open there. What it does from now on does not come back; run this again for that.")
	}
	return pullSandboxHandoff(ctx, client, record)
}

// pullSandboxHandoff brings the files, the commits and the conversation. None
// waits for another: a file conflict must not keep the conversation there.
func pullSandboxHandoff(ctx context.Context, client *Client, record sandboxHandoffRecord) int {
	report := sandboxHandoffPullReport{SandboxID: record.SandboxID}
	local, workdir := record.synced()
	rel, _ := sandboxproto.WorkspacePath("/workspace", workdir)
	var files sandboxSyncReport
	code := runSandboxSync(ctx, client, sandboxSyncOptions{ID: record.SandboxID, Local: local, Rel: rel, Direction: wsync.DirectionPull,
		OnConflict: wsync.OnConflictFail, Git: true, Brief: true, Quiet: jsonOutput, Report: &files})
	if ctx.Err() != nil {
		return max(code, 1)
	}
	if code == 0 {
		report.Files = &files
	} else {
		_, _ = fmt.Fprintf(osStderr, "The files did not come back. To settle that:  gregale sandbox session sync %s %s --to %s\n", record.SandboxID, recoveryArgument(local), recoveryArgument(workdir))
	}
	commits := returnSandboxHandoffCommits(ctx, client, record)
	if ctx.Err() != nil {
		return max(code, 1)
	}
	report.Commits = &commits
	if commits.Status == sandboxCommitsFailed {
		code = 1
		_, _ = fmt.Fprintf(osStderr, "The sandbox's commits did not come back: %s. They are still in the sandbox.\n", commits.Reason)
	}
	if !jsonOutput {
		saySandboxHandoffCommits(osStdout, local, commits, report.Files != nil)
	}
	returned, err := returnSandboxHandoffConversation(ctx, client, record)
	if err != nil {
		return printErr("Could not bring the conversation back", err)
	}
	report.Conversation = &returned
	if returned.Status == sandboxHandoffMissing {
		code = 1
	}
	if jsonOutput {
		return max(code, writeJSONStdout(report))
	}
	saySandboxHandoffReturn(record, returned)
	return code
}

func returnSandboxHandoffConversation(ctx context.Context, client *Client, record sandboxHandoffRecord) (sandboxHandoffReturn, error) {
	connection, err := openSandboxSessionNoResume(ctx, client, record.SandboxID)
	if err != nil {
		return sandboxHandoffReturn{}, err
	}
	dir, err := claudeReturnDir(record)
	if err != nil {
		return sandboxHandoffReturn{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return sandboxHandoffReturn{}, err
	}
	// Beside its destination, so that putting it there is one rename. Claude
	// Code lists only *.jsonl files.
	incoming, err := os.CreateTemp(dir, ".gregale-*.tmp")
	if err != nil {
		return sandboxHandoffReturn{}, err
	}
	defer func() {
		_ = incoming.Close()
		_ = os.Remove(incoming.Name())
	}()
	others, found, err := fetchClaudeConversation(ctx, client, connection.session, record, incoming)
	if err != nil || !found {
		return sandboxHandoffReturn{Status: sandboxHandoffMissing}, err
	}
	there, err := checkReturnedConversation(incoming, record)
	if err != nil {
		return sandboxHandoffReturn{}, err
	}
	returned, err := placeReturnedConversation(incoming, there, dir, &record)
	returned.Others = others
	if err != nil || returned.Status == sandboxHandoffUnchanged {
		return returned, err
	}
	// The next pull, and an attach that has to send it again, start from here.
	if err := saveSandboxHandoff(record); err != nil {
		_, _ = fmt.Fprintf(osStderr, "Could not remember that the conversation came back (%v). The next pull saves a copy.\n", err)
	}
	return returned, nil
}

// placeReturnedConversation puts the checked file where Claude Code finds it
// from the handoff's directory, and moves record on to it.
func placeReturnedConversation(incoming *os.File, there returnedConversation, dir string, record *sandboxHandoffRecord) (sandboxHandoffReturn, error) {
	id := strings.TrimSuffix(filepath.Base(record.File), ".jsonl")
	returned := sandboxHandoffReturn{Conversation: id, File: record.File}
	if there.Continues && there.Size == record.Bytes {
		returned.Status = sandboxHandoffUnchanged
		return returned, nil
	}
	here, err := readLocalConversation(*record)
	if err != nil {
		return returned, err
	}
	switch {
	case !there.Continues:
		returned.Reason = "the sandbox's conversation does not begin with what was sent"
	case filepath.Dir(record.File) != dir:
		returned.Reason = "the conversation belongs to another directory on this computer"
	case os.Getenv("CLAUDE_CODE_SESSION_ID") == id:
		returned.Reason = "the conversation is open in the Claude Code this runs in"
	case here.Missing:
		returned.Status = sandboxHandoffRestored
	case !here.Continues:
		returned.Reason = "the conversation on this computer no longer begins with what was sent"
	case here.Prompted:
		returned.Reason = "you went on with the conversation on this computer too"
	default:
		returned.Status, returned.WroteHere = sandboxHandoffReplaced, here.Size > record.Bytes
		if returned.KeptAs, err = keepLocalConversation(*record, here, there); err != nil {
			return returned, err
		}
	}
	if returned.Reason != "" {
		returned.Status, returned.Conversation = sandboxHandoffCopied, uuid.NewString()
		returned.File = filepath.Join(dir, returned.Conversation+".jsonl")
	}
	if err := errors.Join(incoming.Sync(), incoming.Close()); err != nil {
		return returned, err
	}
	if err := os.Rename(incoming.Name(), returned.File); err != nil {
		return returned, err
	}
	record.File, record.Bytes, record.SHA256 = returned.File, there.Size, there.SHA256
	return returned, nil
}

// keepLocalConversation puts the local copy in the sync trash before it is
// replaced, and answers the ID undo takes.
func keepLocalConversation(record sandboxHandoffRecord, here localConversation, there returnedConversation) (string, error) {
	dir := filepath.Dir(record.File)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	entry := wsync.Entry{Path: filepath.Base(record.File), Type: wsync.TypeFile, Mode: 0o600, Size: here.Size, Hash: here.SHA256}
	now := wsync.Entry{Type: wsync.TypeFile, Mode: 0o600, Hash: there.SHA256}
	var kept string
	if err := keepSandboxSyncReplaced(root, dir, record.SandboxID, &kept)([]wsync.Replaced{{Entry: entry, Now: now.Version()}}); err != nil {
		return "", err
	}
	info, err := os.Lstat(record.File)
	if err != nil {
		return "", err
	}
	if info.Size() != here.Size {
		return "", errors.New("the conversation on this computer is being written; leave Claude Code here and run this again")
	}
	return kept, nil
}

func saySandboxHandoffReturn(record sandboxHandoffRecord, r sandboxHandoffReturn) {
	say := func(format string, args ...any) { _, _ = fmt.Fprintf(osStdout, format+"\n", args...) }
	if r.Others > 0 {
		defer say("The sandbox has %d newer conversation(s), started there. They stay there.", r.Others)
	}
	switch r.Status {
	case sandboxHandoffMissing:
		say("Sandbox %s no longer has the conversation: it was restarted from its files. Your copy here is unchanged.", record.SandboxID)
		return
	case sandboxHandoffUnchanged:
		say("The conversation has no new turns in the sandbox.")
		return
	case sandboxHandoffCopied:
		say("The conversation came back as a copy, because %s. Yours is unchanged.", r.Reason)
	default:
		say("The conversation is back.")
	}
	// What came back is untrusted, and a plain --resume may start in a mode
	// that does not ask before it runs a tool.
	say("Go on with it here:\n  cd %s && claude --resume %s --permission-mode default", recoveryArgument(record.Local), r.Conversation)
	if r.KeptAs != "" {
		say("Your earlier copy is kept for 7 days:\n  gregale sandbox session undo %s --from %s", recoveryArgument(filepath.Dir(r.File)), r.KeptAs)
	}
	if r.WroteHere {
		say("What Claude wrote here after the handoff is only in that earlier copy.")
	}
}
