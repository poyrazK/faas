package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteReadinessReceiptKeepsExistingEvidence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "drill.json")
	original := []byte("{\"drill_state\":\"passed\"}\n")
	if err := writePrivateReplicaJSON(path, original, nil); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatalf("receipt is missing or accessible to other users: %v, %v", info, err)
	}
	if err := writePrivateReplicaJSON(path, []byte("{}\n"), nil); !errors.Is(err, os.ErrExist) {
		t.Fatalf("receipt writer did not protect the existing file: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(original) {
		t.Fatalf("existing receipt changed: %s, %v", got, err)
	}
}
