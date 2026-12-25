//go:build linux

package main

// ADR-20261223130000 §2: the connection side of private access. Every port of
// privateNet reaches one listener through an sk_lookup program, so no
// firewall tool is needed in the session's image.

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	privateResolvPath = "/run/faas-private-resolv.conf"
	resolvConfPath    = "/etc/resolv.conf"
	// privateRelayPort is where the one listener binds, on privateDNSAddr.
	privateRelayPort = "1045"
)

// startPrivateAccess starts the relay and the resolver for names.
func startPrivateAccess(names *privateNames, log *slog.Logger) error {
	if err := startPrivateRelay(names, log); err != nil {
		return err
	}
	if err := takeOverResolver(names); err != nil {
		return fmt.Errorf("resolver: %w", err)
	}
	return nil
}

// startPrivateRelay accepts every TCP connection to privateNet and relays it
// to the host.
func startPrivateRelay(names *privateNames, log *slog.Logger) error {
	if err := bringUpLoopback(); err != nil {
		return err
	}
	ln, err := listenPrivateRelay()
	if err != nil {
		return err
	}
	go servePrivateRelay(ln, names, log, func() (io.ReadWriteCloser, error) { return dialHostVsock(sandboxproto.PrivateHostPort) })
	return nil
}

// listenPrivateRelay returns a listener that gets every TCP connection to
// privateNet but the resolver's own.
func listenPrivateRelay() (net.Listener, error) {
	if err := addLocalRoute(netip.MustParsePrefix(privateNet)); err != nil {
		return nil, fmt.Errorf("route: %w", err)
	}
	// Go listens with MPTCP by default, which a sockmap does not hold.
	var lc net.ListenConfig
	lc.SetMultipathTCP(false)
	ln, err := lc.Listen(context.Background(), "tcp4", net.JoinHostPort(privateDNSAddr, privateRelayPort))
	if err != nil {
		return nil, fmt.Errorf("listen: %w", err)
	}
	if err := steerPrivateNet(ln.(*net.TCPListener)); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("sk_lookup: %w", err)
	}
	return ln, nil
}

func servePrivateRelay(ln net.Listener, names *privateNames, log *slog.Logger, dial func() (io.ReadWriteCloser, error)) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			log.Warn("sandbox: private relay accept", "err", err)
			continue
		}
		go relayPrivate(conn, names, log, dial)
	}
}

func relayPrivate(conn net.Conn, names *privateNames, log *slog.Logger, dial func() (io.ReadWriteCloser, error)) {
	defer func() { _ = conn.Close() }()
	local, ok := conn.LocalAddr().(*net.TCPAddr)
	if !ok {
		return
	}
	addr, _ := netip.AddrFromSlice(local.IP)
	name, ok := names.name(addr)
	if !ok {
		resetPrivate(conn)
		return
	}
	host, err := dial()
	if err != nil {
		log.Warn("sandbox: private relay to the host", "err", err)
		resetPrivate(conn)
		return
	}
	defer func() { _ = host.Close() }()
	if err := sandboxproto.WritePrivateDial(host, sandboxproto.PrivateDial{Name: name, Port: local.Port}); err != nil {
		resetPrivate(conn)
		return
	}
	relay(conn, host)
}

// resetPrivate makes the coming close a reset, so the caller sees a failed
// connection and not an empty answer.
func resetPrivate(conn net.Conn) {
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetLinger(0)
	}
}

// takeOverResolver starts the DNS server and puts a resolver file naming it
// over the session's. A bind mount keeps the session's own file as it was on
// its disk, which a fork or a cold restart may boot without this relay.
func takeOverResolver(names *privateNames) error {
	prior, err := os.ReadFile(resolvConfPath) //nolint:forbidigo // the guest's own resolver file
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	conf, upstream := privateResolvConf(string(prior))
	dns := newPrivateDNS(names, upstream)
	addr := net.JoinHostPort(privateDNSAddr, "53")
	udp, err := net.ListenPacket("udp4", addr)
	if err != nil {
		return err
	}
	tcp, err := net.Listen("tcp4", addr)
	if err != nil {
		_ = udp.Close()
		return err
	}
	go dns.serveUDP(udp)
	go dns.serveTCP(tcp)
	if err := mountResolver(conf); err != nil {
		_, _ = udp.Close(), tcp.Close()
		return err
	}
	return nil
}

func mountResolver(conf string) error {
	if err := os.WriteFile(privateResolvPath, []byte(conf), 0o644); err != nil { //nolint:forbidigo,gosec // guest-init's own file; every user reads the resolver
		return err
	}
	//nolint:forbidigo // the mount point for the guest's resolver file
	f, err := os.OpenFile(resolvConfPath, os.O_CREATE|os.O_RDONLY, 0o644)
	if err != nil {
		// A dangling link (systemd-resolved's stub) has nothing behind it.
		if rmErr := os.Remove(resolvConfPath); rmErr != nil { //nolint:forbidigo // the guest's own dangling resolver link
			return err
		}
		//nolint:forbidigo // the mount point for the guest's resolver file
		if f, err = os.OpenFile(resolvConfPath, os.O_CREATE|os.O_RDONLY, 0o644); err != nil {
			return err
		}
	}
	_ = f.Close()
	return unix.Mount(privateResolvPath, resolvConfPath, "", unix.MS_BIND, "")
}

// addLocalRoute makes every address of prefix the guest's own, as `ip route
// add local <prefix> dev lo` does.
func addLocalRoute(prefix netip.Prefix) error {
	lo, err := net.InterfaceByName("lo")
	if err != nil {
		return err
	}
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	if err := unix.Sendto(fd, localRouteRequest(prefix, lo.Index), 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	buf := make([]byte, 4096)
	n, _, err := unix.Recvfrom(fd, buf, 0)
	if err != nil {
		return err
	}
	msgs, err := syscall.ParseNetlinkMessage(buf[:n])
	if err != nil {
		return err
	}
	for _, m := range msgs {
		if m.Header.Type != unix.NLMSG_ERROR {
			continue
		}
		if len(m.Data) < 4 {
			return errors.New("short netlink answer")
		}
		if code := int32(binary.NativeEndian.Uint32(m.Data)); code != 0 { //nolint:gosec // G115: the kernel's negative errno
			return unix.Errno(-code)
		}
		return nil
	}
	return errors.New("no netlink acknowledgement")
}

func localRouteRequest(prefix netip.Prefix, lo int) []byte {
	dst := prefix.Masked().Addr().As4()
	attr := func(typ uint16, value []byte) []byte {
		b := binary.NativeEndian.AppendUint16(nil, uint16(4+len(value))) //nolint:gosec // G115: 8
		return append(binary.NativeEndian.AppendUint16(b, typ), value...)
	}
	// struct rtmsg: family, dst_len, src_len, tos, table, protocol, scope,
	// type, flags.
	body := []byte{unix.AF_INET, byte(prefix.Bits()), 0, 0, unix.RT_TABLE_LOCAL, unix.RTPROT_STATIC, unix.RT_SCOPE_HOST, unix.RTN_LOCAL, 0, 0, 0, 0}
	body = append(body, attr(unix.RTA_DST, dst[:])...)
	body = append(body, attr(unix.RTA_OIF, binary.NativeEndian.AppendUint32(nil, uint32(lo)))...) //nolint:gosec // G115: an interface index
	h := binary.NativeEndian.AppendUint32(nil, uint32(unix.NLMSG_HDRLEN+len(body)))               //nolint:gosec // G115: under 64
	h = binary.NativeEndian.AppendUint16(h, unix.RTM_NEWROUTE)
	h = binary.NativeEndian.AppendUint16(h, unix.NLM_F_REQUEST|unix.NLM_F_ACK|unix.NLM_F_CREATE|unix.NLM_F_REPLACE)
	h = binary.NativeEndian.AppendUint32(h, 1)
	h = binary.NativeEndian.AppendUint32(h, 0)
	return append(h, body...)
}

// steerPrivateNet sends every new TCP connection to privateNet, whatever its
// port, to ln. The descriptors stay open for guest-init's life: closing the
// link would detach the program.
func steerPrivateNet(ln *net.TCPListener) error {
	mapFD, err := bpfCall(unix.BPF_MAP_CREATE, unsafe.Pointer(&bpfMapCreate{Type: unix.BPF_MAP_TYPE_SOCKMAP, KeySize: 4, ValueSize: 4, MaxEntries: 1}), unsafe.Sizeof(bpfMapCreate{})) //nolint:gosec // G103: bpf(2) takes the attribute by pointer
	if err != nil {
		return fmt.Errorf("create map: %w", err)
	}
	raw, err := ln.SyscallConn()
	if err != nil {
		return err
	}
	var updateErr error
	if err := raw.Control(func(fd uintptr) {
		key, value := uint32(0), uint32(fd)
		attr := bpfMapUpdate{MapFD: uint32(mapFD), Key: uint64(uintptr(unsafe.Pointer(&key))), Value: uint64(uintptr(unsafe.Pointer(&value)))} //nolint:gosec // G103,G115: bpf(2) takes pointers as integers
		_, updateErr = bpfCall(unix.BPF_MAP_UPDATE_ELEM, unsafe.Pointer(&attr), unsafe.Sizeof(attr))                                           //nolint:gosec // G103: bpf(2) takes the attribute by pointer
		runtime.KeepAlive(&key)
		runtime.KeepAlive(&value)
	}); err != nil {
		return err
	}
	if updateErr != nil {
		return fmt.Errorf("add the listener: %w", updateErr)
	}
	prog := privateSteerProgram(int32(mapFD)) //nolint:gosec // G115: a descriptor
	license := []byte("none\x00")
	verifier := make([]byte, 16<<10)
	load := bpfProgLoad{Type: unix.BPF_PROG_TYPE_SK_LOOKUP, InsnCount: uint32(len(prog)), Insns: uint64(uintptr(unsafe.Pointer(&prog[0]))), //nolint:gosec // G103,G115: bpf(2) takes pointers as integers
		License: uint64(uintptr(unsafe.Pointer(&license[0]))), LogLevel: 1, LogSize: uint32(len(verifier)), LogBuf: uint64(uintptr(unsafe.Pointer(&verifier[0]))), //nolint:gosec // G103,G115: as above
		ExpectedAttachType: unix.BPF_SK_LOOKUP}
	progFD, err := bpfCall(unix.BPF_PROG_LOAD, unsafe.Pointer(&load), unsafe.Sizeof(load)) //nolint:gosec // G103: bpf(2) takes the attribute by pointer
	runtime.KeepAlive(prog)
	runtime.KeepAlive(license)
	if err != nil {
		return fmt.Errorf("load: %w: %s", err, unix.ByteSliceToString(verifier))
	}
	netns, err := unix.Open("/proc/self/ns/net", unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(netns) }()
	link := bpfLinkCreate{ProgFD: uint32(progFD), TargetFD: uint32(netns), AttachType: unix.BPF_SK_LOOKUP} //nolint:gosec // G115: descriptors
	if _, err := bpfCall(unix.BPF_LINK_CREATE, unsafe.Pointer(&link), unsafe.Sizeof(link)); err != nil {   //nolint:gosec // G103: bpf(2) takes the attribute by pointer
		return fmt.Errorf("attach: %w", err)
	}
	return nil
}

// bpfMapCreate, bpfMapUpdate, bpfProgLoad and bpfLinkCreate are the leading
// fields of union bpf_attr for each command.
type bpfMapCreate struct {
	Type, KeySize, ValueSize, MaxEntries, Flags uint32
}

type bpfMapUpdate struct {
	MapFD uint32
	_     uint32
	Key   uint64
	Value uint64
	Flags uint64
}

type bpfProgLoad struct {
	Type, InsnCount    uint32
	Insns, License     uint64
	LogLevel, LogSize  uint32
	LogBuf             uint64
	KernVersion, Flags uint32
	Name               [16]byte
	IfIndex            uint32
	ExpectedAttachType uint32
}

type bpfLinkCreate struct {
	ProgFD, TargetFD, AttachType, Flags uint32
}

func bpfCall(cmd uintptr, attr unsafe.Pointer, size uintptr) (int, error) {
	fd, _, errno := unix.Syscall(unix.SYS_BPF, cmd, uintptr(attr), size)
	if errno != 0 {
		return -1, errno
	}
	return int(fd), nil
}

// bpfInsn is struct bpf_insn on a little-endian machine.
type bpfInsn struct {
	Code byte
	Regs byte // dst | src<<4
	Off  int16
	Imm  int32
}

// privateSteerProgram is, in C:
//
//	if (ctx->family != AF_INET || ctx->protocol != IPPROTO_TCP) return SK_PASS;
//	if ((ctx->local_ip4 & 0xffff) != net || ctx->local_ip4 == dns) return SK_PASS;
//	sk = bpf_map_lookup_elem(map, &zero);
//	if (!sk) return SK_DROP;
//	bpf_sk_assign(ctx, sk, 0); bpf_sk_release(sk);
//	return SK_PASS;
func privateSteerProgram(mapFD int32) []bpfInsn {
	const (
		ldxW   = unix.BPF_LDX | unix.BPF_MEM | unix.BPF_W
		stW    = unix.BPF_ST | unix.BPF_MEM | unix.BPF_W
		movReg = unix.BPF_ALU64 | unix.BPF_MOV | unix.BPF_X
		movImm = unix.BPF_ALU64 | unix.BPF_MOV | unix.BPF_K
		addImm = unix.BPF_ALU64 | unix.BPF_ADD | unix.BPF_K
		and32  = unix.BPF_ALU | unix.BPF_AND | unix.BPF_K
		jne32  = unix.BPF_JMP32 | unix.BPF_JNE | unix.BPF_K
		jeq32  = unix.BPF_JMP32 | unix.BPF_JEQ | unix.BPF_K
		jne    = unix.BPF_JMP | unix.BPF_JNE | unix.BPF_K
		call   = unix.BPF_JMP | unix.BPF_CALL
		exit   = unix.BPF_JMP | unix.BPF_EXIT
		ldDW   = unix.BPF_LD | unix.BPF_IMM | unix.BPF_DW

		// Offsets in struct bpf_sk_lookup.
		ctxFamily, ctxProtocol, ctxLocalIP4 = 8, 12, 40
		// Helper numbers.
		mapLookupElem, skRelease, skAssign = 1, 86, 124
	)
	reg := func(dst, src byte) byte { return dst | src<<4 }
	netAddr := netip.MustParsePrefix(privateNet).Addr().As4()
	dnsAddr := netip.MustParseAddr(privateDNSAddr).As4()
	net16 := int32(binary.LittleEndian.Uint16(netAddr[:2]))
	dns := int32(binary.LittleEndian.Uint32(dnsAddr[:])) //nolint:gosec // G115: the bits are what the program compares
	return []bpfInsn{
		{movReg, reg(6, 1), 0, 0},
		{ldxW, reg(2, 6), ctxFamily, 0},
		{jne32, reg(2, 0), 21, unix.AF_INET},
		{ldxW, reg(2, 6), ctxProtocol, 0},
		{jne32, reg(2, 0), 19, unix.IPPROTO_TCP},
		{ldxW, reg(2, 6), ctxLocalIP4, 0},
		{jeq32, reg(2, 0), 17, dns},
		{and32, reg(2, 0), 0, 0xffff},
		{jne32, reg(2, 0), 15, net16},
		{stW, reg(10, 0), -4, 0},
		{ldDW, reg(1, unix.BPF_PSEUDO_MAP_FD), 0, mapFD},
		{},
		{movReg, reg(2, 10), 0, 0},
		{addImm, reg(2, 0), 0, -4},
		{call, 0, 0, mapLookupElem},
		{jne, reg(0, 0), 1, 0},
		{exit, 0, 0, 0}, // SK_DROP: r0 is 0.
		{movReg, reg(7, 0), 0, 0},
		{movReg, reg(1, 6), 0, 0},
		{movReg, reg(2, 7), 0, 0},
		{movImm, reg(3, 0), 0, 0},
		{call, 0, 0, skAssign},
		{movReg, reg(1, 7), 0, 0},
		{call, 0, 0, skRelease},
		{movImm, reg(0, 0), 0, 1},
		{exit, 0, 0, 0},
	}
}
