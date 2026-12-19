//go:build linux

package main

import "syscall"

// bindControl ties a socket to one interface with SO_BINDTODEVICE.
// It needs root or the CAP_NET_RAW capability (see README).
func bindControl(_ int, name string) func(network, address string, c syscall.RawConn) error {
	return func(_, _ string, c syscall.RawConn) error {
		var serr error
		err := c.Control(func(fd uintptr) {
			serr = syscall.BindToDevice(int(fd), name)
		})
		if err != nil {
			return err
		}
		return serr
	}
}
