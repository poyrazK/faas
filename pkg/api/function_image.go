package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/lazyregexp"
)

// FunctionImage is what a function adds to its runtime's base image
// (ADR-20261225170000): system packages, then commands. Both run in the
// builder microVM as root, on the runtime's base, before the function's
// source is copied in.
type FunctionImage struct {
	// Packages are system packages of the runtime's distribution: Debian on
	// node24 and python312, Alpine on node22 and go124-alpine, Wolfi on
	// python313. A name may carry the distribution's own version pin,
	// "name=version".
	Packages []string `json:"packages,omitempty" yaml:"packages,omitempty"`
	// Run are shell commands, one image layer each.
	Run []string `json:"run,omitempty" yaml:"run,omitempty"`
}

// FunctionImageMarkerPath is a file the builder adds after an image's last
// command. The layers of a built function up to the first one that holds it
// are the image's; imaged keeps those whole and only /app from the ones above.
const FunctionImageMarkerPath = "etc/gregale/function-image"

// functionImagePackage admits distribution package names and version pins
// and nothing a shell would read as anything but one word.
var functionImagePackage = lazyregexp.New(`^[a-z0-9][a-zA-Z0-9+._-]*(=[a-zA-Z0-9][a-zA-Z0-9+._:~-]*)?$`)

// functionImageManagers maps the runtimes whose base can grow to its package
// manager. go124 and binary have a minimal base without one.
var functionImageManagers = map[string]string{
	"node22": "apk", "node24": "apt", "python312": "apt", "python313": "apk", "go124-alpine": "apk",
}

// IsZero reports an image that adds nothing.
func (i *FunctionImage) IsZero() bool {
	return i == nil || len(i.Packages) == 0 && len(i.Run) == 0
}

// Equal compares what the two images add, in order.
func (i *FunctionImage) Equal(other *FunctionImage) bool {
	if i.IsZero() || other.IsZero() {
		return i.IsZero() == other.IsZero()
	}
	return slices.Equal(i.Packages, other.Packages) && slices.Equal(i.Run, other.Run)
}

// SHA256 identifies the image to the builder guest, which echoes it; "" when
// it adds nothing.
func (i *FunctionImage) SHA256() string {
	if i.IsZero() {
		return ""
	}
	raw, err := json.Marshal(i)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Validate checks the image against the limits and the function's runtime;
// an empty runtime (not chosen yet) is checked later, by the deploy.
func (i *FunctionImage) Validate(runtime string) error {
	if i.IsZero() {
		return nil
	}
	if runtime != "" && functionImageManagers[runtime] == "" {
		return fmt.Errorf("image: the %s runtime has a minimal base that cannot be extended; use node22, node24, python312, python313 or go124-alpine", runtime)
	}
	if len(i.Packages) > FunctionImageMaxPackages {
		return fmt.Errorf("image.packages has %d entries; the limit is %d (FunctionImageMaxPackages)", len(i.Packages), FunctionImageMaxPackages)
	}
	if len(i.Run) > FunctionImageMaxCommands {
		return fmt.Errorf("image.run has %d commands; the limit is %d (FunctionImageMaxCommands)", len(i.Run), FunctionImageMaxCommands)
	}
	for n, pkg := range i.Packages {
		if len(pkg) > FunctionImagePackageMaxBytes || !functionImagePackage.MatchString(pkg) {
			return fmt.Errorf("image.packages[%d] %q is not a package name or name=version", n, pkg)
		}
	}
	for n, command := range i.Run {
		switch {
		case strings.TrimSpace(command) == "":
			return fmt.Errorf("image.run[%d] is empty", n)
		case len(command) > FunctionImageCommandMaxBytes:
			return fmt.Errorf("image.run[%d] is %d bytes; the limit is %d (FunctionImageCommandMaxBytes)", n, len(command), FunctionImageCommandMaxBytes)
		case strings.ContainsRune(command, 0):
			return fmt.Errorf("image.run[%d] contains a NUL byte", n)
		}
	}
	return nil
}

// Commands returns the shell commands that build the image on runtime's
// base, the package install first.
func (i *FunctionImage) Commands(runtime string) ([]string, error) {
	if i.IsZero() {
		return nil, nil
	}
	if err := i.Validate(runtime); err != nil {
		return nil, err
	}
	var out []string
	if len(i.Packages) > 0 {
		names := strings.Join(i.Packages, " ")
		switch functionImageManagers[runtime] {
		case "apt":
			out = append(out, "apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends "+names+" && rm -rf /var/lib/apt/lists/*")
		case "apk":
			out = append(out, "apk add --no-cache "+names)
		default:
			return nil, fmt.Errorf("image: no package manager is known for runtime %q", runtime)
		}
	}
	return append(out, i.Run...), nil
}
