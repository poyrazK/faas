package daemonunit

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

// shortTempDir keeps socket paths under macOS's 104-byte limit.
func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "fds-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestListenFDNamesParsesTheActivationEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name    string
		env     map[string]string
		want    []string
		wantErr bool
	}{
		{name: "none", env: map[string]string{}},
		{name: "another process's", env: map[string]string{"LISTEN_PID": "1", "LISTEN_FDS": "2"}},
		{name: "named", env: map[string]string{"LISTEN_PID": "42", "LISTEN_FDS": "2", "LISTEN_FDNAMES": "gvsock-a-1026:gvsock-b-1026"},
			want: []string{"gvsock-a-1026", "gvsock-b-1026"}},
		{name: "unnamed", env: map[string]string{"LISTEN_PID": "42", "LISTEN_FDS": "1"}, want: []string{"unknown"}},
		{name: "name count differs", env: map[string]string{"LISTEN_PID": "42", "LISTEN_FDS": "2", "LISTEN_FDNAMES": "a"}, wantErr: true},
		{name: "bad count", env: map[string]string{"LISTEN_PID": "42", "LISTEN_FDS": "x"}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := listenFDNames(func(k string) string { return tc.env[k] }, 42)
			if (err != nil) != tc.wantErr || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("listenFDNames = %v, %v; want %v, err %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

// Store sends the listener's descriptor with its name; Remove names it
// without one; invalid names are refused before anything is sent.
func TestFDStoreSendsDescriptorsToSystemd(t *testing.T) {
	path := fmt.Sprintf("/tmp/daemonunit-fdstore-%d.sock", time.Now().UnixNano())
	t.Cleanup(func() { _ = os.Remove(path) })
	notify, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = notify.Close() })
	lnPath := filepath.Join(shortTempDir(t), "v.sock_1026")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: lnPath, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	s := &FDStore{socket: path, passed: map[string]*net.UnixListener{}}
	if err := s.Store("gvsock-job-1-1026", ln); err != nil {
		t.Fatal(err)
	}
	buf, oob := make([]byte, 128), make([]byte, syscall.CmsgSpace(4))
	_ = notify.SetReadDeadline(time.Now().Add(time.Second))
	n, oobn, _, _, err := notify.ReadMsgUnix(buf, oob)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(buf[:n]); got != "FDSTORE=1\nFDNAME=gvsock-job-1-1026" {
		t.Fatalf("state = %q", got)
	}
	msgs, err := syscall.ParseSocketControlMessage(oob[:oobn])
	if err != nil || len(msgs) != 1 {
		t.Fatalf("control messages = %v, %v", msgs, err)
	}
	fds, err := syscall.ParseUnixRights(&msgs[0])
	if err != nil || len(fds) != 1 {
		t.Fatalf("rights = %v, %v", fds, err)
	}
	// The received descriptor is the same listening socket.
	f := os.NewFile(uintptr(fds[0]), "stored")
	got, err := net.FileListener(f)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if got.Addr().String() != lnPath {
		t.Fatalf("stored listener is at %s, want %s", got.Addr(), lnPath)
	}
	_ = got.Close()

	if err := s.Remove("gvsock-job-1-1026"); err != nil {
		t.Fatal(err)
	}
	n, oobn, _, _, err = notify.ReadMsgUnix(buf, oob)
	if err != nil || string(buf[:n]) != "FDSTOREREMOVE=1\nFDNAME=gvsock-job-1-1026" || oobn != 0 {
		t.Fatalf("remove = %q (%d control bytes), %v", buf[:n], oobn, err)
	}
	for _, bad := range []string{"", "a:b", "a b", strings.Repeat("x", 256)} {
		if err := s.Store(bad, ln); err == nil {
			t.Fatalf("name %q accepted", bad)
		}
	}
}

func TestFDStoreWithoutSystemdIsANoop(t *testing.T) {
	s := &FDStore{passed: map[string]*net.UnixListener{}}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(shortTempDir(t), "s"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	if err := s.Store("gvsock-x-1026", ln); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove("gvsock-x-1026"); err != nil {
		t.Fatal(err)
	}
	if got := s.Take("gvsock-x-1026"); got != nil {
		t.Fatal("a listener came back that nobody stored")
	}
	var none *FDStore
	if none.Take("x") != nil || none.Untaken() != nil {
		t.Fatal("nil store is not empty")
	}
}

// A stored file comes back to the next process once, and systemd is told to
// keep it even when polling it reports a hangup.
func TestFDStoreKeepsFiles(t *testing.T) {
	path := fmt.Sprintf("/tmp/daemonunit-fdfile-%d.sock", time.Now().UnixNano())
	t.Cleanup(func() { _ = os.Remove(path) })
	notify, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = notify.Close() })
	f, err := os.CreateTemp(t.TempDir(), "gate")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	s := &FDStore{socket: path, files: map[string]*os.File{"gate": f}}
	if s.TakeFile("other") != nil || s.TakeFile("gate") != f || s.TakeFile("gate") != nil {
		t.Fatal("a passed file is taken once, by its name")
	}
	if err := s.StoreFile("gate", f); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveFile("gate"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"FDSTORE=1\nFDPOLL=0\nFDNAME=file-gate", "FDSTOREREMOVE=1\nFDNAME=file-gate"} {
		buf, oob := make([]byte, 128), make([]byte, syscall.CmsgSpace(4))
		_ = notify.SetReadDeadline(time.Now().Add(time.Second))
		n, oobn, _, _, err := notify.ReadMsgUnix(buf, oob)
		if err != nil || string(buf[:n]) != want {
			t.Fatalf("state = %q, %v, want %q", buf[:n], err, want)
		}
		if oobn > 0 {
			if msgs, err := syscall.ParseSocketControlMessage(oob[:oobn]); err == nil && len(msgs) == 1 {
				if fds, err := syscall.ParseUnixRights(&msgs[0]); err == nil {
					for _, fd := range fds {
						_ = syscall.Close(fd)
					}
				}
			}
		}
	}
	var none *FDStore
	if none.TakeFile("gate") != nil || (&FDStore{}).StoreFile("gate", f) != nil {
		t.Fatal("without systemd nothing is stored")
	}
}
