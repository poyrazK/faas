package mcpmanagement

import (
	"bytes"
	"os"
	"testing"
)

// A deployment continuation must survive a bridge restart: the cursor key
// lives in the durable state, per grant namespace.
func TestDeploymentCursorKeySurvivesRestart(t *testing.T) {
	store, path, key := testStateStore(t)
	first := &management{opts: Options{planStore: store, planNamespace: "grant-a"}}
	sealer, err := first.loadDeploymentCursorCipher()
	if err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatal("starting the bridge wrote state")
	}
	if err := first.saveDeploymentCursorKey(); err != nil {
		t.Fatal(err)
	}
	blob := sealer.Seal(nil, nil, []byte("cursor\x00ds1.x"), []byte("app"))
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := OpenStateStore(path, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	restored := &management{opts: Options{planStore: next, planNamespace: "grant-a"}}
	opener, err := restored.loadDeploymentCursorCipher()
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := opener.Open(nil, nil, blob, []byte("app")); err != nil || string(plain) != "cursor\x00ds1.x" {
		t.Fatalf("restarted bridge could not open continuation: %v", err)
	}
	other := &management{opts: Options{planStore: next, planNamespace: "grant-b"}}
	foreign, err := other.loadDeploymentCursorCipher()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := foreign.Open(nil, nil, blob, []byte("app")); err == nil {
		t.Fatal("another grant opened the continuation")
	}
}
