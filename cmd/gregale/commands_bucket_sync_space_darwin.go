package main

import (
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	bucketSyncAPFSPoolFlag         uint64 = 1 << 63
	bucketSyncDirectorySearchFlags        = unix.O_SEARCH
	bucketSyncStageLinkFlags              = unix.UF_IMMUTABLE | unix.SF_IMMUTABLE | unix.UF_APPEND | unix.SF_APPEND

	// Darwin's sys/unistd.h defines separate rights for adding a file
	// (_WRITE_OK), adding a directory (_APPEND_OK), and deleting an entry.
	// The creation checks also request _EXECUTE_OK to search the directory.
	bucketSyncCreateFileAccess      = 1<<10 | 1<<11
	bucketSyncCreateDirectoryAccess = 1<<13 | 1<<11
	bucketSyncDeleteAccess          = 1 << 12 // _DELETE_OK
)

func bucketSyncStageUnlinkBlocked(parent *os.Root, name string) bool {
	return bucketSyncAccessBlocked(parent, name, bucketSyncDeleteAccess)
}

func bucketSyncStageRemovalBlocked(_ *os.Root, _ string, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Flags&(bucketSyncStageLinkFlags|unix.SF_NOUNLINK) != 0
}

func bucketSyncStageLinkBlocked(_ *os.Root, _ string, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Flags&bucketSyncStageLinkFlags != 0
}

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
	return bucketSyncAPFSPoolFlag | containerID, nil
}

func probeBucketSyncPoolAvailable(ctx context.Context, pool uint64) (uint64, error) {
	if pool&bucketSyncAPFSPoolFlag == 0 {
		return 0, errors.New("container capacity is unavailable for this filesystem")
	}
	container := fmt.Sprintf("disk%d", pool&^bucketSyncAPFSPoolFlag)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "/usr/sbin/diskutil", "apfs", "list", "-plist", container) //nolint:gosec // Fixed binary and read-only command with a numeric container ID.
	output, err := command.Output()
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, fmt.Errorf("read APFS container capacity: %w", err)
	}
	return bucketSyncAPFSContainerAvailable(output, container)
}

func measureBucketSyncVolumeReserve(dir *os.File, sample *bucketSyncFilesystemSample) {
	if sample.pool&bucketSyncAPFSPoolFlag == 0 {
		return
	}
	// Read usage and reserve together. diskutil's CapacityInUse includes
	// the unused reserve, so it cannot measure how much of it remains.
	const volumeAttributes = unix.ATTR_VOL_SPACEAVAIL | unix.ATTR_VOL_SPACEUSED | unix.ATTR_VOL_RESERVED_SIZE
	attributes := unix.Attrlist{Bitmapcount: 5, Commonattr: unix.ATTR_CMN_RETURNED_ATTRS, Volattr: unix.ATTR_VOL_INFO | volumeAttributes}
	// One length, five returned attribute masks, then three off_t values.
	var buffer [48]byte
	_, _, errno := unix.Syscall6(unix.SYS_FGETATTRLIST, dir.Fd(), uintptr(unsafe.Pointer(&attributes)), //nolint:gosec,staticcheck // x/sys has no fgetattrlist wrapper on Darwin.
		uintptr(unsafe.Pointer(&buffer)), uintptr(len(buffer)), 0, 0) //nolint:gosec // The kernel writes to this fixed-size buffer.
	runtime.KeepAlive(dir)
	sample.reserveUnknown = true
	if errno != 0 || binary.NativeEndian.Uint32(buffer[:4]) != uint32(len(buffer)) ||
		binary.NativeEndian.Uint32(buffer[4:8])&unix.ATTR_CMN_RETURNED_ATTRS == 0 ||
		binary.NativeEndian.Uint32(buffer[8:12])&volumeAttributes != volumeAttributes {
		return
	}
	available := binary.NativeEndian.Uint64(buffer[24:32])
	used := binary.NativeEndian.Uint64(buffer[32:40])
	reserve := binary.NativeEndian.Uint64(buffer[40:48])
	if available > math.MaxInt64 || used > math.MaxInt64 || reserve > math.MaxInt64 {
		return
	}
	sample.available = min(sample.available, available)
	sample.used, sample.reserve, sample.reserveUnknown = used, reserve, false
}

func bucketSyncAPFSContainerAvailable(output []byte, container string) (uint64, error) {
	var report struct {
		XMLName    xml.Name `xml:"plist"`
		Containers []struct {
			Fields []struct {
				XMLName xml.Name
				Value   string `xml:",chardata"`
			} `xml:",any"`
		} `xml:"dict>array>dict"`
	}
	if err := xml.Unmarshal(output, &report); err != nil {
		return 0, fmt.Errorf("decode APFS container report: %w", err)
	}
	for _, item := range report.Containers {
		var name, free string
		for i := 0; i+1 < len(item.Fields); i += 2 {
			key, value := item.Fields[i], item.Fields[i+1]
			if key.XMLName.Local != "key" {
				break
			}
			switch key.Value {
			case "ContainerReference":
				if value.XMLName.Local == "string" {
					name = value.Value
				}
			case "CapacityFree":
				if value.XMLName.Local == "integer" {
					free = value.Value
				}
			}
		}
		if name == container {
			available, err := strconv.ParseUint(strings.TrimSpace(free), 10, 64)
			if err == nil {
				return available, nil
			}
			break
		}
	}
	return 0, errors.New("APFS container report has no valid free capacity for the destination")
}

func bucketSyncStagePrivateBytes(parent *os.Root, name string, expected os.FileInfo, allocated uint64) uint64 {
	file, err := openBucketSyncRetainedStage(parent, name, expected, os.O_RDONLY)
	if err != nil {
		return 0
	}
	defer closeBucketResource(file)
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
	_, _, errno := unix.Syscall6(unix.SYS_FGETATTRLIST, file.Fd(), uintptr(unsafe.Pointer(&attributes)), //nolint:gosec,staticcheck // x/sys has no fgetattrlist wrapper on Darwin.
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
