package main

// ADR-20261223130000 §2: guest-init gives a session's processes names for
// the internal apps and group sessions it may call. This file is the DNS
// side: it hands out an address of privateNet per name and passes every
// other query to the resolver the session already had.

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	// privateNet is from RFC 2544's benchmarking range: it is never routed on
	// the internet, and Docker's default pools do not use it.
	privateNet = "198.19.0.0/16"
	// privateDNSAddr is the session's resolver while private access is on. It
	// is not loopback, so Docker containers can use it too.
	privateDNSAddr = "198.19.0.1"
	// privateFirstAddr is the first address given to a name.
	privateFirstAddr = "198.19.1.0"
	// privateNamesMax bounds the names remembered; the oldest is dropped.
	privateNamesMax   = 4096
	privateDNSTTL     = 30
	privateDNSTimeout = 5 * time.Second
	privateDNSWorkers = 128
	privateDNSMaxUDP  = 4096
)

// sandboxPrivateBootRelativePath is sandbox-private.json, which vmmd stages
// when a cold boot runs template commands before private_start.
const sandboxPrivateBootRelativePath = "etc/faas/sandbox-private.json"

// privateAccess is a session's running relay. The boot's private_start makes
// it; a session restored from its own capture still has it.
type privateAccess struct {
	mu    sync.Mutex
	names *privateNames
	// bootErr is why privateAtBoot failed; private_start answers it.
	bootErr error
}

// privateStart answers private_start: it turns private access on, or
// replaces the names of a relay that runs.
func (s *sandboxServer) privateStart(req sandboxproto.Request) (any, error) {
	p := &s.private
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.bootErr != nil {
		return nil, p.bootErr
	}
	if p.names != nil {
		p.names.set(req.PrivateDomains)
		return struct{}{}, nil
	}
	names := newPrivateNames(req.PrivateDomains)
	if err := startPrivateAccess(names, s.log); err != nil {
		return nil, sandboxError(sandboxproto.CodeStartFailed, "%v", err)
	}
	p.names = names
	s.log.Info("sandbox: private access on", "names", len(req.PrivateDomains))
	return struct{}{}, nil
}

// privateAtBoot starts private access from sandbox-private.json before a cold
// boot's commands, and removes the file: a later boot of this disk may belong
// to a session without it. It reports whether the commands may run: a failure
// is kept for the host's private_start, which ends the session with it.
func (s *sandboxServer) privateAtBoot(root string) bool {
	err := s.privateFromFile(root)
	if err == nil {
		return true
	}
	s.log.Warn("sandbox: private access at boot; the template's commands do not run", "err", err)
	var ge *sandboxproto.GuestError
	if !errors.As(err, &ge) {
		err = sandboxError(sandboxproto.CodeStartFailed, "%v", err)
	}
	s.private.mu.Lock()
	s.private.bootErr = err
	s.private.mu.Unlock()
	return false
}

func (s *sandboxServer) privateFromFile(root string) error {
	path := filepath.Join(root, sandboxPrivateBootRelativePath)
	data, err := os.ReadFile(path) //nolint:forbidigo // the platform-staged file
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil { //nolint:forbidigo // the platform-staged file
		return err
	}
	req := sandboxproto.Request{Op: sandboxproto.OpPrivateStart}
	if err := json.Unmarshal(data, &req.PrivateDomains); err != nil {
		return fmt.Errorf("decode %s: %w", sandboxPrivateBootRelativePath, err)
	}
	if err := req.Validate(); err != nil {
		return fmt.Errorf("%s: %w", sandboxPrivateBootRelativePath, err)
	}
	_, err = s.privateStart(req)
	return err
}

// privateNames maps names to addresses and back.
type privateNames struct {
	mu     sync.Mutex
	exact  map[string]bool
	group  bool
	byName map[string]netip.Addr
	byAddr map[netip.Addr]string
	next   int
}

func newPrivateNames(domains []string) *privateNames {
	p := &privateNames{byName: map[string]netip.Addr{}, byAddr: map[netip.Addr]string{}}
	p.set(domains)
	return p
}

// set replaces the names that resolve. Addresses already given stay.
func (p *privateNames) set(domains []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.exact = map[string]bool{}
	for _, d := range domains {
		p.exact[d] = true
	}
	p.group = slices.Contains(domains, api.SandboxPrivateGroupWildcard)
}

// addr returns name's address, or false when the session has no such name. A
// group name resolves whether or not a session holds it: only the platform
// knows, and it answers when the name is dialled.
func (p *privateNames) addr(name string) (netip.Addr, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.exact[name] {
		peer, ok := strings.CutSuffix(name, "."+api.SandboxPrivateGroupLabel+".internal")
		if !ok || !p.group || !api.ValidSandboxPrivateName(peer) {
			return netip.Addr{}, false
		}
	}
	if a, ok := p.byName[name]; ok {
		return a, true
	}
	first := netip.MustParseAddr(privateFirstAddr).As4()
	n := binary.BigEndian.Uint32(first[:]) + uint32(p.next%privateNamesMax) //nolint:gosec // G115: bounded by the modulus.
	p.next++
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], n)
	a := netip.AddrFrom4(b)
	if old, ok := p.byAddr[a]; ok {
		delete(p.byName, old)
	}
	p.byName[name], p.byAddr[a] = a, name
	return a, true
}

// name returns the name an address was given to.
func (p *privateNames) name(a netip.Addr) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	n, ok := p.byAddr[a.Unmap()]
	return n, ok
}

// privateDNS answers the session's queries.
type privateDNS struct {
	names *privateNames
	// upstream are the resolvers the session had before.
	upstream []string
	slots    chan struct{}
}

func newPrivateDNS(names *privateNames, upstream []string) *privateDNS {
	return &privateDNS{names: names, upstream: upstream, slots: make(chan struct{}, privateDNSWorkers)}
}

// answer returns the reply to an internal name's query, or nil when the
// query is for another name and goes upstream.
func (d *privateDNS) answer(query []byte) []byte {
	var p dnsmessage.Parser
	h, err := p.Start(query)
	if err != nil || h.Response {
		return nil
	}
	q, err := p.Question()
	if err != nil {
		return nil
	}
	name := strings.TrimSuffix(strings.ToLower(q.Name.String()), ".")
	a, ok := d.names.addr(name)
	if !ok {
		if !strings.HasSuffix(name, "."+api.SandboxPrivateGroupLabel+".internal") {
			return nil
		}
		return buildPrivateReply(h, q, dnsmessage.RCodeNameError, netip.Addr{})
	}
	if q.Type != dnsmessage.TypeA || q.Class != dnsmessage.ClassINET {
		return buildPrivateReply(h, q, dnsmessage.RCodeSuccess, netip.Addr{})
	}
	return buildPrivateReply(h, q, dnsmessage.RCodeSuccess, a)
}

func buildPrivateReply(h dnsmessage.Header, q dnsmessage.Question, code dnsmessage.RCode, a netip.Addr) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: h.ID, Response: true, Authoritative: true, OpCode: h.OpCode,
		RecursionDesired: h.RecursionDesired, RecursionAvailable: true, RCode: code})
	b.EnableCompression()
	if b.StartQuestions() != nil || b.Question(q) != nil || b.StartAnswers() != nil {
		return nil
	}
	if a.Is4() {
		if b.AResource(dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class, TTL: privateDNSTTL}, dnsmessage.AResource{A: a.As4()}) != nil {
			return nil
		}
	}
	out, err := b.Finish()
	if err != nil {
		return nil
	}
	return out
}

// refusal answers a query no resolver could: that an internal name does not
// exist, as nothing does in a session without resolvers. musl asks again
// until its timeout after any other failure.
func (d *privateDNS) refusal(query []byte) []byte {
	var p dnsmessage.Parser
	h, err := p.Start(query)
	if err != nil {
		return nil
	}
	q, err := p.Question()
	if err != nil {
		return nil
	}
	code := dnsmessage.RCodeServerFailure
	if len(d.upstream) == 0 || strings.HasSuffix(strings.ToLower(q.Name.String()), ".internal.") {
		code = dnsmessage.RCodeNameError
	}
	return buildPrivateReply(h, q, code, netip.Addr{})
}

// serveUDP answers datagrams until conn closes.
func (d *privateDNS) serveUDP(conn net.PacketConn) {
	buf := make([]byte, privateDNSMaxUDP)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			return
		}
		query := slices.Clone(buf[:n])
		if reply := d.answer(query); reply != nil {
			_, _ = conn.WriteTo(reply, from)
			continue
		}
		select {
		case d.slots <- struct{}{}:
		default:
			continue // The resolver library asks again.
		}
		go func() {
			defer func() { <-d.slots }()
			reply := d.forwardUDP(query)
			if reply == nil {
				reply = d.refusal(query)
			}
			_, _ = conn.WriteTo(reply, from)
		}()
	}
}

func (d *privateDNS) forwardUDP(query []byte) []byte {
	deadline := time.Now().Add(privateDNSTimeout)
	for i, server := range d.upstream {
		// Leave each later resolver a share of the time.
		share := time.Until(deadline) / time.Duration(len(d.upstream)-i)
		conn, err := net.DialTimeout("udp", server, share)
		if err != nil {
			continue
		}
		_ = conn.SetDeadline(time.Now().Add(share))
		buf := make([]byte, 64<<10)
		n := 0
		if _, err = conn.Write(query); err == nil {
			n, err = conn.Read(buf)
		}
		_ = conn.Close()
		if err == nil && n >= 2 && len(query) >= 2 && buf[0] == query[0] && buf[1] == query[1] {
			return buf[:n]
		}
	}
	return nil
}

// serveTCP answers queries over TCP, which clients use after a truncated UDP
// answer.
func (d *privateDNS) serveTCP(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		select {
		case d.slots <- struct{}{}:
		default:
			_ = conn.Close()
			continue
		}
		go func() {
			defer func() { <-d.slots; _ = conn.Close() }()
			for {
				_ = conn.SetDeadline(time.Now().Add(2 * privateDNSTimeout))
				query, err := readDNSMessage(conn)
				if err != nil {
					return
				}
				reply := d.answer(query)
				if reply == nil {
					reply = d.forwardTCP(query)
				}
				if reply == nil {
					reply = d.refusal(query)
				}
				if reply == nil || writeDNSMessage(conn, reply) != nil {
					return
				}
			}
		}()
	}
}

func (d *privateDNS) forwardTCP(query []byte) []byte {
	for _, server := range d.upstream {
		conn, err := net.DialTimeout("tcp", server, privateDNSTimeout)
		if err != nil {
			continue
		}
		_ = conn.SetDeadline(time.Now().Add(privateDNSTimeout))
		var reply []byte
		if err = writeDNSMessage(conn, query); err == nil {
			reply, err = readDNSMessage(conn)
		}
		_ = conn.Close()
		if err == nil {
			return reply
		}
	}
	return nil
}

func readDNSMessage(r io.Reader) ([]byte, error) {
	var size [2]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return nil, err
	}
	msg := make([]byte, binary.BigEndian.Uint16(size[:]))
	_, err := io.ReadFull(r, msg)
	return msg, err
}

func writeDNSMessage(w io.Writer, msg []byte) error {
	out := binary.BigEndian.AppendUint16(nil, uint16(len(msg))) //nolint:gosec // G115: a DNS message is at most 64 KiB.
	_, err := w.Write(append(out, msg...))
	return err
}

// privateResolvConf returns the resolver file for a session whose own was
// prior: the same options, with guest-init as the only nameserver, and the
// nameservers prior named.
func privateResolvConf(prior string) (conf string, upstream []string) {
	var b strings.Builder
	b.WriteString("# Gregale private access (guest-init)\nnameserver " + privateDNSAddr + "\n")
	for line := range strings.Lines(prior) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "nameserver":
			if a, err := netip.ParseAddr(fields[1]); err == nil && a.String() != privateDNSAddr {
				upstream = append(upstream, netip.AddrPortFrom(a, 53).String())
			}
		case "search", "domain", "options":
			b.WriteString(strings.Join(fields, " ") + "\n")
		}
	}
	return b.String(), upstream
}
