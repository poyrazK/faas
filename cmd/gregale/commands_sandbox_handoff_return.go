package main

// Fetching a handed-off conversation and deciding what became of both copies
// (ADR-20261227143703, "Bringing it back"). What comes from the sandbox is
// untrusted: it is bounded, checked, and written only to a path made here.

import (
	"bufio"
	"bytes"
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
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// sandboxHandoffFetchScript packs the conversation into parts and answers how
// many, and how many newer conversations lie beside it. $1 staging directory,
// $2 project key, $3 conversation, $4 the largest size, $5 a part's size.
const sandboxHandoffFetchScript = `set -e
umask 077
staged=$1 project=$HOME/.claude/projects/$2 max=$4 part=$5
file=$project/$3.jsonl
if [ ! -s "$file" ]; then echo missing; exit 0; fi
size=$(($(wc -c < "$file")))
if [ "$size" -gt "$max" ]; then echo "the conversation has $size bytes, over the limit of $max" >&2; exit 3; fi
mkdir -p -- "$staged"
head -c "$size" < "$file" | gzip -c | split -b "$part" -a 5 -d - "$staged/part-"
echo "$(($(ls "$staged" | wc -l))) $(($(find "$project" -maxdepth 1 -name '*.jsonl' -newer "$file" | wc -l)))"
`

// claudeReturnDir is where Claude Code, started in the handoff's directory,
// looks for conversations. For a path it shortens in its own way that is
// where the conversation came from.
func claudeReturnDir(record sandboxHandoffRecord) (string, error) {
	key := claudeProjectKey(record.Local)
	if len(key) > claudeProjectKeyMax {
		return filepath.Dir(record.File), nil
	}
	projects, err := claudeProjectsDir()
	return filepath.Join(projects, key), err
}

// fetchClaudeConversation writes the sandbox's conversation to to, and
// answers whether the sandbox has it and how many newer ones it has.
func fetchClaudeConversation(ctx context.Context, client *Client, session api.Sandbox, record sandboxHandoffRecord, to io.Writer) (others int, found bool, err error) {
	staging := path.Join("/workspace", wsync.StagingPrefix+"handoff-"+uuid.NewString())
	defer func() {
		_, _ = sandboxGitExec(context.WithoutCancel(ctx), client, session, `rm -rf -- "$1"`, staging)
	}()
	res, err := sandboxGitExec(ctx, client, session, sandboxHandoffFetchScript, staging, claudeProjectKey(record.Workdir), record.Conversation,
		strconv.FormatInt(api.SandboxHandoffConversationMaxBytes, 10), strconv.Itoa(sandboxHandoffPartBytes))
	if err != nil {
		return 0, false, err
	}
	answer := strings.TrimSpace(res.Stdout)
	if answer == "missing" {
		return 0, false, nil
	}
	parts := &sandboxHandoffPartReader{}
	if _, err := fmt.Sscanf(answer, "%d %d", &parts.count, &others); err != nil {
		return 0, false, errors.New("the sandbox gave an unexpected answer")
	}
	parts.read = func(n int) (data []byte, err error) {
		data, _, err = client.ReadSandboxFile(ctx, session.ID, session.Token, path.Join(staging, fmt.Sprintf("part-%05d", n)), int64(sandboxHandoffPartBytes))
		return data, err
	}
	packed, err := gzip.NewReader(parts)
	if err != nil {
		return 0, false, fmt.Errorf("the conversation did not arrive whole: %w", err)
	}
	n, err := io.Copy(to, io.LimitReader(packed, api.SandboxHandoffConversationMaxBytes+1))
	if err != nil {
		return 0, false, fmt.Errorf("the conversation did not arrive whole: %w", err)
	}
	if n > api.SandboxHandoffConversationMaxBytes {
		return 0, false, fmt.Errorf("the conversation is over the limit of %s", sandboxSessionBytes(api.SandboxHandoffConversationMaxBytes))
	}
	return max(others, 0), true, nil
}

// sandboxHandoffPartReader reads parts one after another, as one stream.
type sandboxHandoffPartReader struct {
	read        func(n int) ([]byte, error)
	next, count int
	pending     []byte
}

func (p *sandboxHandoffPartReader) Read(b []byte) (int, error) {
	for len(p.pending) == 0 {
		if p.next >= p.count {
			return 0, io.EOF
		}
		if err := trySandboxHandoffPart(func() (err error) {
			p.pending, err = p.read(p.next)
			return err
		}); err != nil {
			return 0, err
		}
		p.next++
	}
	n := copy(b, p.pending)
	p.pending = p.pending[n:]
	return n, nil
}

// returnedConversation is the file that came back: Continues when it begins
// with the bytes this computer sent.
type returnedConversation struct {
	Size      int64
	SHA256    string
	Continues bool
}

// checkReturnedConversation cuts f after its last complete line and checks
// that it is JSON Lines whose new part belongs to the conversation.
func checkReturnedConversation(f *os.File, record sandboxHandoffRecord) (returnedConversation, error) {
	var there returnedConversation
	size, err := completeLines(f)
	if err != nil {
		return there, err
	}
	if err := f.Truncate(size); err != nil {
		return there, err
	}
	there.Size = size
	if there.Continues, err = beginsWithSent(f, record); err != nil {
		return there, err
	}
	hash := sha256.New()
	belongs := false
	var at int64
	err = eachLine(io.TeeReader(io.NewSectionReader(f, 0, size), hash), func(line []byte) error {
		start := at
		at += int64(len(line))
		var entry struct {
			SessionID string `json:"sessionId"`
		}
		if line = bytes.TrimSpace(line); len(line) == 0 {
			return nil
		}
		if line[0] != '{' || !json.Valid(line) {
			return errors.New("the sandbox's conversation is not a Claude Code conversation")
		}
		// A field of another type is Claude Code's business, not an error.
		_ = json.Unmarshal(line, &entry)
		if (!there.Continues || start >= record.Bytes) && entry.SessionID == record.Conversation {
			belongs = true
		}
		return nil
	})
	there.SHA256 = hex.EncodeToString(hash.Sum(nil))
	if err == nil && !belongs && (!there.Continues || size > record.Bytes) {
		err = fmt.Errorf("the sandbox's file does not belong to conversation %s", record.Conversation)
	}
	return there, err
}

// localConversation is this computer's copy at the time of a pull.
type localConversation struct {
	Size   int64
	SHA256 string
	// Missing: there is none. Continues: it begins with what was sent.
	// Prompted: the user asked something in it since.
	Missing, Continues, Prompted bool
}

// readLocalConversation tells whether the user went on with the local copy.
// Claude Code goes on writing after a handoff without that: it finishes the
// turn that ran the handoff, and adds records when it exits.
func readLocalConversation(record sandboxHandoffRecord) (localConversation, error) {
	var here localConversation
	f, err := openCustomerFile(record.File)
	if errors.Is(err, fs.ErrNotExist) {
		here.Missing = true
		return here, nil
	}
	if err != nil {
		return here, err
	}
	defer func() { _ = f.Close() }()
	if here.Continues, err = beginsWithSent(f, record); err != nil {
		return here, err
	}
	info, err := f.Stat()
	if err != nil {
		return here, err
	}
	here.Size = info.Size()
	hash := sha256.New()
	var typed, last string // the last prompt sent, as typed and as noted by Claude Code
	var at int64
	err = eachLine(io.TeeReader(io.NewSectionReader(f, 0, here.Size), hash), func(line []byte) error {
		sent := at < record.Bytes
		at += int64(len(line))
		prompt, noted := claudePrompt(line)
		switch {
		case prompt == "":
		case sent && noted:
			last = prompt
		case sent:
			typed = prompt
		// Claude Code notes the prompt of the turn that ran the handoff
		// late, and shortens a long one.
		case !noted, prompt != last && (typed == "" || !strings.HasPrefix(typed, strings.TrimSuffix(prompt, "…"))):
			here.Prompted = true
		}
		return nil
	})
	here.SHA256 = hex.EncodeToString(hash.Sum(nil))
	return here, err
}

// claudePrompt answers the prompt a line holds, with its white space
// collapsed, or "". noted: the line is Claude Code's own note of the last
// prompt, which misses one typed twice in a row.
func claudePrompt(line []byte) (prompt string, noted bool) {
	var entry struct {
		Type       string `json:"type"`
		LastPrompt string `json:"lastPrompt"`
		IsMeta     bool   `json:"isMeta"`
		Sidechain  bool   `json:"isSidechain"`
		Compact    bool   `json:"isCompactSummary"`
		Origin     *struct {
			Kind string `json:"kind"`
		} `json:"origin"`
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		Attachment struct {
			Type   string          `json:"type"`
			Mode   string          `json:"commandMode"`
			Prompt json.RawMessage `json:"prompt"`
			IsMeta bool            `json:"isMeta"`
			Origin *struct {
				Kind string `json:"kind"`
			} `json:"origin"`
		} `json:"attachment"`
	}
	if json.Unmarshal(line, &entry) != nil {
		return "", false
	}
	switch {
	case entry.Type == "last-prompt":
		return strings.Join(strings.Fields(entry.LastPrompt), " "), true
	case entry.Type == "user" && !entry.IsMeta && !entry.Sidechain && !entry.Compact && (entry.Origin == nil || entry.Origin.Kind == "human"):
		return typedText(entry.Message.Content), false
	// A prompt typed while Claude worked.
	case entry.Type == "attachment" && entry.Attachment.Type == "queued_command" && entry.Attachment.Mode == "prompt" &&
		!entry.Attachment.IsMeta && (entry.Attachment.Origin == nil || entry.Attachment.Origin.Kind == "human"):
		return typedText(entry.Attachment.Prompt), false
	}
	return "", false
}

// typedText is what the user typed in a message, or "" for a tool's result
// and for what a command run in Claude Code itself (/exit, !ls) leaves.
func typedText(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) != nil {
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(content, &blocks) != nil {
			return ""
		}
		for _, block := range blocks {
			if block.Type == "tool_result" {
				return ""
			}
			// An image alone is a prompt too.
			text += " [" + block.Type + "] " + block.Text
		}
		text = strings.ReplaceAll(text, " [text] ", " ")
	}
	text = strings.Join(strings.Fields(text), " ")
	for _, own := range []string{"<local-command-", "<command-name>", "<bash-", "<task-notification", "[Request interrupted"} {
		if strings.HasPrefix(text, own) {
			return ""
		}
	}
	return text
}

// eachLine calls fn with every line of r, its newline included. Lines can be
// long: a conversation holds images.
func eachLine(r io.Reader, fn func([]byte) error) error {
	lines := bufio.NewReaderSize(r, 1<<20)
	for {
		line, err := lines.ReadBytes('\n')
		if len(line) > 0 {
			if err := fn(line); err != nil {
				return err
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
