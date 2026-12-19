//go:build !darwin && !linux && !windows

package main

import "syscall"

// Other systems are not supported: sockets follow the normal routing table.
func bindControl(int, string) func(network, address string, c syscall.RawConn) error {
	return nil
}
