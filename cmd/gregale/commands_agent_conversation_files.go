package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

// Files and the model budget of a conversation (ADR-20261224213000
// amendment 6).

// checkConversationFiles refuses what the API would, before anything is sent.
func checkConversationFiles(paths []string) error {
	if len(paths) > api.AgentConversationMessageFilesMax {
		return fmt.Errorf("a message takes at most %d files", api.AgentConversationMessageFilesMax)
	}
	var total int64
	names := map[string]bool{}
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("%s is not a file with content", path)
		}
		if name := filepath.Base(path); names[name] {
			return fmt.Errorf("two files are named %s; give each its own name", name)
		} else {
			names[name] = true
		}
		total += info.Size()
	}
	if total > api.AgentConversationTurnFileBytesMax {
		return fmt.Errorf("the files of a message may hold at most %d MiB together", api.AgentConversationTurnFileBytesMax>>20)
	}
	return nil
}

// uploadConversationFiles uploads files and returns their IDs.
func uploadConversationFiles(ctx context.Context, client *Client, id string, paths []string) ([]string, error) {
	var ids []string
	for _, path := range paths {
		up, err := uploadConversationFile(ctx, client, id, path)
		if err != nil {
			return nil, fmt.Errorf("upload %s: %w", path, err)
		}
		ids = append(ids, up.ID)
	}
	return ids, nil
}

func uploadConversationFile(ctx context.Context, client *Client, id, path string) (api.AgentConversationUpload, error) {
	f, err := openCustomerFile(path)
	if err != nil {
		return api.AgentConversationUpload{}, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return api.AgentConversationUpload{}, err
	}
	return client.UploadAgentConversationFile(ctx, id, filepath.Base(path), f, info.Size())
}

func printConversationFiles(w io.Writer, prefix string, files []api.AgentConversationFile) {
	for _, f := range files {
		_, _ = fmt.Fprintf(w, "%sFile: %s (%d bytes)\n", prefix, terminalSafe(terminalSafeLine(f.Name, 300)), f.Size)
	}
}

func getAgentConversationFile(ctx context.Context, client *Client, f *agentConversationFlags) int {
	const failed = "Could not download the file"
	id, name := f.fs.Arg(0), f.fs.Arg(2)
	seq, err := strconv.ParseInt(f.fs.Arg(1), 10, 64)
	if err != nil || seq < 1 {
		return printErr(failed, errors.New("the message is its number in `gregale agent conversation message list`"))
	}
	body, err := client.OpenAgentConversationFile(ctx, id, seq, name)
	if err != nil {
		return printErr(failed, err)
	}
	defer func() { _ = body.Close() }()
	if f.output == "-" {
		if _, err := io.Copy(osStdout, body); err != nil {
			return printErr(failed, err)
		}
		return 0
	}
	path := f.output
	if path == "" {
		path = name[strings.LastIndexAny(name, `/\`)+1:] // never a folder the agent chose
	}
	n, err := writeNewFile(path, body)
	if err != nil {
		return printErr(failed, err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"path": path, "bytes": n}))
	}
	PrintOK(osStdout, "Saved %s (%d bytes)", terminalSafe(path), n)
	return 0
}

// writeNewFile writes a file that must not exist, and leaves none behind when
// it fails.
func writeNewFile(path string, body io.Reader) (int64, error) {
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) // #nosec G302,G304 -- the user names the file
	if errors.Is(err, os.ErrExist) {
		return 0, fmt.Errorf("%s exists already; choose another path with --output", path)
	}
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, body)
	if err = errors.Join(err, out.Close()); err != nil {
		_ = os.Remove(path)
	}
	return n, err
}

func setAgentConversationBudget(ctx context.Context, client *Client, f *agentConversationFlags) int {
	var millicents int64
	if amount := f.fs.Arg(1); amount != "none" {
		var err error
		if millicents, err = gregalemanifest.AgentUSDMillicents("the budget", amount); err != nil {
			return printErr("Could not change the budget", err)
		}
		if millicents == 0 {
			return printErr("Could not change the budget", errors.New("give an amount in US dollars, or none"))
		}
	}
	got, err := client.UpdateAgentConversation(ctx, f.fs.Arg(0), api.UpdateAgentConversationRequest{AIBudgetMillicents: &millicents})
	return showAgentConversation(got, err, "Could not change the budget")
}

// conversationSpend says what the model calls cost, and of how much.
func conversationSpend(c api.AgentConversation) string {
	spent := fmt.Sprintf("$%.4f", float64(c.AISpentMillicents)/100_000)
	if c.AIBudgetMillicents == 0 {
		return spent + ", no budget"
	}
	return spent + fmt.Sprintf(" of $%.4f", float64(c.AIBudgetMillicents)/100_000)
}
