// Package sandboxprivate is the wire between vmmd and gatewayd-internal for
// the private connections of a sandbox session (ADR-20261223130000 §2) or a
// hosted agent run (ADR-20261230130000 §2). vmmd
// dials the socket once per connection, writes a Header it attests, and then
// relays the guest's bytes. The gateway accepts only root on the socket and
// decides what the session may reach.
package sandboxprivate

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// DefaultSocket is gatewayd-internal's sandbox socket on every node.
const DefaultSocket = "/run/faas/gatewayd-sandbox-private.sock"

// MaxHeaderBytes bounds an encoded Header.
const MaxHeaderBytes = 1024

// Header is who opened a connection, from the VM's lease, and what the guest
// dialled.
type Header struct {
	// SandboxID is the session, or AgentRunID the run; never both.
	SandboxID  string `json:"sandbox_id,omitempty"`
	AgentRunID string `json:"agent_run_id,omitempty"`
	AccountID  string `json:"account_id"`
	NodeID     string `json:"node_id"`
	Instance   string `json:"instance"`
	// Name and Port are the guest's.
	Name string `json:"name,omitempty"`
	Port int    `json:"port,omitempty"`
	// Bucket marks a stream of the session's bucket mounts
	// (ADR-20261231182920 §3), which dials no name.
	Bucket bool `json:"bucket,omitempty"`
}

func (h Header) validate() error {
	if (h.SandboxID == "") == (h.AgentRunID == "") {
		return errors.New("sandbox private header: missing identity")
	}
	for _, id := range []string{h.SandboxID + h.AgentRunID, h.AccountID} {
		if _, err := uuid.Parse(id); err != nil {
			return errors.New("sandbox private header: missing identity")
		}
	}
	if h.NodeID == "" || h.Instance == "" {
		return errors.New("sandbox private header: missing placement")
	}
	if h.Bucket {
		if h.Name != "" || h.Port != 0 {
			return errors.New("sandbox private header: a bucket stream dials no name")
		}
		return nil
	}
	return sandboxproto.PrivateDial{Name: h.Name, Port: h.Port}.Validate()
}

// WriteHeader starts a connection.
func WriteHeader(w io.Writer, h Header) error {
	if err := h.validate(); err != nil {
		return err
	}
	body, err := json.Marshal(h)
	if err != nil {
		return err
	}
	if len(body) > MaxHeaderBytes {
		return fmt.Errorf("sandbox private header: %d bytes", len(body))
	}
	_, err = w.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(body))), body...)) //nolint:gosec // G115: at most MaxHeaderBytes.
	return err
}

// ReadHeader reads a connection's header and not one byte more.
func ReadHeader(r io.Reader) (Header, error) {
	var h Header
	var size [2]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return h, err
	}
	n := binary.BigEndian.Uint16(size[:])
	if n > MaxHeaderBytes {
		return h, fmt.Errorf("sandbox private header: %d bytes", n)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return h, err
	}
	if err := json.Unmarshal(body, &h); err != nil {
		return h, fmt.Errorf("sandbox private header: %w", err)
	}
	return h, h.validate()
}

// Splice copies both ways until either side ends, then closes both. A guest's
// vsock stream has no half-close the host can see, so neither does the
// connection.
func Splice(a, b net.Conn) {
	var wg sync.WaitGroup
	closeBoth := sync.OnceFunc(func() { _, _ = a.Close(), b.Close() })
	for _, pair := range [][2]net.Conn{{a, b}, {b, a}} {
		wg.Go(func() {
			_, _ = io.Copy(pair[0], pair[1])
			closeBoth()
		})
	}
	wg.Wait()
}
