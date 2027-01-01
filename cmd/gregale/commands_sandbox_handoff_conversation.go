package main

// Claude Code's conversation files, for `gregale sandbox handoff`
// (ADR-20261227143703). Claude Code keeps one append-only JSON Lines file
// per conversation, in a directory named after the project's path. The
// format is not a public interface: this reads only where lines end, the
// file's name and the last prompt, and never writes a local file. Bringing
// one back is in commands_sandbox_handoff_return.go.

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

const (
	// claudeProjectKeyMax is the longest directory name this makes from a
	// path; Claude Code shortens longer ones in a way of its own.
	claudeProjectKeyMax = 200
	// claudePromptTailBytes is how much of a file's end is searched for the
	// last prompt.
	claudePromptTailBytes = 1 << 20
	// sandboxHandoffPartTries is how often one part is sent before the
	// handoff gives up.
	sandboxHandoffPartTries = 3
)

// sandboxHandoffPartBytes is the compressed size of one upload: small enough
// for a slow uplink to send within SandboxDataTimeout. Tests shorten it.
var sandboxHandoffPartBytes = 4 << 20

// claudeConversation is one conversation file on this computer.
type claudeConversation struct {
	ID       string
	Path     string
	Size     int64
	Modified time.Time
}

// claudeProjectKey names the directory Claude Code keeps a project's
// conversations in: the path with every UTF-16 unit but ASCII letters and
// digits replaced.
func claudeProjectKey(dir string) string {
	var b strings.Builder
	for _, u := range utf16.Encode([]rune(dir)) {
		if u >= 'a' && u <= 'z' || u >= 'A' && u <= 'Z' || u >= '0' && u <= '9' {
			b.WriteByte(byte(u))
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func claudeProjectsDir() (string, error) {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, "projects"), nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".claude", "projects"), err
}

// findClaudeConversation answers the conversation id names in any project,
// or the one of directory local that this command runs inside of, or that
// directory's newest.
func findClaudeConversation(local, id string) (claudeConversation, error) {
	projects, err := claudeProjectsDir()
	if err != nil {
		return claudeConversation{}, err
	}
	pattern := filepath.Join(claudeProjectKey(local), "*.jsonl")
	if id != "" {
		pattern = filepath.Join("*", id+".jsonl")
	}
	names, err := fs.Glob(os.DirFS(projects), filepath.ToSlash(pattern))
	if err != nil {
		return claudeConversation{}, err
	}
	var found []claudeConversation
	for _, name := range names {
		c := claudeConversation{ID: strings.TrimSuffix(filepath.Base(name), ".jsonl"), Path: filepath.Join(projects, name)}
		info, err := os.Lstat(c.Path)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			continue
		}
		if parsed, err := uuid.Parse(c.ID); err != nil || parsed.String() != c.ID {
			continue
		}
		c.Size, c.Modified = info.Size(), info.ModTime()
		found = append(found, c)
	}
	if len(found) == 0 {
		if id != "" {
			return claudeConversation{}, fmt.Errorf("no Claude Code conversation %s on this computer", id)
		}
		return claudeConversation{}, fmt.Errorf("no Claude Code conversation for %s on this computer; run this in the directory Claude Code was started in, or name one with --conversation", local)
	}
	if current := os.Getenv("CLAUDE_CODE_SESSION_ID"); id == "" && current != "" {
		if i := slices.IndexFunc(found, func(c claudeConversation) bool { return c.ID == current }); i >= 0 {
			return found[i], nil
		}
	}
	return slices.MaxFunc(found, func(a, b claudeConversation) int {
		return cmp.Or(a.Modified.Compare(b.Modified), strings.Compare(a.Path, b.Path))
	}), nil
}

// lastPrompt is the user's last message, or "" when the file's end names
// none.
func (c claudeConversation) lastPrompt() string {
	f, err := openCustomerFile(c.Path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	tail, err := io.ReadAll(io.NewSectionReader(f, max(0, c.Size-claudePromptTailBytes), claudePromptTailBytes))
	if err != nil {
		return ""
	}
	lines := bytes.Split(tail, []byte("\n"))
	for _, line := range slices.Backward(lines) {
		if !bytes.Contains(line, []byte(`"last-prompt"`)) {
			continue
		}
		var record struct {
			Type       string `json:"type"`
			LastPrompt string `json:"lastPrompt"`
		}
		if json.Unmarshal(line, &record) == nil && record.Type == "last-prompt" {
			return record.LastPrompt
		}
	}
	return ""
}

// completeLines answers how many bytes of f end with its last newline: a
// Claude Code that still runs may be half way through a line.
func completeLines(f *os.File) (int64, error) {
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	buffer := make([]byte, 64<<10)
	for end := info.Size(); end > 0; {
		start := max(0, end-int64(len(buffer)))
		n, err := f.ReadAt(buffer[:end-start], start)
		if err != nil && (!errors.Is(err, io.EOF) || int64(n) != end-start) {
			return 0, err
		}
		if i := bytes.LastIndexByte(buffer[:n], '\n'); i >= 0 {
			return start + int64(i) + 1, nil
		}
		end = start
	}
	return 0, errors.New("the conversation has no complete line yet")
}

// sandboxHandoffPlaceScript joins the parts, checks them and puts the
// conversation where Claude Code looks for it. $1 staging directory, $2
// project key, $3 conversation, $4 SHA-256.
const sandboxHandoffPlaceScript = `set -e
umask 077
staged=$1 project=$HOME/.claude/projects/$2 id=$3 sum=$4
incoming=$project/.$id.incoming
trap 'rm -rf -- "$staged"; rm -f -- "$incoming"' EXIT
if [ -e "$project/$id.jsonl" ]; then echo "the sandbox already has this conversation" >&2; exit 3; fi
mkdir -p -- "$project"
cat -- "$staged"/part-* | gzip -dc > "$incoming"
if [ "$(sha256sum < "$incoming" | cut -d' ' -f1)" != "$sum" ]; then echo "the conversation did not arrive whole" >&2; exit 4; fi
mv -- "$incoming" "$project/$id.jsonl"
`

// openClaudeConversation opens a conversation that can be sent to workdir,
// and answers how much of it to send: up to its last complete line.
func openClaudeConversation(name, workdir string) (*os.File, int64, error) {
	if len(claudeProjectKey(workdir)) > claudeProjectKeyMax {
		return nil, 0, fmt.Errorf("the sandbox directory %s is too long for Claude Code", workdir)
	}
	f, err := openCustomerFile(name)
	if err != nil {
		return nil, 0, err
	}
	size, err := completeLines(f)
	if err == nil && size > api.SandboxHandoffConversationMaxBytes {
		err = fmt.Errorf("the conversation is %s, over the limit of %s; ask Claude for a summary and start a new conversation from it", sandboxSessionBytes(size), sandboxSessionBytes(api.SandboxHandoffConversationMaxBytes))
	}
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	return f, size, nil
}

// checkClaudeConversation refuses, before a sandbox starts, a conversation
// that could not be sent.
func checkClaudeConversation(name, workdir string) error {
	f, _, err := openClaudeConversation(name, workdir)
	if err != nil {
		return err
	}
	return f.Close()
}

// placeClaudeConversation sends the conversation up to its last complete
// line. It answers the bytes sent and their hash.
func placeClaudeConversation(ctx context.Context, client *Client, session api.Sandbox, c claudeConversation, workdir string) (int64, string, error) {
	f, size, err := openClaudeConversation(c.Path, workdir)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = f.Close() }()
	sum, err := sendClaudeConversation(ctx, client, session, f, size, c.ID, workdir)
	return size, sum, err
}

// openSentClaudeConversation opens this computer's copy if it still begins
// with the bytes the handoff sent.
func openSentClaudeConversation(record sandboxHandoffRecord) (*os.File, error) {
	f, err := openCustomerFile(record.File)
	if err != nil {
		return nil, err
	}
	begins, err := beginsWithSent(f, record)
	if err == nil && !begins {
		err = fmt.Errorf("%s no longer holds what was sent", record.File)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// beginsWithSent reports whether f still begins with the bytes both sides
// had when the conversation was last sent or brought back.
func beginsWithSent(f io.ReaderAt, record sandboxHandoffRecord) (bool, error) {
	hash := sha256.New()
	n, err := io.Copy(hash, io.NewSectionReader(f, 0, record.Bytes))
	return n > 0 && n == record.Bytes && hex.EncodeToString(hash.Sum(nil)) == record.SHA256, err
}

// sandboxHasClaudeConversation reports whether the sandbox still has the
// handed-off conversation where Claude Code looks for it.
func sandboxHasClaudeConversation(ctx context.Context, client *Client, session api.Sandbox, record sandboxHandoffRecord) (bool, error) {
	res, err := sandboxGitExec(ctx, client, session, `if [ -s "$HOME/.claude/projects/$1/$2.jsonl" ]; then echo here; else echo missing; fi`,
		claudeProjectKey(record.Workdir), record.Conversation)
	return strings.TrimSpace(res.Stdout) == "here", err
}

// sendClaudeConversation sends the first size bytes of f, compressed and in
// parts, under a name in the workspace that sync skips, and moves them to
// where Claude Code looks for conversation id. It answers their hash.
func sendClaudeConversation(ctx context.Context, client *Client, session api.Sandbox, f *os.File, size int64, id, workdir string) (string, error) {
	staging := path.Join("/workspace", wsync.StagingPrefix+"handoff-"+uuid.NewString())
	parts := newSandboxHandoffParts(ctx, client, session, staging)
	hash := sha256.New()
	packed := gzip.NewWriter(parts)
	_, err := io.Copy(io.MultiWriter(hash, packed), io.NewSectionReader(f, 0, size))
	if err = errors.Join(err, packed.Close()); err == nil {
		err = parts.flush()
	}
	if err != nil {
		_, _ = sandboxGitExec(context.WithoutCancel(ctx), client, session, `rm -rf -- "$1"`, staging)
		return "", err
	}
	sum := hex.EncodeToString(hash.Sum(nil))
	if _, err := sandboxGitExec(ctx, client, session, sandboxHandoffPlaceScript, staging, claudeProjectKey(workdir), id, sum); err != nil {
		return "", err
	}
	return sum, nil
}

// sandboxHandoffParts cuts what is written to it into parts and sends each
// as soon as it is full.
type sandboxHandoffParts struct {
	send    func(n int, data []byte) error
	pending []byte
	sent    int
}

// newSandboxHandoffParts sends its parts to the directory staging.
func newSandboxHandoffParts(ctx context.Context, client *Client, session api.Sandbox, staging string) *sandboxHandoffParts {
	return &sandboxHandoffParts{send: func(n int, data []byte) error {
		_, err := client.WriteSandboxFile(ctx, session.ID, session.Token, path.Join(staging, fmt.Sprintf("part-%05d", n)), data, true)
		return err
	}}
}

func (p *sandboxHandoffParts) Write(data []byte) (int, error) {
	p.pending = append(p.pending, data...)
	for len(p.pending) >= sandboxHandoffPartBytes {
		if err := p.sendPart(p.pending[:sandboxHandoffPartBytes]); err != nil {
			return 0, err
		}
		p.pending = append(p.pending[:0], p.pending[sandboxHandoffPartBytes:]...)
	}
	return len(data), nil
}

func (p *sandboxHandoffParts) flush() error {
	if len(p.pending) == 0 {
		return nil
	}
	return p.sendPart(p.pending)
}

// sendPart retries: a part has a name of its own, so sending it again only
// replaces it.
func (p *sandboxHandoffParts) sendPart(data []byte) error {
	err := trySandboxHandoffPart(func() error { return p.send(p.sent, data) })
	if err == nil {
		p.sent++
	}
	return err
}

// trySandboxHandoffPart moves one part, again when that may help.
func trySandboxHandoffPart(move func() error) error {
	var err error
	for range sandboxHandoffPartTries {
		if err = move(); err == nil {
			return nil
		}
		var apiErr *api.APIError
		if errors.Is(err, context.Canceled) || errors.As(err, &apiErr) && apiErr.Problem.Status < 500 && apiErr.Problem.Status != 429 {
			return err
		}
	}
	return err
}
