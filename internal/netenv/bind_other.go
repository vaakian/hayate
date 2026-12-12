//go:build !darwin

package netenv

import "syscall"

// bindControl does nothing off macOS: sockets follow the routing table.
func bindControl(int) func(network, address string, c syscall.RawConn) error { return nil }

// CanBind tells whether sockets can be pinned to an interface here.
const CanBind = false
