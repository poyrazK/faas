package main

import (
	"encoding/binary"
	"errors"
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

func bucketSyncFilesystemBlockBytes(space unix.Statfs_t) uint64 {
	return uint64(space.Bsize)
}

func bucketSyncFilesystemPool(device uint64, space unix.Statfs_t) (uint64, error) {
	if unix.ByteSliceToString(space.Fstypename[:]) != "apfs" {
		return uint64(uint32(device)), nil
	}
	source := unix.ByteSliceToString(space.Mntfromname[:])
	// APFS exports the volumes of diskN as diskNsV. Mounted snapshots
	// can have a name before the device or an additional slice suffix.
	if i := strings.LastIndex(source, "@/dev/"); i >= 0 {
		source = source[i+1:]
	}
	disk, ok := strings.CutPrefix(strings.TrimPrefix(source, "/dev/"), "disk")
	container, slices, hasSlices := strings.Cut(disk, "s")
	containerID, err := strconv.ParseUint(container, 10, 32)
	if !ok || !hasSlices || err != nil {
		return 0, errors.New("could not identify the destination APFS container")
	}
	for slice := range strings.SplitSeq(slices, "s") {
		number, err := strconv.ParseUint(slice, 10, 32)
		if err != nil || number == 0 {
			return 0, errors.New("could not identify the destination APFS volume")
		}
	}
	// Keep the container numbers separate from ordinary Darwin dev_t keys.
	return 1<<63 | containerID, nil
}

func bucketSyncStagePrivateBytes(parent *os.Root, name string, expected os.FileInfo, allocated uint64) uint64 {
	file, err := openBucketSyncRetainedStage(parent, name, expected, os.O_RDONLY)
	if err != nil {
		return 0
	}
	defer file.Close()
	var space unix.Statfs_t
	if err := unix.Fstatfs(int(file.Fd()), &space); err != nil {
		return 0
	}
	if unix.ByteSliceToString(space.Fstypename[:]) != "apfs" {
		return allocated
	}

	// ATTR_CMNEXT_PRIVATESIZE reports bytes that are exclusive to this
	// file, excluding blocks held by APFS clones and snapshots.
	const privateSize = 0x00000008
	attributes := unix.Attrlist{Bitmapcount: 5, Commonattr: unix.ATTR_CMN_RETURNED_ATTRS, Forkattr: privateSize}
	// getattrlist packs a uint32 length, five returned attribute masks,
	// then the requested off_t. Each field is aligned to four bytes.
	var buffer [32]byte
	_, _, errno := unix.Syscall6(unix.SYS_FGETATTRLIST, file.Fd(), uintptr(unsafe.Pointer(&attributes)), //nolint:gosec // G103: x/sys has no fgetattrlist wrapper.
		uintptr(unsafe.Pointer(&buffer)), uintptr(len(buffer)), unix.FSOPT_ATTR_CMN_EXTENDED, 0) //nolint:gosec // G103: the kernel writes to this fixed-size buffer.
	runtime.KeepAlive(file)
	if errno != 0 || binary.NativeEndian.Uint32(buffer[:4]) != uint32(len(buffer)) ||
		binary.NativeEndian.Uint32(buffer[20:24])&privateSize == 0 {
		return 0
	}
	bytes := binary.NativeEndian.Uint64(buffer[24:])
	if bytes > math.MaxInt64 {
		return 0
	}
	return min(allocated, bytes)
}

func bucketSyncStageChangeTime(stat *syscall.Stat_t) syscall.Timespec {
	return stat.Ctimespec
}
