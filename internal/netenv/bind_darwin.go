package netenv

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// bindControl returns a socket Control function pinning sockets to the
// interface with this index (IP_BOUND_IF / IPV6_BOUND_IF), so their
// traffic leaves through it whatever routes a VPN installed. Connections a
// bound listener accepts stay bound.
func bindControl(index int) func(network, address string, c syscall.RawConn) error {
	return func(network, address string, c syscall.RawConn) error {
		var serr error
		err := c.Control(func(fd uintptr) {
			switch network {
			case "tcp6", "udp6":
				serr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF, index)
			default:
				serr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, index)
			}
		})
		if err != nil {
			return err
		}
		return serr
	}
}

// CanBind tells whether sockets can be pinned to an interface here.
const CanBind = true
