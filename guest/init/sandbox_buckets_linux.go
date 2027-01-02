//go:build linux

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/bucketmount"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	bucketMountTimeout = 8 * time.Second
	// bucketMountReady is the helper's first line of output, once the folder
	// answers. It then repeats each line of its input once it has forgotten the
	// names it remembers.
	bucketMountReady = "ready"
	// bucketRefreshTimeout bounds the wait for that answer. A lookup that hangs
	// on storage holds the kernel's side of it up; the session goes on then.
	bucketRefreshTimeout = 5 * time.Second
	// bucketHelperOOMScore makes the kernel prefer any customer process.
	bucketHelperOOMScore = "-900"
	// bucketHelperMemory is where the helper collects garbage eagerly; its
	// memory is the session's.
	bucketHelperMemory   = 128 << 20
	bucketRestartWait    = time.Second
	bucketRestartMaxWait = 30 * time.Second
)

// bucketHelper is the process behind one folder.
type bucketHelper struct {
	mount sandboxproto.BucketMount
	reap  func(int) <-chan sandboxExit
	log   *slog.Logger

	mu   sync.Mutex
	pipe *bucketHelperPipe // nil while no helper runs
}

// bucketHelperPipe is the helper's input and output.
type bucketHelperPipe struct {
	in, out *os.File
	lines   *bufio.Reader
	asked   int
}

// refresh asks the helper to forget its names and waits until it has. An
// answer to an earlier question, which came too late, is passed over.
func (p *bucketHelperPipe) refresh(timeout time.Duration) error {
	p.asked++
	want := strconv.Itoa(p.asked)
	if _, err := p.in.WriteString(want + "\n"); err != nil {
		return err
	}
	for until := time.Now().Add(timeout); ; {
		if got, err := p.line(time.Until(until)); err != nil || got == want {
			return err
		}
	}
}

func (p *bucketHelperPipe) close() {
	_, _ = p.in.Close(), p.out.Close()
}

// line reads one line of the helper's output. A longer one than the buffer is
// not ours and is an error.
func (p *bucketHelperPipe) line(timeout time.Duration) (string, error) {
	_ = p.out.SetReadDeadline(time.Now().Add(timeout))
	b, err := p.lines.ReadSlice('\n')
	return strings.TrimSpace(string(b)), err
}

// startBucketHelper mounts one folder and keeps it mounted.
func startBucketHelper(m sandboxproto.BucketMount, reap func(int) <-chan sandboxExit, log *slog.Logger) (*bucketHelper, error) {
	//nolint:forbidigo // a mount point vmmd validated, made before the session's commands run
	if err := os.MkdirAll(m.MountPath, 0o755); err != nil {
		return nil, err
	}
	if err := ensureFuseDevice(); err != nil {
		return nil, fmt.Errorf("/dev/fuse: %w", err)
	}
	h := &bucketHelper{mount: m, reap: reap, log: log}
	exit, err := h.start()
	if err != nil {
		return nil, err
	}
	go h.supervise(exit)
	log.Info("sandbox: bucket folder mounted", "position", m.Position, "path", m.MountPath)
	return h, nil
}

// supervise mounts the folder again when its process ends. Files that were
// open then fail; the folder works again.
func (h *bucketHelper) supervise(exit <-chan sandboxExit) {
	wait := bucketRestartWait
	for {
		started := time.Now()
		<-exit
		h.setPipe(nil)
		if time.Since(started) > bucketRestartMaxWait {
			wait = bucketRestartWait
		}
		for {
			h.log.Warn("sandbox: bucket folder's process ended; mounting it again", "path", h.mount.MountPath)
			time.Sleep(wait)
			wait = min(2*wait, bucketRestartMaxWait)
			_ = unix.Unmount(h.mount.MountPath, unix.MNT_DETACH)
			next, err := h.start()
			if err == nil {
				exit = next
				break
			}
			h.log.Warn("sandbox: bucket folder not mounted", "path", h.mount.MountPath, "err", err)
		}
	}
}

// start runs the helper and waits until the folder answers.
func (h *bucketHelper) start() (<-chan sandboxExit, error) {
	out, childOut, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	childIn, in, err := os.Pipe()
	if err != nil {
		_, _ = out.Close(), childOut.Close()
		return nil, err
	}
	pipe := &bucketHelperPipe{in: in, out: out, lines: bufio.NewReader(out)}
	cmd := &exec.Cmd{
		// The image's root may not hold guest-init.
		Path: "/proc/self/exe", Args: []string{bucketMountHelperArg0, strconv.Itoa(h.mount.Position), h.mount.MountPath},
		Env: []string{}, Dir: "/", Stdin: childIn, Stdout: childOut, Stderr: os.Stderr,
		SysProcAttr: &syscall.SysProcAttr{Setsid: true},
	}
	err = cmd.Start()
	_, _ = childIn.Close(), childOut.Close()
	if err != nil {
		pipe.close()
		return nil, err
	}
	exit := h.reaped(cmd)
	if line, err := pipe.line(bucketMountTimeout); line != bucketMountReady {
		pipe.close()
		_ = cmd.Process.Kill()
		if line == "" {
			line = fmt.Sprintf("the mount did not answer: %v", err)
		}
		return nil, errors.New(line)
	}
	h.setPipe(pipe)
	return exit, nil
}

// reaped returns the channel the process's exit arrives on.
func (h *bucketHelper) reaped(cmd *exec.Cmd) <-chan sandboxExit {
	if h.reap != nil {
		return h.reap(cmd.Process.Pid)
	}
	exit := make(chan sandboxExit, 1)
	go func() {
		_ = cmd.Wait()
		exit <- sandboxExit{}
	}()
	return exit
}

// refresh makes the helper forget the names it remembers, and waits until it
// has: the session's commands run next.
func (h *bucketHelper) refresh() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pipe == nil {
		return // the next helper starts without names
	}
	if err := h.pipe.refresh(bucketRefreshTimeout); err != nil {
		h.log.Warn("sandbox: bucket folder may show old names for a while", "path", h.mount.MountPath, "err", err)
	}
}

func (h *bucketHelper) setPipe(p *bucketHelperPipe) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pipe != nil {
		h.pipe.close()
	}
	h.pipe = p
}

// runBucketMountHelper is the helper process: it serves the folder until it
// is killed. Its first output line is "ready" or what went wrong.
func runBucketMountHelper(args []string) int {
	fail := func(err error) int {
		_, _ = fmt.Fprintln(os.Stdout, err)
		return 1
	}
	if len(args) != 2 {
		return fail(errors.New("usage: position path"))
	}
	position, err := strconv.Atoi(args[0])
	if err != nil {
		return fail(err)
	}
	//nolint:forbidigo // this process's own setting
	if err := os.WriteFile("/proc/self/oom_score_adj", []byte(bucketHelperOOMScore), 0); err != nil {
		slog.Warn("bucket folder: oom score", "err", err)
	}
	debug.SetMemoryLimit(bucketHelperMemory)
	client := bucketmount.NewClient(position, api.SandboxBucketReadsInFlight, func(context.Context) (net.Conn, error) {
		c, err := dialHostVsock(sandboxproto.BucketHostPort)
		if err != nil {
			return nil, err
		}
		return newHostConn(c.fd)
	})
	folder, err := bucketmount.Mount(args[1], sandboxUID, client)
	if err != nil {
		return fail(err)
	}
	if err := folder.WaitMount(); err != nil {
		return fail(err)
	}
	_, _ = fmt.Fprintln(os.Stdout, bucketMountReady)
	go func() {
		for asked := bufio.NewScanner(os.Stdin); asked.Scan(); {
			folder.Refresh()
			_, _ = fmt.Fprintln(os.Stdout, asked.Text())
		}
	}()
	folder.Wait()
	return 0
}

// hostConn is a vsock stream as a net.Conn. The HTTP client closes it to end a
// read while another goroutine still reads the answer. An os.File keeps its
// descriptor until that read is over; a bare one could be a new connection's by
// then, and its bytes would end up in the wrong file.
type hostConn struct{ f *os.File }

// newHostConn takes over fd.
func newHostConn(fd int) (net.Conn, error) {
	// The runtime's poller takes only such a descriptor.
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("vsock nonblock: %w", err)
	}
	return hostConn{os.NewFile(uintptr(fd), "vsock")}, nil //nolint:gosec // G115: a descriptor.
}

func (c hostConn) Read(p []byte) (int, error)  { return c.f.Read(p) }
func (c hostConn) Write(p []byte) (int, error) { return vsockWriteAll(c.f.Write, p) }

func (c hostConn) Close() error                       { return c.f.Close() }
func (hostConn) LocalAddr() net.Addr                  { return hostAddr{} }
func (hostConn) RemoteAddr() net.Addr                 { return hostAddr{} }
func (c hostConn) SetDeadline(t time.Time) error      { return c.f.SetDeadline(t) }
func (c hostConn) SetReadDeadline(t time.Time) error  { return c.f.SetReadDeadline(t) }
func (c hostConn) SetWriteDeadline(t time.Time) error { return c.f.SetWriteDeadline(t) }

type hostAddr struct{}

func (hostAddr) Network() string { return "vsock" }
func (hostAddr) String() string  { return "host" }
