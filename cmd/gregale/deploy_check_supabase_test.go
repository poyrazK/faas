package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeployCheckSupabaseReadOnlyJSON(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "app.ts"), []byte("import { createClient } from '@supabase/supabase-js'; supabase.auth.getUser();"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("SUPABASE_SECRET_KEY=never-print-fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	previous := jsonOutput
	jsonOutput = true
	defer func() { jsonOutput = previous }()
	var output bytes.Buffer
	t.Setenv("FAAS_API", "https://not-used.invalid")
	if code := captureStdoutSwap(t, &output, func() int {
		return cmdDeployCheck([]string{"--supabase", "--path", root})
	}); code != 0 {
		t.Fatalf("exit %d: %s", code, output.String())
	}
	if strings.Contains(output.String(), "never-print-fixture") || strings.Contains(output.String(), ".env") {
		t.Fatalf("credential file leaked into result: %s", output.String())
	}
	var report supabaseSourceReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Verification != "source_only" || len(report.Findings) != 2 {
		t.Fatalf("unexpected report: %+v", report)
	}
}
