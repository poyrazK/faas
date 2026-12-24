// Package vmmdsandbox runs code under faas-vmmd.service's sandbox: the
// [Service] settings production renders for vmmd, applied to a transient
// systemd service.
//
// Tests and metal lanes normally run vmmd's code as a plain root process.
// The unit's settings change what that code can do: ProtectSystem=strict
// gives it a private, mostly read-only mount namespace, and
// RestrictSUIDSGID=yes installs a seccomp filter that answers every openat2
// call with ENOSYS. rc.411 took bhs-2's vmmd down on the second of these,
// which no test had seen. Properties picks the settings out of the rendered
// unit, so a new sandbox line reaches every test that uses this package, and
// RunTests reruns a test binary's own tests inside such a service.
//
// adr: 20261022184951 — native runtime snapshots live in a tree only vmmd writes (amendment 2).
package vmmdsandbox

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/daemonunitspec"
)

// innerEnv marks a test binary that RunTests started inside the sandbox.
const innerEnv = "FAAS_VMMD_SANDBOX_INNER"

var testName = regexp.MustCompile(`^Test\w*$`)

// passedOn matches the environment entries RunTests hands to the inner run.
var passedOn = regexp.MustCompile(`^(PATH|FAAS_TEST_\w+)=`)

// sandboxKeys are the production unit's [Service] settings that shape vmmd's
// mount namespace, privileges, syscall filters and filesystem view, and how
// it stops.
var sandboxKeys = map[string]bool{
	"ProtectSystem": true, "ProtectHome": true, "ReadWritePaths": true, "PrivateTmp": true,
	"ReadOnlyPaths": true, "InaccessiblePaths": true, "ProtectKernelLogs": true, "SystemCallFilter": true, "SystemCallErrorNumber": true,
	"NoNewPrivileges": true, "CapabilityBoundingSet": true, "AmbientCapabilities": true, "Delegate": true,
	"ProtectKernelModules": true, "ProtectKernelTunables": true, "ProtectControlGroups": true,
	"SystemCallArchitectures": true, "LockPersonality": true, "RestrictRealtime": true, "RestrictSUIDSGID": true,
	"RestrictAddressFamilies": true, "ProtectHostname": true, "ProtectClock": true, "KillMode": true,
	// /run/faas-ibridge holds the bridge sockets; ProtectSystem=strict leaves
	// it writable only as the unit's RuntimeDirectory.
	"RuntimeDirectory": true, "RuntimeDirectoryMode": true, "RuntimeDirectoryPreserve": true,
}

// Properties picks the sandbox settings out of a rendered vmmd unit's
// [Service] section as systemd-run properties (KEY=VALUE). Every
// ReadWritePaths entry becomes optional ("-"), because a test host may lack
// a production path and a missing one fails the start with 226/NAMESPACE;
// writable is appended to it as given.
func Properties(rendered []byte, writable []string) []string {
	var props []string
	sc := bufio.NewScanner(bytes.NewReader(rendered))
	inService := false
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			inService = line == "[Service]"
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !inService || !ok || !sandboxKeys[key] {
			continue
		}
		if key == "ReadWritePaths" {
			var paths []string
			for _, path := range strings.Fields(value) {
				paths = append(paths, "-"+strings.TrimPrefix(path, "-"))
			}
			value = strings.Join(append(paths, writable...), " ")
		}
		props = append(props, key+"="+value)
	}
	return props
}

// Inside reports whether this process is a test binary RunTests started.
func Inside() bool { return os.Getenv(innerEnv) == "1" }

// RunTests reruns the named tests of the running test binary inside a
// transient service carrying faas-vmmd.service's sandbox, as root (vmmd's
// user), and fails t unless each one passes there. It returns the inner
// run's verbose output.
//
// The binary is copied into a fresh directory under os.TempDir(), which the
// service may write and which serves as its TMPDIR, so the tests' scratch
// trees live on the filesystem they use outside the sandbox. PATH and the
// FAAS_TEST_ settings are passed on, and the directory that holds
// FAAS_TEST_JAIL_BASE is writable there, so a test that boots a VM can run inside. RunTests skips
// unless it runs as root under systemd, and inside the sandbox itself.
func RunTests(t *testing.T, names ...string) string {
	t.Helper()
	if Inside() {
		t.Skip("already inside the vmmd sandbox")
	}
	if os.Geteuid() != 0 {
		t.Skip("needs root to start a system service")
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		t.Skip("not running under systemd")
	}
	if len(names) == 0 {
		t.Fatal("vmmdsandbox: no tests named")
	}
	for _, name := range names {
		if !testName.MatchString(name) {
			t.Fatalf("vmmdsandbox: %q is not a test name", name)
		}
	}
	runner, err := exec.LookPath("systemd-run")
	if err != nil {
		t.Skipf("no systemd-run: %v", err)
	}
	unit, err := daemonunitspec.UnitByName("vmmd")
	if err != nil {
		t.Fatalf("vmmdsandbox: look up the vmmd unit: %v", err)
	}

	dir, err := os.MkdirTemp("", "faas-vmmd-sandbox-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	// The service runs as root; the tests' own trees check their modes.
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(dir, "tmp")
	if err := os.Mkdir(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, filepath.Base(self))
	if err := copyExecutable(self, binary); err != nil {
		t.Fatal(err)
	}

	writable := []string{dir}
	// Production keeps the jails, the kernel and the bases in one writable
	// tree, /srv/fc. A harness that moves the jails keeps them the same way.
	if tree := filepath.Dir(os.Getenv("FAAS_TEST_JAIL_BASE")); filepath.IsAbs(tree) && tree != "/" {
		writable = append(writable, tree)
	}
	props := Properties(unit.Render(), writable)
	if !slices.Contains(props, "ProtectSystem=strict") || !slices.Contains(props, "RestrictSUIDSGID=yes") {
		t.Fatalf("vmmdsandbox: faas-vmmd.service no longer renders ProtectSystem=strict and RestrictSUIDSGID=yes; revisit this helper: %v", props)
	}
	var id [4]byte
	_, _ = rand.Read(id[:])
	name := "faas-test-vmmd-sandbox-" + hex.EncodeToString(id[:]) + ".service"
	args := []string{"--quiet", "--wait", "--pipe", "--collect", "--service-type=exec", "--unit=" + name,
		"--setenv=" + innerEnv + "=1", "--setenv=TMPDIR=" + scratch}
	// What the caller's harness was told: where the test kernel, base and
	// Firecracker are.
	for _, kv := range os.Environ() {
		if passedOn.MatchString(kv) {
			args = append(args, "--setenv="+kv)
		}
	}
	if wd, err := os.Getwd(); err == nil {
		// The package directory, for testdata; "-" tolerates a home
		// checkout that ProtectHome hides.
		args = append(args, "--property=WorkingDirectory=-"+wd)
	}
	for _, prop := range props {
		args = append(args, "--property="+prop)
	}
	run := "^(" + strings.Join(names, "|") + ")$"
	args = append(args, "--", binary, "-test.run="+run, "-test.v", "-test.count=1", "-test.timeout=10m")

	ctx, cancel := context.WithTimeout(context.Background(), 11*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, runner, args...).CombinedOutput()
	t.Logf("inside %s:\n%s", name, out)
	if err != nil {
		_ = exec.Command("systemctl", "stop", name).Run()
		_ = exec.Command("systemctl", "reset-failed", name).Run()
		t.Fatalf("vmmdsandbox: tests failed inside the vmmd sandbox: %v", err)
	}
	for _, test := range names {
		if !strings.Contains(string(out), "--- PASS: "+test+" ") {
			t.Errorf("vmmdsandbox: %s did not pass inside the vmmd sandbox", test)
		}
	}
	return string(out)
}

func copyExecutable(from, to string) (err error) {
	src, err := os.Open(from) //nolint:forbidigo // the running test binary, from os.Executable
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := dst.Close(); err == nil {
			err = cerr
		}
	}()
	if _, err := io.Copy(dst, src); err != nil {
		return fmt.Errorf("vmmdsandbox: copy %s: %w", from, err)
	}
	return nil
}
