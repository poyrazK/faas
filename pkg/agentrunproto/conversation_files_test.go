package agentrunproto

// adr: 20261224213000 — amendment 6: files users sent have an allowance of
// their own, and the largest request still fits its frame.

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestConversationFilesAllowance(t *testing.T) {
	sent := File{Path: ConversationFilesDir + "/1/a.bin", Content: bytes.Repeat([]byte{0xff}, api.AgentConversationTurnFileBytesMax)}
	input := File{Path: "inputs.json", Content: bytes.Repeat([]byte{0xff}, api.AgentRunInputFilesMaxBytes)}
	if err := validateFiles([]File{sent, input}); err != nil {
		t.Fatalf("both at their most: %v", err)
	}
	if err := validateFiles([]File{sent, {Path: ConversationFilesDir + "/2/b", Content: []byte("x")}}); err == nil {
		t.Error("too much in the conversation's files was accepted")
	}
	if err := validateFiles([]File{input, {Path: "more", Content: []byte("x")}}); err == nil {
		t.Error("too much in other inputs was accepted")
	}
	body, err := json.Marshal(Request{Files: []File{sent, input}})
	if err != nil {
		t.Fatal(err)
	}
	if len(body) > maxRequestFrameBytes || maxRequestFrameBytes >= MaxStartMessageBytes {
		t.Errorf("request %d, frame %d, message %d", len(body), maxRequestFrameBytes, MaxStartMessageBytes)
	}
}

func TestPlainFileName(t *testing.T) {
	for name, want := range map[string]bool{"a.txt": true, "Screenshot at 9.41\u202fAM.png": true, "é": true, strings.Repeat("a", 200): true,
		"": false, ".env": false, "..": false, "a/b": false, `a\b`: false, "a\nb": false, "a\x00": false, "\xff": false, strings.Repeat("a", 201): false} {
		if got := PlainFileName(name, 200); got != want {
			t.Errorf("%q: %v", name, got)
		}
		if want && ValidRelativePath(ConversationFilesDir+"/2000/"+name) != nil {
			t.Errorf("%q cannot reach the guest", name)
		}
	}
}
