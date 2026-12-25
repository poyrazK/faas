package journeys

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// TestHarnessSoldScript runs the sold agents' script as a run does: it
// answers, and it fails when its input says so.
func TestHarnessSoldScript(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed")
	}
	if len(soldScript) > api.AgentHarnessArgMaxBytes {
		t.Fatalf("the script is %d bytes; a harness argument holds %d", len(soldScript), api.AgentHarnessArgMaxBytes)
	}
	script := strings.Replace(soldScript, "time.sleep(5)", "", 1)
	for _, exit := range []int{0, 1} {
		dir := t.TempDir()
		event, result := filepath.Join(dir, "event.json"), filepath.Join(dir, "result.json")
		raw, _ := json.Marshal(map[string]any{"note": "hello", "exit": exit})
		if err := os.WriteFile(event, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		err := exec.Command(python, "-c", script, event, result).Run()
		code := 0
		var failed *exec.ExitError
		if errors.As(err, &failed) {
			code = failed.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		var got struct{ Echo string }
		if raw, err = os.ReadFile(result); err != nil || json.Unmarshal(raw, &got) != nil || got.Echo != "hello" || code != exit {
			t.Fatalf("exit %d, want %d; result %s, %v", code, exit, raw, err)
		}
	}
}
