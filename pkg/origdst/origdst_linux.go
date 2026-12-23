//go:build linux

package origdst

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"

	"golang.org/x/sys/unix"
)

// TCP returns the pre-DNAT destination of an accepted
// connection (ADR-576). The host prerouting chain DNATs a guest's
// connection to a private service address onto the service TCP proxy;
// conntrack in this namespace still records the address the guest dialed.
// The lookup needs no capability, unlike an IP_TRANSPARENT listener.
func TCP(conn net.Conn) (netip.AddrPort, error) {
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return netip.AddrPort{}, errors.New("original destination: connection exposes no socket")
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("original destination: %w", err)
	}
	var (
		dst     netip.AddrPort
		sockErr error
	)
	if local, ok := conn.LocalAddr().(*net.TCPAddr); ok && local.IP.To4() == nil {
		return tcp6(raw)
	}
	if err := raw.Control(func(fd uintptr) {
		// SO_ORIGINAL_DST fills a struct sockaddr_in; IPv6Mreq is the
		// 16-byte carrier x/sys exposes for it: family(2) port(2, big
		// endian) addr(4) zero(8).
		mreq, err := unix.GetsockoptIPv6Mreq(int(fd), unix.SOL_IP, unix.SO_ORIGINAL_DST)
		if err != nil {
			sockErr = err
			return
		}
		raw := mreq.Multiaddr
		dst = netip.AddrPortFrom(netip.AddrFrom4([4]byte(raw[4:8])), binary.BigEndian.Uint16(raw[2:4]))
	}); err != nil {
		return netip.AddrPort{}, fmt.Errorf("original destination: %w", err)
	}
	if sockErr != nil {
		return netip.AddrPort{}, fmt.Errorf("original destination: getsockopt SO_ORIGINAL_DST: %w", sockErr)
	}
	return dst, nil
}

// ip6tSOOriginalDst is IP6T_SO_ORIGINAL_DST (linux/netfilter_ipv6/ip6_tables.h),
// which x/sys does not export.
const ip6tSOOriginalDst = 80

// tcp6 is TCP for a connection accepted over IPv6 (ADR-20261213134629
// amendment 2026-12-18, G3): IP6T_SO_ORIGINAL_DST fills a struct
// sockaddr_in6, which IPv6MTUInfo's leading RawSockaddrInet6 carries.
func tcp6(raw syscall.RawConn) (netip.AddrPort, error) {
	var (
		dst     netip.AddrPort
		sockErr error
	)
	if err := raw.Control(func(fd uintptr) {
		info, err := unix.GetsockoptIPv6MTUInfo(int(fd), unix.SOL_IPV6, ip6tSOOriginalDst)
		if err != nil {
			sockErr = err
			return
		}
		// Port holds the network-order bytes as they lie in memory.
		var b [2]byte
		binary.NativeEndian.PutUint16(b[:], info.Addr.Port)
		port := binary.BigEndian.Uint16(b[:])
		dst = netip.AddrPortFrom(netip.AddrFrom16(info.Addr.Addr).Unmap(), port)
	}); err != nil {
		return netip.AddrPort{}, fmt.Errorf("original destination: %w", err)
	}
	if sockErr != nil {
		return netip.AddrPort{}, fmt.Errorf("original destination: getsockopt IP6T_SO_ORIGINAL_DST: %w", sockErr)
	}
	return dst, nil
}
