package wsync

import (
	"fmt"
	"io/fs"
	"syscall"
)

func statKey(name string, info fs.FileInfo) StatKey {
	k := StatKey{Path: name, Size: info.Size(), MtimeNs: info.ModTime().UnixNano()}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		k.Dev, k.Ino = uint64(st.Dev), st.Ino //nolint:gosec // a device number is never negative
		k.CtimeNs = st.Ctimespec.Nano()
	}
	return k
}

// dirID holds the time the directory was made too, so no other one has it.
func dirID(info fs.FileInfo) (id string, sure bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", false
	}
	return fmt.Sprintf("%d-%d", st.Ino, st.Birthtimespec.Nano()), true
}
