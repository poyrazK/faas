package agentd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// Files users send in a conversation (ADR-20261224213000 amendment 6). A
// turn's VM is new, so each turn gets them again, beside its other inputs:
// the input drive already holds the workspace it continues.

// outcomeFilesUnavailable fails a turn whose files are not what was sent.
const outcomeFilesUnavailable = "files_unavailable"

// conversationFilePath is where a file lands, under /input.
func conversationFilePath(f agentstore.ConversationFile) string {
	return agentrunproto.ConversationFilesDir + "/" + strconv.FormatInt(f.Seq, 10) + "/" + f.Name
}

// readConversationFiles reads the turn's files and returns those it got. One
// the message itself brought must be there: without it a *CheckoutError ends
// the turn. An earlier one that is gone is left out, or it would fail every
// turn from now on. After another error the run may try again.
func (a *Agentd) readConversationFiles(ctx context.Context, claim agentstore.Claim) ([]agentstore.ConversationFile, []agentrunproto.File, error) {
	if a.conversations == nil {
		return nil, nil, &CheckoutError{Code: outcomeFilesUnavailable, Err: errors.New("this agentd has no conversations")}
	}
	backend, err := a.conversations.storage(ctx)
	if err != nil {
		return nil, nil, err
	}
	var kept []agentstore.ConversationFile
	var files []agentrunproto.File
	for _, f := range claim.ConversationFiles {
		content, err := readConversationFile(ctx, backend, f)
		var final *CheckoutError
		if errors.As(err, &final) && !f.Current {
			a.log.Warn("agentd: a turn goes on without an earlier file", "run_id", claim.RunID, "message_seq", f.Seq, "err", err)
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		kept = append(kept, f)
		files = append(files, agentrunproto.File{Path: conversationFilePath(f), Content: content})
	}
	return kept, files, nil
}

func readConversationFile(ctx context.Context, backend storage.StorageBackend, f agentstore.ConversationFile) ([]byte, error) {
	r, err := backend.Get(ctx, f.Key)
	if objectGone(err) {
		return nil, &CheckoutError{Code: outcomeFilesUnavailable, Err: fmt.Errorf("file %q of message %d is not stored any more", f.Name, f.Seq)}
	}
	if err != nil {
		return nil, fmt.Errorf("agentd: read a conversation file: %w", err)
	}
	defer func() { _ = r.Close() }()
	content, err := io.ReadAll(io.LimitReader(r, f.Bytes+1))
	if err != nil {
		return nil, fmt.Errorf("agentd: read a conversation file: %w", err)
	}
	if sum := sha256.Sum256(content); int64(len(content)) != f.Bytes || f.SHA256 != "sha256:"+hex.EncodeToString(sum[:]) {
		return nil, &CheckoutError{Code: outcomeFilesUnavailable, Err: fmt.Errorf("file %q of message %d is not what was sent", f.Name, f.Seq)}
	}
	return content, nil
}

func objectGone(err error) bool {
	return errors.Is(err, storage.ErrNotFound) || errors.Is(err, os.ErrNotExist)
}

// conversationFilesNote tells the harness where the turn's files are. The
// names are the user's, so the paths are quoted as JSON.
func conversationFilesNote(claim agentstore.Claim) string {
	if len(claim.ConversationFiles) == 0 {
		return ""
	}
	// The turn's own message is the newest one, and may have no files.
	var sent, earlier []string
	for _, f := range claim.ConversationFiles {
		path := "/input/" + conversationFilePath(f)
		if f.Current {
			sent = append(sent, path)
		} else {
			earlier = append(earlier, path)
		}
	}
	return strings.TrimPrefix(pathsNote("Files the user sent with this message: ", sent)+
		pathsNote("Files the user sent earlier in this conversation: ", earlier), "\n\n")
}

// shortFilesNote replaces a list of files that does not fit the prompt.
const shortFilesNote = "Files the user sent are in /input/files."

// withFilesNote adds the note to the prompt of an agent with a command of its
// own, which gets no pointer to /input/prompt.txt when the prompt is too long
// (agentharness.PromptArgument). The note must never fail a turn.
func withFilesNote(prompt, note string) string {
	if note == "" {
		return prompt
	}
	for _, n := range []string{note, shortFilesNote} {
		if len(prompt)+len("\n\n")+len(n) < agentrunproto.MaxCommandArgBytes {
			return prompt + "\n\n" + n
		}
	}
	return prompt
}

func pathsNote(label string, paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	list, err := json.Marshal(paths)
	if err != nil { // strings always encode
		return ""
	}
	return "\n\n" + label + string(list)
}

// removeLeftoverFiles deletes files whose conversation is gone, and those no
// message took: the object first, so none is left without a row.
func (c *conversations) removeLeftoverFiles(ctx context.Context) error {
	for range pruneBatches {
		files, err := c.store.LeftoverConversationFiles(ctx)
		if err != nil || len(files) == 0 {
			return err
		}
		for _, f := range files {
			if err := c.deleteObject(ctx, f.Key); err != nil {
				return fmt.Errorf("delete a conversation file: %w", err)
			}
			if err := c.store.ForgetConversationFile(ctx, f.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *conversations) deleteObject(ctx context.Context, key string) error {
	backend, err := c.storage(ctx)
	if err != nil {
		return err
	}
	if err := backend.Delete(ctx, key); err != nil && !objectGone(err) {
		return err
	}
	return nil
}
