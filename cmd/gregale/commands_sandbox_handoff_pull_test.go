package main_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

func handoffPrompt(text string) string {
	return fmt.Sprintf(`{"type":"user","origin":{"kind":"human"},"message":{"role":"user","content":%q},"sessionId":%q}`+"\n", text, handoffID)
}

func handoffNote(text string) string {
	return fmt.Sprintf(`{"type":"last-prompt","lastPrompt":%q,"sessionId":%q}`+"\n", text, handoffID)
}

const (
	handoffAnswer = `{"type":"assistant","message":{"content":[{"type":"text","text":"done"}]},"sessionId":"` + handoffID + `"}` + "\n"
	handoffResult = `{"type":"user","message":{"content":[{"type":"tool_result","content":"ok"}]},"sessionId":"` + handoffID + `"}` + "\n"
)

// handedOff is a fixture whose task was sent, with the conversation's place
// on both sides.
type handedOff struct {
	handoffFixture
	here, there, sent string
}

func newHandedOff(t *testing.T) handedOff {
	t.Helper()
	return handOff(t, newHandoffFixture(t))
}

func handOff(t *testing.T, f handoffFixture) handedOff {
	t.Helper()
	sent := handoffPrompt("first") + handoffAnswer + handoffNote("first") + handoffPrompt("fix  the\nlogin")
	f.writeConversation(t, f.project(), handoffID, sent, 0)
	if code := f.run("--send-conversation", "--no-open"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr)
	}
	f.stdout.Reset()
	return handedOff{handoffFixture: f, sent: sent,
		here:  filepath.Join(f.conversations, f.project(), handoffID+".jsonl"),
		there: filepath.Join(f.home, ".claude/projects/-workspace-app", handoffID+".jsonl")}
}

func (h handedOff) write(t *testing.T, name, data string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (h handedOff) expect(t *testing.T, name, want string) {
	t.Helper()
	if got, err := os.ReadFile(name); err != nil || string(got) != want {
		t.Errorf("%s holds %q (%v), want %q", filepath.Base(name), got, err, want)
	}
}

// pull answers the exit code and the conversations here but the first.
func (h handedOff) pull(t *testing.T) (code int, copies []string) {
	t.Helper()
	h.stdout.Reset()
	code = main.Run([]string{"sandbox", "handoff", "pull", commandSandboxID})
	names, err := os.ReadDir(filepath.Dir(h.here))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if filepath.Ext(name.Name()) != ".jsonl" {
			t.Errorf("left %s", name.Name())
		} else if name.Name() != filepath.Base(h.here) {
			copies = append(copies, filepath.Join(filepath.Dir(h.here), name.Name()))
		}
	}
	if left, _ := filepath.Glob(filepath.Join(h.remote, ".gregale-sync-handoff-*")); len(left) > 0 {
		t.Errorf("staging files left in the sandbox: %v", left)
	}
	return code, copies
}

// TestSandboxHandoffPull: files and conversation come back in parts, the
// local copy is replaced and can be restored, and a second pull goes on from
// there.
func TestSandboxHandoffPull(t *testing.T) {
	h := newHandedOff(t)
	main.SetSandboxHandoffPartBytesForTest(t, 100)
	h.failReads = 2
	local := h.sent + handoffResult + handoffAnswer + handoffNote("fix the login")
	h.write(t, h.here, local)
	h.write(t, filepath.Join(h.remote, "app/a.txt"), "changed there")
	back := h.sent + handoffPrompt("and the logout") + handoffAnswer
	h.write(t, h.there, back+`{"type":"half a li`)

	code, copies := h.pull(t)
	if code != 0 || len(copies) != 0 {
		t.Fatalf("exit %d, copies %v: %s", code, copies, h.stderr)
	}
	h.expect(t, h.here, back)
	h.expect(t, filepath.Join(h.local, "a.txt"), "changed there")
	if info, err := os.Stat(h.here); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("conversation mode %v %v", info.Mode(), err)
	}
	said := h.stdout.String()
	if h.failReads != 0 || !strings.Contains(said, "claude --resume "+handoffID+" --permission-mode default") || !strings.Contains(said, "only in that earlier copy") {
		t.Errorf("%d failures left, said %s", h.failReads, said)
	}

	if code, _ := h.pull(t); code != 0 || !strings.Contains(h.stdout.String(), "no new turns") {
		t.Errorf("a second pull: exit %d, %s", code, h.stdout)
	}
	more := back + handoffPrompt("more") + handoffAnswer
	h.write(t, h.there, more)
	if code, copies := h.pull(t); code != 0 || len(copies) != 0 {
		t.Fatalf("a third pull: exit %d, copies %v: %s", code, copies, h.stderr)
	}
	h.expect(t, h.here, more)

	if code := main.Run([]string{"sandbox", "session", "undo", filepath.Dir(h.here), "--from", "latest"}); code != 0 {
		t.Fatalf("undo: exit %d: %s", code, h.stderr)
	}
	h.expect(t, h.here, back)
}

// TestSandboxHandoffPullKeepsBoth: a conversation that went on here is never
// replaced; the sandbox's is saved beside it, and later pulls go on in that
// copy.
func TestSandboxHandoffPullKeepsBoth(t *testing.T) {
	queued := `{"type":"attachment","attachment":{"type":"queued_command","commandMode":"prompt","prompt":"also this"}}` + "\n"
	for name, tail := range map[string]string{
		"new prompt":                handoffPrompt("something else"),
		"the same prompt again":     handoffPrompt("fix the login"),
		"prompt of an older format": strings.ReplaceAll(handoffPrompt("x"), `"origin":{"kind":"human"},`, ""),
		"only noted":                handoffNote("something else"),
		"typed while Claude worked": queued,
		"an image":                  `{"type":"user","message":{"content":[{"type":"image"}]}}` + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			h := newHandedOff(t)
			local, back := h.sent+tail, h.sent+handoffPrompt("there")
			h.write(t, h.here, local)
			h.write(t, h.there, back)
			code, copies := h.pull(t)
			if code != 0 || len(copies) != 1 {
				t.Fatalf("exit %d, copies %v: %s", code, copies, h.stderr)
			}
			h.expect(t, h.here, local)
			h.expect(t, copies[0], back)
			if id := strings.TrimSuffix(filepath.Base(copies[0]), ".jsonl"); !strings.Contains(h.stdout.String(), "claude --resume "+id) {
				t.Errorf("said %s", h.stdout)
			}
			h.write(t, h.there, back+handoffAnswer)
			if code, again := h.pull(t); code != 0 || len(again) != 1 || again[0] != copies[0] {
				t.Fatalf("a second pull: exit %d, copies %v: %s", code, again, h.stderr)
			}
			h.expect(t, copies[0], back+handoffAnswer)
			h.expect(t, h.here, local)
		})
	}
	t.Run("open here", func(t *testing.T) {
		h := newHandedOff(t)
		t.Setenv("CLAUDE_CODE_SESSION_ID", handoffID)
		h.write(t, h.there, h.sent+handoffAnswer)
		if code, copies := h.pull(t); code != 0 || len(copies) != 1 {
			t.Fatalf("exit %d, copies %v: %s", code, copies, h.stderr)
		}
		h.expect(t, h.here, h.sent)
	})
	t.Run("rewritten in the sandbox", func(t *testing.T) {
		h := newHandedOff(t)
		h.write(t, h.there, handoffPrompt("other")+handoffAnswer)
		if code, copies := h.pull(t); code != 0 || len(copies) != 1 || !strings.Contains(h.stdout.String(), "does not begin with what was sent") {
			t.Fatalf("exit %d, copies %v: %s", code, copies, h.stdout)
		}
		h.expect(t, h.here, h.sent)
	})
	t.Run("changed here", func(t *testing.T) {
		h := newHandedOff(t)
		h.write(t, h.here, handoffAnswer)
		h.write(t, h.there, h.sent+handoffAnswer)
		if code, copies := h.pull(t); code != 0 || len(copies) != 1 {
			t.Fatalf("exit %d, copies %v: %s", code, copies, h.stderr)
		}
		h.expect(t, h.here, handoffAnswer)
	})
}

// TestSandboxHandoffPullIgnoresOwnRecords: what Claude Code writes by itself
// after a handoff is not the user going on.
func TestSandboxHandoffPullIgnoresOwnRecords(t *testing.T) {
	h := newHandedOff(t)
	exit := strings.ReplaceAll(handoffPrompt("<command-name>/exit</command-name>"), `"origin":{"kind":"human"},`, "")
	h.write(t, h.here, h.sent+handoffResult+handoffNote("fix the login")+
		strings.ReplaceAll(handoffPrompt("a task ended"), "human", "task-notification")+
		strings.ReplaceAll(handoffPrompt("a summary"), `"type":"user"`, `"type":"user","isCompactSummary":true`)+
		handoffPrompt("<bash-input>ls</bash-input>")+exit+"{half")
	h.write(t, h.there, h.sent+handoffAnswer)
	if code, copies := h.pull(t); code != 0 || len(copies) != 0 {
		t.Fatalf("exit %d, copies %v: %s", code, copies, h.stdout)
	}
	h.expect(t, h.here, h.sent+handoffAnswer)
}

func TestSandboxHandoffPullRestoresALostCopy(t *testing.T) {
	h := newHandedOff(t)
	if err := os.Remove(h.here); err != nil {
		t.Fatal(err)
	}
	h.write(t, h.there, h.sent+handoffAnswer)
	if code, copies := h.pull(t); code != 0 || len(copies) != 0 {
		t.Fatalf("exit %d, copies %v: %s", code, copies, h.stderr)
	}
	h.expect(t, h.here, h.sent+handoffAnswer)
}

// TestSandboxHandoffPullRefuses: a file that is not this conversation
// changes nothing here.
func TestSandboxHandoffPullRefuses(t *testing.T) {
	foreign := strings.ReplaceAll(handoffAnswer, handoffID, handoffOlder)
	for name, tail := range map[string]string{
		"not JSON":             "rm -rf\n",
		"not an object":        "[1]\n",
		"another conversation": foreign,
	} {
		t.Run(name, func(t *testing.T) {
			h := newHandedOff(t)
			h.write(t, h.there, h.sent+tail)
			if code, copies := h.pull(t); code == 0 || len(copies) != 0 {
				t.Fatalf("exit %d, copies %v", code, copies)
			}
			h.expect(t, h.here, h.sent)
		})
	}
	t.Run("gone from the sandbox", func(t *testing.T) {
		h := newHandedOff(t)
		if err := os.Remove(h.there); err != nil {
			t.Fatal(err)
		}
		if code, _ := h.pull(t); code == 0 || !strings.Contains(h.stdout.String(), "no longer has the conversation") {
			t.Fatalf("exit %d: %s", code, h.stdout)
		}
		h.expect(t, h.here, h.sent)
	})
}

// TestSandboxHandoffPullFileConflict: files changed on both sides stay, and
// the conversation comes back all the same.
func TestSandboxHandoffPullFileConflict(t *testing.T) {
	h := newHandedOff(t)
	h.write(t, filepath.Join(h.local, "a.txt"), "mine")
	h.write(t, filepath.Join(h.remote, "app/a.txt"), "theirs")
	h.write(t, h.there, h.sent+handoffAnswer)
	if code, _ := h.pull(t); code == 0 || !strings.Contains(h.stderr.String(), "The files did not come back") {
		t.Fatalf("exit %d: %s", code, h.stderr)
	}
	h.expect(t, filepath.Join(h.local, "a.txt"), "mine")
	h.expect(t, h.here, h.sent+handoffAnswer)
}

func TestSandboxHandoffPullJSON(t *testing.T) {
	h := newHandedOff(t)
	h.write(t, h.there, h.sent+handoffAnswer)
	h.write(t, filepath.Join(filepath.Dir(h.there), handoffOlder+".jsonl"), handoffAnswer)
	old := *main.JsonOutput
	*main.JsonOutput = true
	t.Cleanup(func() { *main.JsonOutput = old })
	if code := main.CmdSandboxHandoff([]string{"pull", commandSandboxID}); code != 0 {
		t.Fatalf("exit %d: %s", code, h.stderr)
	}
	var report struct {
		Files        map[string]any `json:"files"`
		Conversation struct {
			Status, Conversation string
			KeptAs               string `json:"kept_as"`
			WroteHere            bool   `json:"wrote_here"`
		} `json:"conversation"`
	}
	if err := json.Unmarshal([]byte(h.stdout.String()), &report); err != nil || report.Files == nil || report.Conversation.Status != "replaced" ||
		report.Conversation.Conversation != handoffID || report.Conversation.KeptAs == "" || report.Conversation.WroteHere {
		t.Fatalf("printed %s: %v", h.stdout, err)
	}
}
