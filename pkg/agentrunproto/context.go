package agentrunproto

import (
	"encoding/hex"
	"strings"
)

// Context drives (ADR-20261027090019 §3) are read-only ext4 images of an
// agent context version: the source image, and the dependency image when
// the context declares deps sources. They follow the input drive, so the
// guest sees the source image as drive ContextSourceDrive and the
// dependency image as the next one. guest-init mounts them read-only and
// overlays source over dependencies under the run's working directory;
// writes land in the run's own scratch and never reach the images.
//
// A context that names packages (ADR-20261218233807 §2) has a third image,
// the package image, attached last and mounted read-only at ContextMount.

const (
	// ContextSourceDrive is the source image's place after the base, the
	// agent layer and the input drive.
	ContextSourceDrive = 3
	// ContextDepsDrive is the dependency image's place.
	ContextDepsDrive = 4
	// ContextImageSource, ContextImageDeps and ContextImagePackages are the
	// image kinds in a context image's storage key.
	ContextImageSource   = "src"
	ContextImageDeps     = "deps"
	ContextImagePackages = "pkg"
	// ContextMount is where the guest mounts the package image.
	ContextMount = "/context"
	// ContextOwnerID owns every file in a context image: the user a run's
	// harness runs as, so it can edit the tree it sees.
	ContextOwnerID = 1000
)

// Context says which context drives a run's VM carries.
type Context struct {
	// Deps: the dependency image is attached too.
	Deps bool `json:"deps,omitempty"`
	// Packages: the package image is attached too, after the others.
	Packages bool `json:"packages,omitempty"`
}

// PackagesDrive is the package image's place: after the source image and,
// when there is one, the dependency image.
func (c Context) PackagesDrive() int {
	if c.Deps {
		return ContextDepsDrive + 1
	}
	return ContextDepsDrive
}

// ContextImageKey is the storage key of an account's context image of kind
// under its content key.
func ContextImageKey(accountID, kind, key string) string {
	return "agent-contexts/" + accountID + "/images/" + kind + "/" + key + ".ext4"
}

// ValidContextImageKey reports whether key names one of the account's
// context images of kind and nothing else, so a start frame can attach
// neither another artifact nor another account's context.
func ValidContextImageKey(key, accountID, kind string) bool {
	if accountID == "" || (kind != ContextImageSource && kind != ContextImageDeps && kind != ContextImagePackages) {
		return false
	}
	rest, ok := strings.CutPrefix(key, "agent-contexts/"+accountID+"/images/"+kind+"/")
	digest, isImage := strings.CutSuffix(rest, ".ext4")
	raw, err := hex.DecodeString(digest)
	return ok && isImage && err == nil && len(raw) == 32 && digest == strings.ToLower(digest)
}
