package sandboxes_test

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/secretscan"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// secretFile is a file the fake guest's search lists.
type secretFile struct{ path, text string }

// secretExec answers the search for credentials and the reads after it.
func (g *guest) secretExec(w http.ResponseWriter, cmd []string) {
	var res api.SandboxForegroundExecResult
	if cmd[0] == "cat" {
		i := slices.IndexFunc(g.secrets, func(f secretFile) bool { return f.path == cmd[len(cmd)-1] })
		if i < 0 {
			res.ExitCode = 1
		} else {
			res.Stdout = g.secrets[i].text
		}
	} else {
		for _, f := range g.secrets {
			res.Stdout += f.path + "\n"
		}
		if g.search != nil && g.search(w, &res) {
			return
		}
	}
	_ = json.NewEncoder(w).Encode(res)
}

var fakeKey = "sk-" + "ant-" + strings.Repeat("aB3-", 9)

// bootClean publishes and steps to where the clean session is checked.
func bootClean(t *testing.T, g *guest) (*fixture, *toolStore, agentstore.SandboxToolVersion) {
	t.Helper()
	f, ts := toolFixture(t, g)
	var res api.PublishSandboxToolResponse
	f.call(t, f.h.PublishTool, pro(), http.MethodPost, "/v1/sandbox-tools", publishBody, "", &res)
	ts.readyCheckpoint(ts.current().Progress.SourceCheckpointID)
	v := step(t, f, ts)
	ts.setSession(v.Progress.CleanSessionID, agentstore.SandboxReady)
	return f, ts, step(t, f, ts)
}

func TestToolSecretCheck(t *testing.T) {
	var many []secretFile
	for i := range api.SandboxToolSecretFilesMax + 1 {
		many = append(many, secretFile{"/workspace/" + strconv.Itoa(i), "nothing"})
	}
	status := func(code int) func(http.ResponseWriter, *api.SandboxForegroundExecResult) bool {
		return func(w http.ResponseWriter, _ *api.SandboxForegroundExecResult) bool {
			api.WriteProblem(w, api.NewProblem(code, api.CodeInternal, "Refused", "refused"))
			return true
		}
	}
	result := func(change func(*api.SandboxForegroundExecResult)) func(http.ResponseWriter, *api.SandboxForegroundExecResult) bool {
		return func(_ http.ResponseWriter, res *api.SandboxForegroundExecResult) bool { change(res); return false }
	}
	for name, tc := range map[string]struct {
		g *guest
		// code is the version's failure, "" for a checked one, and "wait"
		// for one asked again.
		code, message, outcome string
	}{
		"no file":      {g: &guest{}},
		"allowed line": {g: &guest{secrets: []secretFile{{"/workspace/a.py", "k = '" + fakeKey + "' # gregale:allow-secret\n"}}}},
		"found": {g: &guest{secrets: []secretFile{{"/workspace/a.py", "import x\nx.Client(api_key='" + fakeKey + "')\n"},
			{"/home/app/bad\tname", fakeKey}, {"/root/c", fakeKey}, {"/root/d", fakeKey}}},
			code:    api.SandboxToolErrSecretFound,
			message: `/workspace/a.py:2 (anthropic), "/home/app/bad\tname":1 (anthropic), /root/c:1 (anthropic) and 1 more`},
		"too many files": {g: &guest{secrets: many}, code: api.SandboxToolErrSecretCheck, message: "more than 50 files"},
		"no grep": {g: &guest{search: result(func(r *api.SandboxForegroundExecResult) { r.ExitCode = sandboxes.ToolSecretNoTools })},
			code: api.SandboxToolErrSecretCheck, message: "lacks find, grep"},
		"unreadable": {g: &guest{search: result(func(r *api.SandboxForegroundExecResult) { r.Stdout = "/workspace/gone\n" })},
			code: api.SandboxToolErrSecretCheck, message: "could not read /workspace/gone"},
		"refused": {g: &guest{search: status(http.StatusForbidden)}, code: api.SandboxToolErrSecretCheck,
			message: "could not check", outcome: api.SandboxToolCallErrDispatch},
		"unavailable": {g: &guest{search: status(http.StatusBadGateway)}, code: "wait"},
		"slow":        {g: &guest{search: result(func(r *api.SandboxForegroundExecResult) { r.TimedOut = true })}, code: "wait"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, v := bootClean(t, tc.g)
			switch tc.code {
			case "":
				if v.Step != api.SandboxToolStepReadyCheckpoint || v.Progress.ReadyCheckpointID == "" {
					t.Fatalf("a clean version stopped: %+v", v)
				}
				return
			case "wait":
				if v.Step != api.SandboxToolStepCleanBoot || v.Progress.ReadyCheckpointID != "" {
					t.Fatalf("an unchecked version went on: %+v", v)
				}
				return
			}
			if v.Step != api.SandboxToolStepCleanup || v.ErrorCode != tc.code || v.Progress.ReadyCheckpointID != "" ||
				!strings.Contains(v.ErrorMessage, tc.message) || v.Progress.FailureOutcome != tc.outcome {
				t.Fatalf("version = %+v", v)
			}
			if strings.Contains(v.ErrorMessage, fakeKey) {
				t.Fatal("the message holds the credential")
			}
		})
	}
}

func TestToolSecretCheckGivesUpOnASlowSearch(t *testing.T) {
	g := &guest{search: func(_ http.ResponseWriter, res *api.SandboxForegroundExecResult) bool {
		res.TimedOut = true
		return false
	}}
	f, ts, v := bootClean(t, g)
	f.h.Now = func() time.Time { return v.CreatedAt.Add(time.Duration(api.SandboxToolSecretRetrySec+1) * time.Second) }
	if v = step(t, f, ts); v.ErrorCode != api.SandboxToolErrSecretCheck || !strings.Contains(v.ErrorMessage, "in time") {
		t.Fatalf("version = %+v", v)
	}
}

// The search itself, run by this machine's shell on a real tree.
func TestToolSecretScript(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"a.py":                          "Client('" + fakeKey + "')",
		"sp ace/b\\c":                   "x\n" + fakeKey + "\n",
		".git/config":                   "url = https://x:" + "ghp" + "_" + strings.Repeat("aB3", 12) + "@github.com/a/b",
		".git/objects/ab":               fakeKey,
		"node_modules/p/k.js":           fakeKey,
		"venv/lib/site-packages/t/k.py": fakeKey,
		"binary":                        "\x00" + fakeKey,
		"big":                           fakeKey + strings.Repeat("a", api.SandboxToolSecretFileMaxBytes),
		"prefix only":                   "sk-" + "ant- is how a key starts",
		"clean":                         "nothing",
	} {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.Command("/bin/sh", "-c", sandboxes.ToolSecretScript, "sh", secretscan.CredentialText(), secretscan.CredentialExpression(),
		strconv.Itoa(api.SandboxToolSecretFileMaxBytes/512), filepath.Join(dir, "missing"), dir).Output()
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(string(out)), "\n")
	slices.Sort(got)
	want := []string{dir + "/.git/config", dir + "/a.py", dir + `/sp ace/b\c`}
	if !slices.Equal(got, want) {
		t.Fatalf("listed %q, want %q", got, want)
	}
}
