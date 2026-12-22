package main

// adr: 20261213134629 §2 — guest-init's ioctl structs match the kernel's
// struct in6_ifreq and struct in6_rtmsg on a 64-bit guest.

import (
	"testing"
	"unsafe"
)

func TestTenantIPv6IoctlLayout(t *testing.T) {
	if got := unsafe.Sizeof(in6Ifreq{}); got != 24 {
		t.Errorf("in6_ifreq is %d bytes, want 24", got)
	}
	var r in6Rtmsg
	if got := unsafe.Sizeof(r); got != 80 {
		t.Errorf("in6_rtmsg is %d bytes, want 80", got)
	}
	for name, off := range map[string]uintptr{
		"rtmsg_type": unsafe.Offsetof(r.Type), "rtmsg_dst_len": unsafe.Offsetof(r.DstLen), "rtmsg_metric": unsafe.Offsetof(r.Metric),
		"rtmsg_info": unsafe.Offsetof(r.Info), "rtmsg_flags": unsafe.Offsetof(r.Flags), "rtmsg_ifindex": unsafe.Offsetof(r.Ifindex),
	} {
		want := map[string]uintptr{"rtmsg_type": 48, "rtmsg_dst_len": 52, "rtmsg_metric": 56, "rtmsg_info": 64, "rtmsg_flags": 72, "rtmsg_ifindex": 76}[name]
		if off != want {
			t.Errorf("%s at %d, want %d", name, off, want)
		}
	}
}
