//go:build linux

package fcvm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// fanotifyGate is the volume gate on fanotify's pre-access events (Linux
// 6.14, XFS and ext4): the kernel holds a read, write, page fault, clone or
// truncate of a watched file until the event is answered. A group's events
// are let through once its last descriptor closes, so KeepGate keeps one
// outside the process.
type fanotifyGate struct {
	ensure volumeGateEnsure
	group  *os.File
	wmu    sync.Mutex
}

// gateRetryWait is how long serve waits after a failed read.
const gateRetryWait = 20 * time.Millisecond

// fanDenyEIO fails the held access with EIO (FAN_DENY_ERRNO).
const fanDenyEIO = unix.FAN_DENY | uint32(unix.EIO)<<24

func openVolumeGate(ensure volumeGateEnsure, keep func(*os.File) error) (volumeGate, error) {
	fd, err := unix.FanotifyInit(unix.FAN_CLASS_PRE_CONTENT|unix.FAN_CLOEXEC|unix.FAN_NONBLOCK|unix.FAN_UNLIMITED_QUEUE|unix.FAN_UNLIMITED_MARKS,
		unix.O_RDONLY|unix.O_LARGEFILE|unix.O_CLOEXEC)
	if err != nil {
		return nil, fmt.Errorf("fcvm: volume gate: %w", err)
	}
	g := &fanotifyGate{ensure: ensure, group: os.NewFile(uintptr(fd), "volume-gate")}
	if keep != nil {
		if err := keep(g.group); err != nil {
			_ = g.group.Close()
			return nil, fmt.Errorf("fcvm: keep the volume gate: %w", err)
		}
	}
	go g.serve()
	return g, nil
}

func (g *fanotifyGate) mark(flags uint, path string) error {
	var err error
	rc, cerr := g.group.SyscallConn()
	if cerr != nil {
		return cerr
	}
	if cerr := rc.Control(func(fd uintptr) {
		err = unix.FanotifyMark(int(fd), flags|unix.FAN_MARK_DONT_FOLLOW, unix.FAN_PRE_ACCESS, unix.AT_FDCWD, path)
	}); cerr != nil {
		return cerr
	}
	return err
}

func (g *fanotifyGate) Watch(path string) error { return g.mark(unix.FAN_MARK_ADD, path) }

func (g *fanotifyGate) Unwatch(path string) error {
	if err := g.mark(unix.FAN_MARK_REMOVE, path); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	return nil
}

func (g *fanotifyGate) Close() error { return g.group.Close() }

func (g *fanotifyGate) serve() {
	buf := make([]byte, 64<<10)
	for {
		n, err := g.group.Read(buf)
		if err != nil {
			if errors.Is(err, os.ErrClosed) {
				return
			}
			// The kernel could not open an event's file (EMFILE, ENOMEM): it
			// refused that access itself. Later ones still need answers, or
			// every VM on a loading volume waits for ever.
			if !errors.Is(err, syscall.EINTR) {
				slog.Warn("sandbox: read volume accesses", "err", err)
				time.Sleep(gateRetryWait)
			}
			continue
		}
		for rest := buf[:n]; len(rest) >= int(unsafe.Sizeof(unix.FanotifyEventMetadata{})); {
			ev := (*unix.FanotifyEventMetadata)(unsafe.Pointer(&rest[0])) //nolint:gosec // G103: the kernel filled this buffer, and the loop checked its length; x/sys has no reader.
			if int(ev.Event_len) > len(rest) || ev.Event_len < uint32(ev.Metadata_len) {
				break
			}
			if ev.Fd >= 0 && ev.Mask&unix.FAN_PRE_ACCESS != 0 {
				off, count := preAccessRange(rest[ev.Metadata_len:ev.Event_len])
				// Each on its own: one VM's download holds up no other.
				go g.answer(ev.Fd, off, count)
			}
			rest = rest[ev.Event_len:]
		}
	}
}

// preAccessRange reads the event's FAN_EVENT_INFO_TYPE_RANGE record; without
// one the access may touch the whole file.
func preAccessRange(info []byte) (off, count int64) {
	for len(info) >= 4 {
		n := int(binary.NativeEndian.Uint16(info[2:]))
		if n < 4 || n > len(info) {
			break
		}
		if info[0] == unix.FAN_EVENT_INFO_TYPE_RANGE && n >= 24 {
			return int64(binary.NativeEndian.Uint64(info[8:])), int64(binary.NativeEndian.Uint64(info[16:])) //nolint:gosec // G115: file offsets.
		}
		info = info[n:]
	}
	return 0, 0
}

func (g *fanotifyGate) answer(fd int32, off, count int64) {
	f := os.NewFile(uintptr(fd), "volume")
	defer func() { _ = f.Close() }()
	id, err := volumeFileIDOf(f)
	if err == nil {
		err = g.ensure(id, off, count)
	}
	response := uint32(unix.FAN_ALLOW)
	if err != nil {
		response = fanDenyEIO
	}
	// A unix.FanotifyResponse.
	raw := binary.NativeEndian.AppendUint32(nil, uint32(fd)) //nolint:gosec // G115: serve passes no negative descriptor.
	raw = binary.NativeEndian.AppendUint32(raw, response)
	g.wmu.Lock()
	defer g.wmu.Unlock()
	_, _ = g.group.Write(raw)
}
