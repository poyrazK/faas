package wsync

import (
	"io/fs"
	"strconv"
	"syscall"
)

func statKey(name string, info fs.FileInfo) StatKey {
	k := StatKey{Path: name, Size: info.Size(), MtimeNs: info.ModTime().UnixNano()}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		k.Dev, k.Ino = uint64(st.Dev), st.Ino //nolint:unconvert // Dev is uint64 on amd64, not on every arch
		k.CtimeNs = st.Ctim.Nano()
	}
	return k
}

func dirID(info fs.FileInfo) (id string, sure bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", false
	}
	return strconv.FormatUint(st.Ino, 10), false
}
