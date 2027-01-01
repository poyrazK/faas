//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// adr: 20270101094500 — guest-init is root, and a files operation outside the
// workspace is not: it has the session user's permissions, so neither a path
// nor a link the sandboxed code planted reaches a file that user cannot,
// unless the caller asks for root. guest-init's own identity never changes.
func TestSandboxFilesAnywhereActAsTheUser(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root to become another user")
	}
	f := newSandboxFixture(t)
	f.srv.owner = sandboxUID
	dir, err := os.MkdirTemp("/tmp", "anywhere")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	secret, open := filepath.Join(dir, "secret"), filepath.Join(dir, "open")
	for _, err := range []error{
		os.Chmod(dir, 0o755), os.WriteFile(secret, []byte("root only"), 0o600), os.Mkdir(open, 0o755),
		os.Chown(open, sandboxUID, sandboxUID), os.Symlink(secret, filepath.Join(open, "planted")),
		os.Mkdir(filepath.Join(dir, "private"), 0o700), os.WriteFile(filepath.Join(dir, "private", "f"), nil, 0o644),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	as := func(req sandboxproto.Request, runAs string) *callResult {
		req.RunAs = runAs
		return f.call(t, req, strings.NewReader("new"), nil)
	}
	rename := outside(sandboxproto.OpFileRename, filepath.Join(open, "planted"))
	rename.To = filepath.Join(dir, "moved")
	for name, req := range map[string]sandboxproto.Request{
		"read":                  outside(sandboxproto.OpFileRead, secret),
		"read a planted link":   outside(sandboxproto.OpFileRead, filepath.Join(open, "planted")),
		"write a planted link":  outside(sandboxproto.OpFileWrite, filepath.Join(open, "planted")),
		"write":                 outside(sandboxproto.OpFileWrite, filepath.Join(dir, "new")),
		"mkdir":                 outside(sandboxproto.OpFileMkdir, filepath.Join(dir, "new")),
		"remove":                outside(sandboxproto.OpFileRemove, secret),
		"rename":                rename,
		"list another's folder": outside(sandboxproto.OpFileList, filepath.Join(dir, "private")),
	} {
		if r := as(req, ""); r.code() != sandboxproto.CodePermission {
			t.Errorf("%s as the user: %v, want %s", name, r.err, sandboxproto.CodePermission)
		}
	}
	if got, err := os.ReadFile(secret); err != nil || string(got) != "root only" {
		t.Fatalf("the file is %q, %v", got, err)
	}

	mine := filepath.Join(open, "mine")
	as(outside(sandboxproto.OpFileWrite, mine), "").decode(t, &sandboxproto.TransferResult{})
	info, err := os.Stat(mine)
	if err != nil {
		t.Fatal(err)
	}
	if st := info.Sys().(*syscall.Stat_t); st.Uid != sandboxUID || st.Gid != sandboxUID {
		t.Errorf("the user's file belongs to %d:%d", st.Uid, st.Gid)
	}
	// A folder it may not read is listed, without its entries.
	deep := outside(sandboxproto.OpFileList, dir)
	deep.Depth = 3
	var list sandboxproto.FileList
	as(deep, "").decode(t, &list)
	if got := entryPaths(list); !strings.Contains(got, filepath.Join(dir, "private")) || strings.Contains(got, "private/f") {
		t.Errorf("list: %s", got)
	}

	r := as(outside(sandboxproto.OpFileRead, secret), sandboxproto.RunAsRoot)
	r.decode(t, &sandboxproto.TransferResult{})
	if r.data.String() != "root only" {
		t.Errorf("read as root: %q", r.data.String())
	}
	// Every thread that changed ends; many calls make sure that none of them
	// was the process's first, which never does.
	for range 200 {
		as(outside(sandboxproto.OpFileStat, mine), "").decode(t, &sandboxproto.FileInfo{})
	}
	waitFor(t, "the changed threads to end", func() bool { return len(changedThreads(t)) == 0 })
}

// changedThreads are the process's threads that are not root in every way.
func changedThreads(t *testing.T) []string {
	t.Helper()
	tasks, err := filepath.Glob("/proc/self/task/*/status")
	if err != nil || len(tasks) == 0 {
		t.Fatalf("threads: %v, %v", tasks, err)
	}
	var changed []string
	for _, task := range tasks {
		if status, err := os.ReadFile(task); err == nil && !strings.Contains(string(status), "Uid:\t0\t0\t0\t0\n") {
			changed = append(changed, task)
		}
	}
	return changed
}

// A leftover kernel is found by its command line, and nothing else is killed.
func TestCodeKernelCommandLines(t *testing.T) {
	for cmdline, want := range map[string]bool{
		"python3\x00-m\x00ipykernel_launcher\x00-f\x00k.json": true,
		"python3\x00-m\x00bash_kernel\x00-f\x00k.json":        true,
		"/usr/bin/deno\x00jupyter\x00--kernel\x00":            true,
		"/usr/bin/deno\x00run\x00server.ts":                   false,
		"/bin/bash\x00-l":                                     false,
	} {
		if got := isCodeKernel(cmdline); got != want {
			t.Errorf("isCodeKernel(%q) = %v, want %v", cmdline, got, want)
		}
	}
}
