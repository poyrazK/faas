//go:build linux

// adr: 476
package fcvm

import (
	"encoding/binary"
	"testing"

	"golang.org/x/sys/unix"
)

func TestResourceLinksRtnetlinkParser(t *testing.T) {
	attribute := func(kind uint16, value []byte) []byte {
		size := 4 + len(value)
		out := make([]byte, (size+3)&^3)
		binary.NativeEndian.PutUint16(out[:2], uint16(size))
		binary.NativeEndian.PutUint16(out[2:4], kind)
		copy(out[4:], value)
		return out
	}
	data := make([]byte, unix.SizeofIfInfomsg)
	binary.NativeEndian.PutUint32(data[4:8], 42)
	data = append(data, attribute(unix.IFLA_IFNAME, []byte("vh0\x00"))...)
	data = append(data, attribute(unix.IFLA_ADDRESS, []byte{2, 17, 34, 51, 68, 85})...)
	data = append(data, attribute(unix.IFLA_LINKINFO|unix.NLA_F_NESTED, attribute(unix.IFLA_INFO_KIND, []byte("veth\x00")))...)
	got, err := parseResourceLink(data)
	if err != nil || *got != (resourceLinkIdentity{Index: 42, Name: "vh0", Address: "02:11:22:33:44:55", Kind: "veth"}) {
		t.Fatalf("nested link attributes: %+v %v", got, err)
	}
	for _, bad := range [][]byte{data[:15], data[:17], append(append([]byte(nil), data...), 0), append(append([]byte(nil), data...), 8, 0, 1, 0)} {
		if _, err := parseResourceLink(bad); err == nil {
			t.Fatal("malformed link inventory accepted")
		}
	}
}

func TestResourceLinksLookupAsksForOneLink(t *testing.T) {
	lo, err := resourceNetworkLinkAt("lo", 0)
	if err != nil || lo == nil || lo.Name != "lo" || lo.Index <= 0 {
		t.Fatalf("by name: %+v %v", lo, err)
	}
	for name, tc := range map[string]struct {
		name  string
		index int
		want  *resourceLinkIdentity
	}{
		"by index":                     {"", lo.Index, lo},
		"renamed, index still there":   {"gr-absent", lo.Index, lo},
		"the name wins":                {"lo", 1<<31 - 1, lo},
		"neither":                      {"gr-absent", 1<<31 - 1, nil},
		"absent name without an index": {"gr-absent", 0, nil},
	} {
		got, err := resourceNetworkLinkAt(tc.name, tc.index)
		if err != nil || (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
			t.Errorf("%s: %+v %v, want %+v", name, got, err, tc.want)
		}
	}
	if _, err := resourceNetworkLinkAt("a-name-that-is-too-long", 0); err == nil {
		t.Error("a name no link can have was looked up")
	}
}
