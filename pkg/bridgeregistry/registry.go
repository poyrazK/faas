// Package bridgeregistry is the node-local registry of instance bridges
// (connection-survival ADR §2 "Registry", phase P1d slice 4). vmmd writes
// it; forwardd (P2) reads it to find the bridge that serves an instance, and
// nothing else.
//
// Layout, under vmmd's RuntimeDirectory /run/faas-ibridge (0711, root):
//
//	<instance>/                    0750 root:faas-forward; only vmmd writes
//	<instance>/<generation>.json   0640, one per bridge run
//	<instance>/serving             symlink to the generation taking new work
//
// A generation is the name of the bridge run's socket directory, a sibling
// of the instance directory (<instance>-<pid>-<seq>, owned by the bridge
// uid). The bridge can write only its socket directory, so even a
// compromised bridge cannot rewrite its metadata or the serving pointer.
// The tree is tmpfs: it goes with the VMs at a reboot and survives restarts
// of vmmd and forwardd.
//
// A reader trusts an entry only for what it names. Resolve checks that the
// entry's instance and wake id are the ones asked for (instance ids repeat
// across park and wake), and that its socket lies in one of the instance's
// own socket directories. The caller still checks the bridge peer's uid
// against BridgeUID and the hello's instance.
package bridgeregistry

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

// Root is the registry root on a node.
const Root = "/run/faas-ibridge"

// ServingLink names the pointer to the generation taking new work.
const ServingLink = "serving"

// FormatVersion is the entry format. Readers refuse a newer major format.
const FormatVersion = 1

// Protocol is the session protocol every registered bridge speaks.
const Protocol = "FAAS-IBRIDGE/1"

// ErrNotFound reports that no bridge serves the asked instance and wake.
// forwardd answers it as NotFound, which the gateway treats as a stale
// target.
var ErrNotFound = errors.New("no instance bridge registered")

// Entry describes one bridge generation.
type Entry struct {
	Format       int    `json:"format"`
	Instance     string `json:"instance"`
	WakeID       string `json:"wake_id"`
	AppID        string `json:"app_id,omitempty"`
	DeploymentID string `json:"deployment_id,omitempty"`
	// Generation is the bridge run's socket directory name.
	Generation string `json:"generation"`
	// Socket is the data socket (HTTP and sessions); Control the control
	// socket vmmd alone uses.
	Socket  string `json:"socket"`
	Control string `json:"control,omitempty"`
	// HTTPPort is the guest port the bridge's HTTP requests go to.
	HTTPPort  uint32 `json:"http_port"`
	BridgeUID int    `json:"bridge_uid"`
	// BridgeVersion is the release that started the bridge.
	BridgeVersion string `json:"bridge_version"`
	Protocol      string `json:"protocol"`
	Unit          string `json:"unit"`
	InvocationID  string `json:"invocation_id,omitempty"`
	// PublicTarget is set while the instance has a public forward target:
	// vmmd carries its public forwards over the host-IP path, so forwardd
	// takes only private ones (wire.IsPrivateForward).
	PublicTarget bool `json:"public_target,omitempty"`
	// ProtocolOverride is vmmd's FAAS_BRIDGE_PROTOCOL (h1 or h2c), the
	// operator's bridge framing rollback, which forwardd applies as vmmd
	// does. Empty follows each app's protocol.
	ProtocolOverride string `json:"protocol_override,omitempty"`
}

// idRe bounds the names that become path elements.
var idRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)

// Validate checks e is a well-formed entry of root's: the names are safe
// path elements, the generation belongs to the instance, and the sockets
// lie in the generation's directory.
func (e Entry) Validate(root string) error {
	if e.Format != FormatVersion {
		return fmt.Errorf("bridge registry entry format %d, want %d", e.Format, FormatVersion)
	}
	if !idRe.MatchString(e.Instance) || !idRe.MatchString(e.Generation) {
		return fmt.Errorf("bridge registry entry names instance %q generation %q", e.Instance, e.Generation)
	}
	if e.WakeID == "" {
		return errors.New("bridge registry entry has no wake id")
	}
	if !strings.HasPrefix(e.Generation, e.Instance+"-") {
		return fmt.Errorf("generation %q is not instance %q's", e.Generation, e.Instance)
	}
	dir := filepath.Join(root, e.Generation)
	socks := []string{e.Socket}
	if e.Control != "" {
		socks = append(socks, e.Control)
	}
	for _, sock := range socks {
		if sock == "" || filepath.Clean(sock) != sock || filepath.Dir(sock) != dir {
			return fmt.Errorf("socket %q is not in %s", sock, dir)
		}
	}
	if e.BridgeUID <= 0 {
		return fmt.Errorf("bridge uid %d", e.BridgeUID)
	}
	if e.Protocol == "" || e.Unit == "" {
		return errors.New("bridge registry entry has no protocol or unit")
	}
	return nil
}

// Writer writes the registry. The zero value is not usable; set Root.
type Writer struct {
	Root string
	// GID owns instance directories, so forwardd's group can read them; -1
	// keeps the writer's group (no faas-forward group on the node yet).
	GID int
	// chown is os.Lchown; tests replace it.
	chown func(string, int, int) error
}

// NewWriter writes under root with group gid (-1 for none).
func NewWriter(root string, gid int) *Writer {
	return &Writer{Root: root, GID: gid, chown: os.Lchown}
}

// Put writes e's generation file and points serving at it. Both changes are
// atomic renames, so a reader sees the old or the new entry, never a part.
func (w *Writer) Put(e Entry) error {
	if err := e.Validate(w.Root); err != nil {
		return err
	}
	dir, err := w.instanceDir(e.Instance)
	if err != nil {
		return err
	}
	data, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("encode bridge registry entry: %w", err)
	}
	name := e.Generation + ".json"
	if err := w.writeAtomic(dir, name, data); err != nil {
		return err
	}
	return w.linkServing(dir, name)
}

// Current reads instance's serving entry as written, without checking it;
// vmmd uses it to skip rewriting an unchanged entry.
func (w *Writer) Current(instance string) (Entry, bool) {
	e, err := readServing(w.Root, instance)
	return e, err == nil
}

// Remove deletes instance's registry directory.
func (w *Writer) Remove(instance string) error {
	if !idRe.MatchString(instance) {
		return fmt.Errorf("instance %q", instance)
	}
	if err := os.RemoveAll(filepath.Join(w.Root, instance)); err != nil {
		return fmt.Errorf("remove bridge registry of %s: %w", instance, err)
	}
	return nil
}

// Instances lists the instances with a registry directory. A directory of
// root is a registry directory when it holds a serving link or a generation
// file; bridge socket directories hold neither.
func (w *Writer) Instances() ([]string, error) {
	ents, err := os.ReadDir(w.Root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("list bridge registry: %w", err)
	}
	var out []string
	for _, ent := range ents {
		if ent.IsDir() && IsRegistryDir(filepath.Join(w.Root, ent.Name())) {
			out = append(out, ent.Name())
		}
	}
	return out, nil
}

// IsRegistryDir reports whether dir is an instance registry directory
// (owned by root, as vmmd creates them) rather than a bridge socket
// directory. vmmd's stale socket cleanup keeps registry directories.
func IsRegistryDir(dir string) bool {
	// A bridge owns its socket directory and could plant either marker in
	// it; vmmd owns every registry directory.
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Geteuid() {
		return false
	}
	if _, err := os.Lstat(filepath.Join(dir, ServingLink)); err == nil {
		return true
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	return len(matches) > 0
}

func (w *Writer) instanceDir(instance string) (string, error) {
	dir := filepath.Join(w.Root, instance)
	info, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.Mkdir(dir, 0o750); err != nil {
			return "", fmt.Errorf("create bridge registry directory: %w", err)
		}
	case err != nil:
		return "", fmt.Errorf("inspect bridge registry directory: %w", err)
	case !info.IsDir():
		return "", fmt.Errorf("bridge registry path %s is not a directory", dir)
	}
	if err := os.Chmod(dir, 0o750); err != nil {
		return "", fmt.Errorf("set bridge registry directory mode: %w", err)
	}
	if w.GID >= 0 {
		if err := w.chown(dir, os.Geteuid(), w.GID); err != nil {
			return "", fmt.Errorf("set bridge registry directory group: %w", err)
		}
	}
	return dir, nil
}

func (w *Writer) writeAtomic(dir, name string, data []byte) error {
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create bridge registry entry: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write bridge registry entry: %w", err)
	}
	if err := tmp.Chmod(0o640); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set bridge registry entry mode: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close bridge registry entry: %w", err)
	}
	if w.GID >= 0 {
		// forwardd reads entries through its group, as it enters the directory.
		if err := w.chown(tmp.Name(), os.Geteuid(), w.GID); err != nil {
			return fmt.Errorf("set bridge registry entry group: %w", err)
		}
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, name)); err != nil {
		return fmt.Errorf("publish bridge registry entry: %w", err)
	}
	return nil
}

func (w *Writer) linkServing(dir, target string) error {
	tmp := filepath.Join(dir, ".serving-tmp")
	_ = os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		return fmt.Errorf("create bridge registry serving link: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, ServingLink)); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("publish bridge registry serving link: %w", err)
	}
	// Generations that no longer serve. A draining generation (§5, P5)
	// will keep its file; until then each instance has one bridge.
	olds, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	for _, old := range olds {
		if filepath.Base(old) != target {
			_ = os.Remove(old)
		}
	}
	return nil
}

// Resolve returns the bridge serving instance's wake wakeID, or ErrNotFound.
func Resolve(root, instance, wakeID string) (Entry, error) {
	if !idRe.MatchString(instance) || wakeID == "" {
		return Entry{}, ErrNotFound
	}
	e, err := readServing(root, instance)
	if err != nil {
		return Entry{}, err
	}
	if err := e.Validate(root); err != nil {
		return Entry{}, err
	}
	if e.Instance != instance || e.WakeID != wakeID {
		return Entry{}, ErrNotFound
	}
	return e, nil
}

func readServing(root, instance string) (Entry, error) {
	dir := filepath.Join(root, instance)
	target, err := os.Readlink(filepath.Join(dir, ServingLink))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Entry{}, ErrNotFound
		}
		return Entry{}, fmt.Errorf("read bridge registry serving link: %w", err)
	}
	// The link names a file in the same directory, nothing else.
	if target != filepath.Base(target) || !strings.HasSuffix(target, ".json") {
		return Entry{}, fmt.Errorf("bridge registry serving link points at %q", target)
	}
	data, err := os.ReadFile(filepath.Join(dir, target))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Entry{}, ErrNotFound
		}
		return Entry{}, fmt.Errorf("read bridge registry entry: %w", err)
	}
	var e Entry
	if err := json.Unmarshal(data, &e); err != nil {
		return Entry{}, fmt.Errorf("decode bridge registry entry: %w", err)
	}
	return e, nil
}
