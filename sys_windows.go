//go:build windows

package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// On Windows net.Interfaces already returns friendly names ("Wi-Fi",
// "Cellulare", "Ethernet 2"), so no extra labels are needed.
func interfaceLabels() map[string]string { return map[string]string{} }

func init() {
	// Windows names: skip virtual adapters too.
	skipPrefixes = append(skipPrefixes, "Loopback", "vEthernet", "Teredo", "isatap", "VirtualBox", "VMware", "Hyper-V")
}

const inetKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings`

func reg(args ...string) error {
	cmd := exec.Command("reg", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("reg %s: %v %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

// setSystemProxy writes the user's Internet Settings (used by Edge, Chrome and
// most Windows apps) and tells WinINet to reload them.
func setSystemProxy(on bool, httpAddr, socksAddr string) error {
	if !on {
		if err := reg("add", inetKey, "/v", "ProxyEnable", "/t", "REG_DWORD", "/d", "0", "/f"); err != nil {
			return err
		}
		refreshInternetSettings()
		return nil
	}
	server := fmt.Sprintf("http=%s;https=%s;socks=%s", httpAddr, httpAddr, socksAddr)
	for _, a := range [][]string{
		{"add", inetKey, "/v", "ProxyServer", "/t", "REG_SZ", "/d", server, "/f"},
		{"add", inetKey, "/v", "ProxyOverride", "/t", "REG_SZ", "/d", "<local>;localhost;127.*;10.*;172.16.*;192.168.*", "/f"},
		{"add", inetKey, "/v", "ProxyEnable", "/t", "REG_DWORD", "/d", "1", "/f"},
	} {
		if err := reg(a...); err != nil {
			return err
		}
	}
	refreshInternetSettings()
	return nil
}

func refreshInternetSettings() {
	wininet := syscall.NewLazyDLL("wininet.dll")
	p := wininet.NewProc("InternetSetOptionW")
	if p.Find() != nil {
		return
	}
	const settingsChanged, refresh = 39, 37
	p.Call(0, settingsChanged, 0, 0)
	p.Call(0, refresh, 0, 0)
}

func openBrowser(url string) {
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Start()
}

// platformInit: the Windows build has no console window, so the log goes to
// %LOCALAPPDATA%\MBStudio91\LeDueVie\leduevie.log.
func platformInit() {
	dir := filepath.Join(os.Getenv("LOCALAPPDATA"), "MBStudio91", "LeDueVie")
	_ = os.MkdirAll(dir, 0o755)
	if f, err := os.OpenFile(filepath.Join(dir, "leduevie.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		log.SetOutput(f)
	}
}
