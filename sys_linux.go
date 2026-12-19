//go:build linux

package main

import (
	"errors"
	"net"
	"os/exec"
	"strings"
)

func interfaceLabels() map[string]string {
	m := map[string]string{}
	ifcs, _ := net.Interfaces()
	for _, i := range ifcs {
		n := i.Name
		switch {
		case strings.HasPrefix(n, "wl"):
			m[n] = "Wi-Fi"
		case strings.HasPrefix(n, "ww"):
			m[n] = "Modem 4G/5G"
		case strings.HasPrefix(n, "usb"), strings.HasPrefix(n, "enx"):
			m[n] = "USB (telefono o chiavetta)"
		case strings.HasPrefix(n, "en"), strings.HasPrefix(n, "eth"):
			m[n] = "Ethernet"
		}
	}
	return m
}

// setSystemProxy uses the GNOME settings (also read by most browsers on
// GNOME-based desktops). Other desktops: set the proxy by hand (see README).
func setSystemProxy(on bool, httpAddr, socksAddr string) error {
	if _, err := exec.LookPath("gsettings"); err != nil {
		return errors.New("gsettings non trovato: imposta il proxy a mano (vedi README)")
	}
	run := func(a ...string) error { return exec.Command("gsettings", a...).Run() }
	if !on {
		return run("set", "org.gnome.system.proxy", "mode", "none")
	}
	hh, hp, _ := strings.Cut(httpAddr, ":")
	sh, sp, _ := strings.Cut(socksAddr, ":")
	for _, kv := range [][]string{
		{"org.gnome.system.proxy.http", "host", hh}, {"org.gnome.system.proxy.http", "port", hp},
		{"org.gnome.system.proxy.https", "host", hh}, {"org.gnome.system.proxy.https", "port", hp},
		{"org.gnome.system.proxy.socks", "host", sh}, {"org.gnome.system.proxy.socks", "port", sp},
		{"org.gnome.system.proxy", "ignore-hosts", "['localhost', '127.0.0.0/8', '::1', '10.0.0.0/8', '172.16.0.0/12', '192.168.0.0/16', '*.local']"},
	} {
		if err := run("set", kv[0], kv[1], kv[2]); err != nil {
			return err
		}
	}
	return run("set", "org.gnome.system.proxy", "mode", "manual")
}

func openBrowser(url string) { _ = exec.Command("xdg-open", url).Start() }

func platformInit() {}
