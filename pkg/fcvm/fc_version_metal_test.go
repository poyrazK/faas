//go:build metal

package fcvm

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"
)

// The metal tests launch whatever `firecracker` and `jailer` PATH resolves,
// while FAAS_TEST_FC_VERSION only labels snapshots and the vmmd server with a
// version. On gregale-test PATH resolved v1.10.0 while every run said 1.17.0,
// and a day of evidence (vsock corruption, kernel and spoof-guard results)
// turned out to be about the wrong Firecracker (2026-12-03). A run whose
// binaries differ from the version it claims now fails instead.
var metalFCVersion struct {
	once sync.Once
	err  error
}

func requireMetalFirecrackerVersion(t *testing.T) {
	t.Helper()
	metalFCVersion.once.Do(func() {
		metalFCVersion.err = checkMetalFirecrackerVersion(os.Getenv("FAAS_TEST_FC_VERSION"))
	})
	if metalFCVersion.err != nil {
		t.Fatal(metalFCVersion.err)
	}
}

func checkMetalFirecrackerVersion(want string) error {
	if want == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, bin := range []string{FirecrackerBin, "jailer"} {
		got, err := binaryVersion(ctx, bin)
		if err != nil {
			return err
		}
		if got != want {
			path, _ := exec.LookPath(bin)
			return fmt.Errorf("FAAS_TEST_FC_VERSION=%s but %s on PATH (%s) is v%s; put a directory whose firecracker and jailer are v%s first on PATH",
				want, bin, path, got, want)
		}
	}
	return nil
}

// binaryVersion reads the last field of the first line of `<bin> --version`
// ("Firecracker v1.17.0", "Jailer v1.17.0") without its "v".
func binaryVersion(ctx context.Context, bin string) (string, error) {
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return "", fmt.Errorf("%s --version: %w", bin, err)
	}
	line, _, _ := bytes.Cut(out, []byte("\n"))
	fields := bytes.Fields(line)
	if len(fields) == 0 {
		return "", fmt.Errorf("%s --version: unexpected output %q", bin, out)
	}
	return string(bytes.TrimPrefix(fields[len(fields)-1], []byte("v"))), nil
}
