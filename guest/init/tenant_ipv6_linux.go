package main

// IPv6 egress (ADR-20261213134629 §2): a guest booted with
// api.TenantIPv6BootArg holds fd00:fa::2/126 on eth0 with a default route
// via tap0's fd00:fa::1, identical in every guest as 10.0.0.2/30 is
// (ADR-009). The kernel's ip= configures IPv4 only, so guest-init adds the
// IPv6 address and route itself, with the same ioctls ip(8) used before
// netlink: no tool in the customer's image is needed.

import (
	"fmt"
	"log/slog"
	"net/netip"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	tenantIPv6Iface   = "eth0"
	tenantIPv6Address = "fd00:fa::2"
	tenantIPv6Gateway = "fd00:fa::1"
	tenantIPv6Prefix  = 126
)

// in6Ifreq is struct in6_ifreq (linux/ipv6.h).
type in6Ifreq struct {
	Addr      [16]byte
	PrefixLen uint32
	Ifindex   int32
}

// in6Rtmsg is struct in6_rtmsg (linux/ipv6_route.h) on a 64-bit kernel.
type in6Rtmsg struct {
	Dst     [16]byte
	Src     [16]byte
	Gateway [16]byte
	Type    uint32
	DstLen  uint16
	SrcLen  uint16
	Metric  uint32
	Info    uint64
	Flags   uint32
	Ifindex int32
}

// configureTenantIPv6 gives eth0 the inner IPv6 link when the boot asks for
// it. A failure is logged and the guest keeps IPv4: egress over IPv4 still
// works, and the bridge resolver keeps answering A records.
func configureTenantIPv6(log *slog.Logger) {
	if !bootArgSet(api.TenantIPv6BootArg) {
		return
	}
	if err := addTenantIPv6(); err != nil {
		log.Warn("guest IPv6 link not configured; IPv4 egress only", "err", err)
		return
	}
	guestStage("ipv6")
}

func addTenantIPv6() error {
	fd, err := unix.Socket(unix.AF_INET6, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("IPv6 socket: %w", err)
	}
	defer func() { _ = unix.Close(fd) }()
	ifreq, err := unix.NewIfreq(tenantIPv6Iface)
	if err != nil {
		return err
	}
	if err := unix.IoctlIfreq(fd, unix.SIOCGIFINDEX, ifreq); err != nil {
		return fmt.Errorf("index of %s: %w", tenantIPv6Iface, err)
	}
	index := int32(ifreq.Uint32())
	addr := in6Ifreq{Addr: netip.MustParseAddr(tenantIPv6Address).As16(), PrefixLen: tenantIPv6Prefix, Ifindex: index}
	if err := ioctlPtr(fd, unix.SIOCSIFADDR, unsafe.Pointer(&addr)); err != nil && err != unix.EEXIST {
		return fmt.Errorf("add %s/%d on %s: %w", tenantIPv6Address, tenantIPv6Prefix, tenantIPv6Iface, err)
	}
	route := in6Rtmsg{Gateway: netip.MustParseAddr(tenantIPv6Gateway).As16(), Metric: 1, Flags: unix.RTF_UP | unix.RTF_GATEWAY, Ifindex: index}
	if err := ioctlPtr(fd, unix.SIOCADDRT, unsafe.Pointer(&route)); err != nil && err != unix.EEXIST {
		return fmt.Errorf("add IPv6 default route via %s: %w", tenantIPv6Gateway, err)
	}
	return nil
}

func ioctlPtr(fd int, req uint, arg unsafe.Pointer) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(req), uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}
