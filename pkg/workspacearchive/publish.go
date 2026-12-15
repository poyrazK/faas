package workspacearchive

import (
	"io/fs"
	"os"
	"path/filepath"
)

// Publish renames one entry inside an opened parent directory to a new name.
// The destination must be absent at the moment of publication.
func Publish(parent *os.Root, stage, destination string) error {
	if !fs.ValidPath(stage) || stage == "." || filepath.Base(stage) != stage ||
		!fs.ValidPath(destination) || destination == "." || filepath.Base(destination) != destination {
		return fs.ErrInvalid
	}
	return renameExclusive(parent, stage, destination)
}
