//go:build darwin

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"os/exec"
	"strings"
	"sync"
	"time"
)

var (
	labelsMu    sync.Mutex
	labelsCache map[string]string
	labelsAt    time.Time
)

// interfaceLabels maps en0 -> "Wi-Fi", en7 -> "iPhone USB" and so on, from
// networksetup. Cached for 30 seconds.
func interfaceLabels() map[string]string {
	labelsMu.Lock()
	defer labelsMu.Unlock()
	if labelsCache != nil && time.Since(labelsAt) < 30*time.Second {
		return labelsCache
	}
	out, err := exec.Command("/usr/sbin/networksetup", "-listallhardwareports").Output()
	m := map[string]string{}
	if err == nil {
		var port string
		for _, line := range strings.Split(string(out), "\n") {
			if v, ok := strings.CutPrefix(line, "Hardware Port: "); ok {
				port = strings.TrimSpace(v)
			} else if v, ok := strings.CutPrefix(line, "Device: "); ok && port != "" {
				m[strings.TrimSpace(v)] = port
				port = ""
			}
		}
	}
	labelsCache, labelsAt = m, time.Now()
	return m
}

func networkServices() ([]string, error) {
	out, err := exec.Command("/usr/sbin/networksetup", "-listallnetworkservices").Output()
	if err != nil {
		return nil, err
	}
	var s []string
	for i, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if i == 0 || line == "" || strings.HasPrefix(line, "*") {
			continue
		}
		s = append(s, line)
	}
	return s, nil
}

// setSystemProxy turns the macOS proxy settings on or off for every active
// network service. macOS may ask for the administrator password.
func setSystemProxy(on bool, httpAddr, socksAddr string) error {
	hh, hp, _ := strings.Cut(httpAddr, ":")
	sh, sp, _ := strings.Cut(socksAddr, ":")
	svcs, err := networkServices()
	if err != nil {
		return err
	}
	run := func(args ...string) error {
		if out, err := exec.Command("/usr/sbin/networksetup", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("networksetup %s: %v %s", args[0], err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	state := "off"
	if on {
		state = "on"
	}
	var firstErr error
	keep := func(e error) {
		if e != nil && firstErr == nil {
			firstErr = e
		}
	}
	for _, s := range svcs {
		if on {
			keep(run("-setwebproxy", s, hh, hp))
			keep(run("-setsecurewebproxy", s, hh, hp))
			keep(run("-setsocksfirewallproxy", s, sh, sp))
			keep(run("-setproxybypassdomains", s, "localhost", "127.0.0.1", "*.local", "169.254/16", "10/8", "172.16/12", "192.168/16"))
		}
		keep(run("-setwebproxystate", s, state))
		keep(run("-setsecurewebproxystate", s, state))
		keep(run("-setsocksfirewallproxystate", s, state))
	}
	return firstErr
}

func openBrowser(url string) { _ = exec.Command("open", url).Start() }

// platformInit: opened from Finder, the app starts a detached copy of itself
// and quits at once. The detached copy does the work, so opening the app again
// later only brings up the panel (the copy finds the panel port busy).
func platformInit() {
	exe, err := os.Executable()
	if err != nil || !strings.Contains(exe, ".app/Contents/MacOS/") || os.Getenv("LEDUEVIE_CHILD") != "" {
		return
	}
	home, _ := os.UserHomeDir()
	logDir := filepath.Join(home, "Library", "Logs", "MBStudio91")
	_ = os.MkdirAll(logDir, 0o755)
	logf, _ := os.OpenFile(filepath.Join(logDir, "LeDueVie.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Env = append(os.Environ(), "LEDUEVIE_CHILD=1")
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err == nil {
		os.Exit(0)
	}
}
