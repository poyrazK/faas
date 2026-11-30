package nodetrace

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

// The checked-in bundle is the one `make node-trace-bundle` builds from the
// lockfile and trace.js beside it.
func TestScriptMatchesInputs(t *testing.T) {
	h := sha256.New()
	for _, name := range []string{"package-lock.json", "trace.js"} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		h.Write(data)
	}
	want := "// gregale-node-trace inputs-sha256=" + hex.EncodeToString(h.Sum(nil)) + "\n"
	if !strings.HasPrefix(Script, want) {
		first, _, _ := strings.Cut(Script, "\n")
		t.Fatalf("trace.cjs was built from other inputs (%s); run make node-trace-bundle", first)
	}
}
