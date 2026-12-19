//go:build darwin

package main

import (
	"strings"
	"syscall"
)

// bindControl ties a socket to one interface. macOS keeps a default route per
// interface ("scoped routing"), so IP_BOUND_IF is enough to send the traffic
// out of that link even when it is not the primary one in System Settings.
func bindControl(index int, _ string) func(network, address string, c syscall.RawConn) error {
	return func(network, _ string, c syscall.RawConn) error {
		var serr error
		err := c.Control(func(fd uintptr) {
			if strings.HasSuffix(network, "6") {
				serr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IPV6, syscall.IPV6_BOUND_IF, index)
			} else {
				serr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_BOUND_IF, index)
			}
		})
		if err != nil {
			return err
		}
		return serr
	}
}
