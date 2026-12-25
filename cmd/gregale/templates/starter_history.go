package templates

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"strings"
)

// WebAgentTemplate is the starter whose shipped versions are recorded, so
// `gregale agent update` can tell a file the developer changed from one that
// is only old.
const WebAgentTemplate = "web-agent"

// webAgentHistory maps each file to the fingerprint of every version main has
// had, oldest first. TestWebAgentHistory adds to it; never remove an entry.
//
//go:embed web_agent_history.json
var webAgentHistory []byte

// StarterFile is one file of a starter as this CLI ships it.
type StarterFile struct {
	Path    string
	Content []byte
	known   []string
}

// Fingerprint ignores CRLF line endings: Git on Windows writes them.
func Fingerprint(content []byte) string {
	sum := sha256.Sum256(bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n")))
	return hex.EncodeToString(sum[:])
}

// Current reports whether content is this file as shipped now.
func (f StarterFile) Current(content []byte) bool {
	return Fingerprint(content) == Fingerprint(f.Content)
}

// Shipped reports whether content is this file as some version shipped it.
func (f StarterFile) Shipped(content []byte) bool {
	return f.Current(content) || slices.Contains(f.known, Fingerprint(content))
}

// WebAgentFiles returns the starter's files in path order.
func WebAgentFiles() ([]StarterFile, error) {
	history := map[string][]string{}
	if err := json.Unmarshal(webAgentHistory, &history); err != nil {
		return nil, fmt.Errorf("read the web-agent history: %w", err)
	}
	var files []StarterFile
	err := fs.WalkDir(FS, WebAgentTemplate, func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := FS.ReadFile(name)
		if err != nil {
			return err
		}
		path := strings.TrimPrefix(name, WebAgentTemplate+"/")
		files = append(files, StarterFile{Path: path, Content: content, known: history[path]})
		return nil
	})
	return files, err
}
