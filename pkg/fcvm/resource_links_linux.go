//go:build linux

// adr: 476
package fcvm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func resourceNetworkContext() (*resourceMountIdentity, error) {
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return nil, err
	}
	info, err := os.Stat("/proc/self/ns/net")
	if err != nil {
		return nil, err
	}
	s, ok := info.Sys().(*syscall.Stat_t)
	id := resourceMountIdentity{BootID: strings.TrimSpace(string(boot))}
	if !ok || s.Ino == 0 || !looksLikeInstanceID(id.BootID) {
		return nil, errors.New("invalid network namespace context")
	}
	id.Namespace = s.Ino
	return &id, nil
}

// Query rtnetlink in the actual calling network namespace. sysfs may still
// expose another namespace's links after setns/unshare and is not authority.
//
// Each lookup asks for one link, never for the whole table: the kernel marks a
// table dump interrupted whenever any link changes while it is read, so a burst
// of starts, each adding and removing its own veths, kept failing the others.
// The name comes first; a renamed owned index must retain the slot.
func resourceNetworkLinkAt(name string, index int) (*resourceLinkIdentity, error) {
	if name != "" {
		link, err := resourceNetworkLinkGet(0, name)
		if err != nil || link != nil {
			return link, err
		}
	}
	if index <= 0 {
		return nil, nil
	}
	return resourceNetworkLinkGet(index, "")
}

// resourceNetworkLinkGet reads the link with this index or, when index is 0,
// this name. It returns nil without an error when there is none.
func resourceNetworkLinkGet(index int, name string) (*resourceLinkIdentity, error) {
	var attributes []byte
	if index == 0 {
		if len(name) >= unix.IFNAMSIZ {
			return nil, fmt.Errorf("link name %q is too long", name)
		}
		attributes = make([]byte, (unix.SizeofRtAttr+len(name)+1+3)&^3)
		binary.NativeEndian.PutUint16(attributes[:2], uint16(unix.SizeofRtAttr+len(name)+1))
		binary.NativeEndian.PutUint16(attributes[2:4], unix.IFLA_IFNAME)
		copy(attributes[unix.SizeofRtAttr:], name)
	}
	messages, err := resourceLinkRequest(unix.RTM_GETLINK, unix.NLM_F_REQUEST, index, attributes)
	if err != nil {
		return nil, err
	}
	for _, msg := range messages {
		if msg.Header.Seq != 1 {
			continue
		}
		switch msg.Header.Type {
		case unix.RTM_NEWLINK:
			return parseResourceLink(msg.Data)
		case unix.NLMSG_ERROR:
			if len(msg.Data) < 4 {
				return nil, errors.New("short rtnetlink error")
			}
			code := syscall.Errno(-int32(binary.NativeEndian.Uint32(msg.Data[:4])))
			if code == unix.ENODEV {
				return nil, nil
			}
			return nil, fmt.Errorf("read link %q index %d: %w", name, index, code)
		}
	}
	return nil, errors.New("rtnetlink link answer missing")
}

// resourceLinkRequest sends one link request and returns the kernel's answer.
func resourceLinkRequest(kind, flags uint16, index int, attributes []byte) ([]syscall.NetlinkMessage, error) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return nil, err
	}
	defer func() { _ = unix.Close(fd) }()
	if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Sec: 5}); err != nil {
		return nil, err
	}
	request := make([]byte, unix.NLMSG_HDRLEN+unix.SizeofIfInfomsg, unix.NLMSG_HDRLEN+unix.SizeofIfInfomsg+len(attributes))
	request = append(request, attributes...)
	binary.NativeEndian.PutUint32(request[:4], uint32(len(request)))
	binary.NativeEndian.PutUint16(request[4:6], kind)
	binary.NativeEndian.PutUint16(request[6:8], flags)
	binary.NativeEndian.PutUint32(request[8:12], 1)
	binary.NativeEndian.PutUint32(request[unix.NLMSG_HDRLEN+4:unix.NLMSG_HDRLEN+8], uint32(index))
	if err := unix.Sendto(fd, request, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return nil, err
	}
	response := make([]byte, 32<<10)
	n, _, recvFlags, from, err := unix.Recvmsg(fd, response, nil, 0)
	for errors.Is(err, unix.EINTR) { // a receive timeout turns off SA_RESTART
		n, _, recvFlags, from, err = unix.Recvmsg(fd, response, nil, 0)
	}
	if err != nil {
		return nil, err
	}
	if sender, ok := from.(*unix.SockaddrNetlink); !ok || sender.Pid != 0 {
		return nil, errors.New("unexpected rtnetlink sender")
	}
	if recvFlags&unix.MSG_TRUNC != 0 {
		return nil, errors.New("rtnetlink answer is too long")
	}
	return syscall.ParseNetlinkMessage(response[:n])
}

func parseResourceLink(data []byte) (*resourceLinkIdentity, error) {
	if len(data) < unix.SizeofIfInfomsg {
		return nil, errors.New("short rtnetlink interface")
	}
	l := &resourceLinkIdentity{Index: int(int32(binary.NativeEndian.Uint32(data[4:8])))}
	err := resourceLinkAttributes(data[unix.SizeofIfInfomsg:], func(kind uint16, value []byte) error {
		switch kind {
		case unix.IFLA_IFNAME:
			l.Name = strings.TrimRight(string(value), "\x00")
		case unix.IFLA_ADDRESS:
			if len(value) == 6 {
				l.Address = net.HardwareAddr(value).String()
			}
		case unix.IFLA_LINKINFO:
			return resourceLinkAttributes(value, func(kind uint16, value []byte) error {
				if kind == unix.IFLA_INFO_KIND {
					l.Kind = strings.TrimRight(string(value), "\x00")
				}
				return nil
			})
		}
		return nil
	})
	if err != nil || l.Index <= 0 || l.Name == "" {
		return nil, errors.Join(errors.New("invalid rtnetlink interface"), err)
	}
	return l, nil
}

func resourceLinkAttributes(data []byte, visit func(uint16, []byte) error) error {
	for len(data) != 0 {
		if len(data) < unix.SizeofRtAttr {
			return errors.New("short rtnetlink attribute")
		}
		size := int(binary.NativeEndian.Uint16(data[:2]))
		kind := binary.NativeEndian.Uint16(data[2:4]) & 0x3fff
		aligned := (size + 3) &^ 3
		if size < unix.SizeofRtAttr || aligned > len(data) {
			return errors.New("invalid rtnetlink attribute length")
		}
		if err := visit(kind, data[unix.SizeofRtAttr:size]); err != nil {
			return err
		}
		data = data[aligned:]
	}
	return nil
}

// RTM_DELLINK addresses the checked index, avoiding a later name lookup. Linux
// has no compare-and-delete operation for an address; index reuse remains a race.
func resourceNetworkLinkDelete(index int) error {
	if index <= 0 || index > 1<<31-1 {
		return errors.New("invalid veth deletion index")
	}
	messages, err := resourceLinkRequest(unix.RTM_DELLINK, unix.NLM_F_REQUEST|unix.NLM_F_ACK, index, nil)
	if err != nil {
		return err
	}
	for _, msg := range messages {
		if msg.Header.Type != unix.NLMSG_ERROR || msg.Header.Seq != 1 || len(msg.Data) < 4 {
			continue
		}
		code := int32(binary.NativeEndian.Uint32(msg.Data[:4]))
		if code == 0 {
			return nil
		}
		return fmt.Errorf("delete veth index %d: %w", index, syscall.Errno(-code))
	}
	return errors.New("veth deletion acknowledgement missing")
}
