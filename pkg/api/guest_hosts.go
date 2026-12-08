package api

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// HostEntry is one Compose extra_hosts entry: Host resolves to IP in the
// guest's /etc/hosts (ADR-20261208090000).
type HostEntry struct {
	Host string `json:"host"`
	IP   string `json:"ip"`
}

// CloneHostEntries returns a copy of entries; nil stays nil.
func CloneHostEntries(entries []HostEntry) []HostEntry {
	return slices.Clone(entries)
}

// EqualHostEntries reports whether two entry lists are the same, in order:
// /etc/hosts resolves a name to its first line, so order matters.
func EqualHostEntries(a, b []HostEntry) bool {
	return slices.Equal(a, b)
}

// ValidateGuestHostname checks a Compose hostname: an RFC 1123 host name
// the kernel accepts (at most GuestHostnameMaxLen bytes).
func ValidateGuestHostname(name string) error {
	if name == "" {
		return nil
	}
	if len(name) > GuestHostnameMaxLen {
		return fmt.Errorf("hostname %q is longer than %d characters", name, GuestHostnameMaxLen)
	}
	if !validHostName(name) {
		return fmt.Errorf("hostname %q must be letters, digits, hyphens and dots, each label starting and ending with a letter or digit", name)
	}
	return nil
}

// ValidateHostEntries checks Compose extra_hosts entries: at most
// ExtraHostsMax, each a valid host name and an IP address without a zone.
func ValidateHostEntries(entries []HostEntry) error {
	if len(entries) > ExtraHostsMax {
		return fmt.Errorf("extra_hosts has %d entries; the limit is %d", len(entries), ExtraHostsMax)
	}
	for _, entry := range entries {
		if len(entry.Host) > 253 || !validHostName(entry.Host) {
			return fmt.Errorf("extra_hosts name %q is not a valid host name", entry.Host)
		}
		addr, err := netip.ParseAddr(entry.IP)
		if err != nil || addr.Zone() != "" || addr.String() != entry.IP {
			return fmt.Errorf("extra_hosts %s: %q is not an IP address", entry.Host, entry.IP)
		}
	}
	return nil
}

// validHostName reports an RFC 1123 host name: dot-separated labels of
// letters, digits and hyphens, at most 63 bytes each, starting and ending
// with a letter or digit.
func validHostName(name string) bool {
	if name == "" {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !hostLabelRune(r) {
				return false
			}
		}
	}
	return true
}

func hostLabelRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-'
}
