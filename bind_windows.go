//go:build windows

package main

import (
	"strings"
	"syscall"
)

// Windows socket options (ws2ipdef.h).
const (
	ipUnicastIf   = 31 // IP_UNICAST_IF, value is the interface index in network byte order
	ipv6UnicastIf = 31 // IPV6_UNICAST_IF, value is the interface index in host byte order
	ipprotoIPv6   = 41
)

// bindControl sends the socket out of one interface. Windows keeps a default
// route per interface, so IP_UNICAST_IF picks that interface's gateway.
func bindControl(index int, _ string) func(network, address string, c syscall.RawConn) error {
	return func(network, _ string, c syscall.RawConn) error {
		var serr error
		err := c.Control(func(fd uintptr) {
			h := syscall.Handle(fd)
			if strings.HasSuffix(network, "6") {
				serr = syscall.SetsockoptInt(h, ipprotoIPv6, ipv6UnicastIf, index)
				return
			}
			be := int(uint32(index)>>24 | (uint32(index)>>8)&0xff00 | (uint32(index)<<8)&0xff0000 | uint32(index)<<24)
			serr = syscall.SetsockoptInt(h, syscall.IPPROTO_IP, ipUnicastIf, be)
		})
		if err != nil {
			return err
		}
		return serr
	}
}
