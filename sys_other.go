//go:build !darwin && !linux && !windows

package main

import "errors"

func interfaceLabels() map[string]string { return map[string]string{} }

func setSystemProxy(bool, string, string) error {
	return errors.New("proxy di sistema non supportato su questo sistema")
}

func openBrowser(string) {}

func platformInit() {}
