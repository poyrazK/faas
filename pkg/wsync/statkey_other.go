//go:build !linux && !darwin

package wsync

import "io/fs"

// statKey has no inode or change time here, so a cached hash rests on the
// size and modification time alone.
func statKey(name string, info fs.FileInfo) StatKey {
	return StatKey{Path: name, Size: info.Size(), MtimeNs: info.ModTime().UnixNano()}
}

func dirID(fs.FileInfo) (id string, sure bool) { return "", false }
