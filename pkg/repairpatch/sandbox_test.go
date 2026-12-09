package repairpatch

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestValidateUsesBackgroundSandboxReceipt(t *testing.T) {
	for _, name := range []string{"uploaded patch", "proposal"} {
		t.Run(name, func(t *testing.T) {
			testBackgroundSandboxReceipt(t, name == "proposal")
		})
	}
}

func testBackgroundSandboxReceipt(t *testing.T, proposal bool) {
	t.Helper()
	const session = "/v1/sandboxes/session-id"
	tree := strings.Repeat("a", 40)
	artifact := []byte(`[{"path":"main.py","mode":"100644","content":"Zml4","additions":1,"deletions":1},{"path":"old.py","mode":"100755","additions":0,"deletions":2}]`)
	digest := sha256.Sum256(artifact)
	saved := Result{BaselineHTTP: 503, FixedHTTP: 200, TestedTree: tree, PublicationSHA256: hex.EncodeToString(digest[:])}
	input := Input{ExpectedHTTP: 503, BaseTree: strings.Repeat("b", 40), SameBase: true}
	diff := []byte("diff --git a/main.py b/main.py\n")
	files := map[string]string{"failed.tar.gz": "archive bytes"}
	var patch string
	var passing []byte
	if proposal {
		passing = []byte("passing source")
		files["passing.tar.gz"] = string(passing)
		input.PassingTree = strings.Repeat("c", 40)
		sum := sha256.Sum256(diff)
		saved.GeneratedPatchSHA256 = hex.EncodeToString(sum[:])
	} else {
		patch = "patch bytes"
		files["fix.diff"] = patch
	}
	payload, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("sandbox authorization was not forwarded")
			w.WriteHeader(401)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "PUT " + session + "/files":
			body, _ := io.ReadAll(r.Body)
			if name := r.URL.Query().Get("path"); files[name] != string(body) {
				t.Errorf("unexpected sandbox upload %q", name)
			}
			w.WriteHeader(204)
		case "GET " + session + "/files":
			switch r.URL.Query().Get("path") {
			case "publication.json":
				_, _ = w.Write(artifact)
			case "proposal.diff":
				if !proposal {
					t.Error("fetched a proposal for an uploaded patch")
				}
				_, _ = w.Write(diff)
			default:
				t.Error("unexpected sandbox artifact path")
			}
		case "POST " + session + "/exec":
			var request struct {
				Cmd        []string `json:"cmd"`
				Background bool     `json:"background"`
				RunAs      string   `json:"run_as"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || !request.Background ||
				request.RunAs != "root" || len(request.Cmd) != 5 || request.Cmd[2] != "-c" ||
				!strings.Contains(request.Cmd[3], "run_fastapi") || strings.Contains(request.Cmd[3], "patch bytes") {
				t.Error("hosted patch did not use the fixed background harness")
			}
			_ = json.NewEncoder(w).Encode(sandboxproto.ExecResult{Handle: "fixture-command"})
		case "GET " + session + "/exec/fixture-command":
			code := 0
			_ = json.NewEncoder(w).Encode(sandboxproto.ExecOutput{Command: sandboxproto.Command{Handle: "fixture-command", ExitCode: &code},
				Stdout: payload, StdoutOffset: int64(len(payload))})
		default:
			t.Errorf("unexpected sandbox request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	result, err := Validate(t.Context(), server.URL, "session-id", "fixture-token",
		input, patch, []byte("archive bytes"), nil, passing)
	if err != nil || result.TestedTree != tree || result.FixedHTTP != 200 || result.BaselineHTTP != 503 {
		t.Fatalf("unexpected sandbox receipt: %+v (%v)", result, err)
	}
	if len(result.Changes) != 2 || result.Changes[0].Path != "main.py" ||
		result.Changes[0].Content == nil || *result.Changes[0].Content != "Zml4" || result.Changes[1].Content != nil {
		t.Fatalf("unexpected sandbox artifact: %+v", result.Changes)
	}
	if proposal {
		if result.GeneratedPatch != string(diff) {
			t.Fatal("the validated proposal did not include the patch")
		}
		if _, err := ReadProposal(append(diff, ' '), saved.GeneratedPatchSHA256); err == nil {
			t.Fatal("accepted a proposal that did not match the sandbox receipt")
		}
	}

	if _, err := ReadChanges(append(artifact, ' '), hex.EncodeToString(digest[:])); err == nil {
		t.Fatal("accepted an artifact that did not match the sandbox receipt")
	}
}
