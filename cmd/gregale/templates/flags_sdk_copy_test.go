package templates

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestFlagsNodeSDKCopyIsCurrent keeps the flags-node starter's vendored SDK
// equal to the Node SDK's source, so a new starter never ships an old SDK.
func TestFlagsNodeSDKCopyIsCurrent(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "..", "..", "sdk", "node", "src", "flags.ts"))
	if err != nil {
		t.Fatal(err)
	}
	vendored, err := FS.ReadFile("flags-node/gregale-flags.mts")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(source, vendored) {
		t.Fatal("cmd/gregale/templates/flags-node/gregale-flags.mts differs from sdk/node/src/flags.ts; copy it again")
	}
}
