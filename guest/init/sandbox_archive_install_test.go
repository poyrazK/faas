package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

func TestSandboxArchiveInstallRoundTrip(t *testing.T) {
	const limit = 1 << 20
	fixture := t.TempDir()
	if err := os.Mkdir(filepath.Join(fixture, "inputs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixture, "inputs", "message.txt"), []byte("hello from Gregale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixture, "run.sh"), []byte("#!/bin/sh\nmkdir -p results/nested\ncat inputs/message.txt > results/nested/report.txt\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := workspacearchive.Create(&archive, fixture, limit, 10); err != nil {
		t.Fatal(err)
	}

	f := newSandboxFixture(t)
	req := sandboxproto.Request{Op: sandboxproto.OpArchiveInstall, Path: "fixture", MaxBytes: limit, MaxEntries: 10}
	var installed sandboxproto.ArchiveResult
	f.call(t, req, bytes.NewReader(archive.Bytes()), nil).decode(t, &installed)
	if installed.Entries != 3 {
		t.Fatalf("installed %+v", installed)
	}
	run := execReq("./run.sh")
	run.Workdir = "fixture"
	var execution sandboxproto.ExecResult
	result := f.call(t, run, nil, nil)
	result.decode(t, &execution)
	if execution.ExitCode != 0 {
		t.Fatalf("execution %+v: %s", execution, result.stderr.String())
	}
	result = f.call(t, sandboxproto.Request{Op: sandboxproto.OpArchiveCreate, Path: "fixture/results", MaxBytes: limit}, nil, nil)
	var exported sandboxproto.ArchiveResult
	result.decode(t, &exported)
	if exported.Bytes != int64(result.data.Len()) || exported.SHA256 != fmt.Sprintf("%x", sha256.Sum256(result.data.Bytes())) {
		t.Fatalf("archive receipt %+v", exported)
	}
	destination := t.TempDir()
	root, err := os.OpenRoot(destination)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := workspacearchive.Extract(&result.data, root, limit, 10); err != nil {
		t.Fatal(err)
	}
	if got, err := root.ReadFile("nested/report.txt"); err != nil || string(got) != "hello from Gregale\n" {
		t.Fatalf("report = %q, %v", got, err)
	}

	if got := f.call(t, req, bytes.NewReader(archive.Bytes()), nil); got.code() != sandboxproto.CodeExists {
		t.Fatalf("second import = %v", got.err)
	}
	req.Path = "existing"
	if err := os.Mkdir(filepath.Join(f.workspace, req.Path), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := f.call(t, req, bytes.NewReader(archive.Bytes()), nil); got.code() != sandboxproto.CodeExists {
		t.Fatalf("import onto an empty directory = %v", got.err)
	}
	if entries, err := os.ReadDir(filepath.Join(f.workspace, req.Path)); err != nil || len(entries) != 0 {
		t.Fatalf("existing directory = %v, %v", entries, err)
	}

	req.Path = "interrupted"
	incomplete := archive.Bytes()[:archive.Len()-8]
	if got := f.call(t, req, bytes.NewReader(incomplete), nil); got.code() != sandboxproto.CodeInvalidRequest {
		t.Fatalf("interrupted import = %v", got.err)
	}
	entries, err := os.ReadDir(f.workspace)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() == req.Path || strings.HasPrefix(entry.Name(), ".gregale-import-") {
			t.Errorf("interrupted import left %s behind", entry.Name())
		}
	}
}
