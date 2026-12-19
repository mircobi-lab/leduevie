package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func testManager(t *testing.T) *Manager {
	cfg := defaultConfig()
	m := NewManager(cfg)
	m.noDiscovery, m.noHealth = true, true
	return m
}

func TestSiteKey(t *testing.T) {
	for in, want := range map[string]string{
		"www.example.com": "example.com", "login.bank.co.uk": "bank.co.uk",
		"example.com": "example.com", "1.2.3.4": "1.2.3.4", "a.b.c.com.br": "c.com.br",
	} {
		if got := siteKey(in); got != want {
			t.Errorf("siteKey(%q)=%q want %q", in, got, want)
		}
	}
}

func TestPickBalanceAndFailover(t *testing.T) {
	m := testManager(t)
	a := m.AddLink("wifi0", 1, net.IPv4(10, 0, 0, 2), true)
	b := m.AddLink("cell0", 2, net.IPv4(10, 0, 1, 2), true)
	m.cfg.Sticky = false

	// balance: the link with fewer active connections comes first
	a.active.Store(4)
	if got := m.Pick("x.com")[0]; got != b {
		t.Fatalf("balance picked %s", got.Name)
	}
	// weight: wifi weight 10 vs cell 1 → wifi preferred despite more conns
	w10, w1 := 10, 1
	m.SetLink("wifi0", nil, &w10)
	m.SetLink("cell0", nil, &w1)
	if got := m.Pick("x.com")[0]; got != a {
		t.Fatalf("weight picked %s", got.Name)
	}
	// failover: order decides, unhealthy is skipped
	m.cfg.Mode = ModeFailover
	if got := m.Pick("x.com")[0]; got != a {
		t.Fatalf("failover primary %s", got.Name)
	}
	a.healthy = false
	if p := m.Pick("x.com"); len(p) != 1 || p[0] != b {
		t.Fatalf("failover skipped down link wrong: %v", p)
	}
	// disabled links are never used
	off := false
	m.SetLink("cell0", &off, nil)
	if p := m.Pick("x.com"); len(p) != 1 || p[0] != a {
		t.Fatalf("all down: expected stale fallback to enabled wifi, got %v", p)
	}
}

func TestSticky(t *testing.T) {
	m := testManager(t)
	a := m.AddLink("wifi0", 1, nil, true)
	b := m.AddLink("cell0", 2, nil, true)
	m.noteSticky("www.bank.it", b)
	a.active.Store(0)
	b.active.Store(50)
	if got := m.Pick("login.bank.it")[0]; got != b {
		t.Fatalf("sticky ignored: %s", got.Name)
	}
}

// ---------------------------------------------------------------- integration (Linux, root)

func needLoopbackBinding(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("serve Linux con root per SO_BINDTODEVICE")
	}
}

func echoServer(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
	return ln.Addr().String()
}

func loIndex(t *testing.T) int {
	i, err := net.InterfaceByName("lo")
	if err != nil {
		t.Skip("no lo")
	}
	return i.Index
}

func TestSOCKSAndFailover(t *testing.T) {
	needLoopbackBinding(t)
	m := testManager(t)
	m.cfg.Mode = ModeFailover
	// first link does not exist: binding fails and the dial must move to lo
	m.AddLink("ghost9", 9999, nil, true)
	lo := m.AddLink("lo", loIndex(t), net.IPv4(127, 0, 0, 1), true)
	m.cfg.Order = []string{"ghost9", "lo"}

	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	go m.ServeSOCKS(ln)

	target := echoServer(t)
	host, port, _ := net.SplitHostPort(target)
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	c.Write([]byte{5, 1, 0})
	rep := make([]byte, 2)
	io.ReadFull(c, rep)
	req := []byte{5, 1, 0, 1}
	req = append(req, net.ParseIP(host).To4()...)
	p := make([]byte, 2)
	var pn int
	fmt.Sscan(port, &pn)
	binary.BigEndian.PutUint16(p, uint16(pn))
	req = append(req, p...)
	c.Write(req)
	r := make([]byte, 10)
	if _, err := io.ReadFull(c, r); err != nil || r[1] != 0 {
		t.Fatalf("socks reply %v %v", r, err)
	}
	c.Write([]byte("ciao due vie"))
	got := make([]byte, 12)
	if _, err := io.ReadFull(c, got); err != nil || string(got) != "ciao due vie" {
		t.Fatalf("echo %q %v", got, err)
	}
	if lo.active.Load() != 1 || lo.tx.Load() == 0 {
		t.Fatalf("stats active=%d tx=%d", lo.active.Load(), lo.tx.Load())
	}
}

func TestHTTPProxy(t *testing.T) {
	needLoopbackBinding(t)
	m := testManager(t)
	m.AddLink("lo", loIndex(t), net.IPv4(127, 0, 0, 1), true)

	web, _ := net.Listen("tcp", "127.0.0.1:0")
	defer web.Close()
	go http.Serve(web, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "pagina "+r.URL.Path) }))

	pl, _ := net.Listen("tcp", "127.0.0.1:0")
	defer pl.Close()
	go http.Serve(pl, httpProxy{m})

	// plain HTTP through the proxy
	c, _ := net.Dial("tcp", pl.Addr().String())
	fmt.Fprintf(c, "GET http://%s/uno HTTP/1.1\r\nHost: %s\r\n\r\n", web.Addr(), web.Addr())
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	c.Close()
	if string(b) != "pagina /uno" {
		t.Fatalf("plain body %q", b)
	}

	// CONNECT tunnel
	echo := echoServer(t)
	c2, _ := net.Dial("tcp", pl.Addr().String())
	defer c2.Close()
	fmt.Fprintf(c2, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", echo, echo)
	br := bufio.NewReader(c2)
	line, _ := br.ReadString('\n')
	if !strings.Contains(line, "200") {
		t.Fatalf("connect: %q", line)
	}
	br.ReadString('\n')
	c2.Write([]byte("tunnel"))
	got := make([]byte, 6)
	io.ReadFull(br, got)
	if string(got) != "tunnel" {
		t.Fatalf("tunnel %q", got)
	}
}

func TestDialNoLink(t *testing.T) {
	m := testManager(t)
	if _, err := m.Dial(context.Background(), "example.com", "80"); err != errNoLink {
		t.Fatalf("want errNoLink, got %v", err)
	}
}

func TestPanelGuards(t *testing.T) {
	m := testManager(t)
	a := &App{m: m, cfg: m.cfg, quit: make(chan struct{})}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	go http.Serve(ln, a.routes())
	base := "http://" + ln.Addr().String()
	if r, err := http.Get(base + "/api/status"); err != nil || r.StatusCode != 200 {
		t.Fatalf("status %v %v", r, err)
	}
	r, _ := http.Post(base+"/api/set", "application/json", strings.NewReader(`{"mode":"riserva"}`))
	if r.StatusCode != 403 {
		t.Fatalf("POST senza intestazione: %d", r.StatusCode)
	}
	req, _ := http.NewRequest("GET", base+"/api/status", nil)
	req.Host = "evil.example"
	r, _ = http.DefaultClient.Do(req)
	if r.StatusCode != 403 {
		t.Fatalf("host estraneo: %d", r.StatusCode)
	}
	req, _ = http.NewRequest("POST", base+"/api/set", strings.NewReader(`{"mode":"riserva"}`))
	req.Header.Set("X-LeDueVie", "1")
	r, _ = http.DefaultClient.Do(req)
	if r.StatusCode != 200 || m.cfg.Mode != ModeFailover {
		t.Fatalf("set: %d %s", r.StatusCode, m.cfg.Mode)
	}
	r, _ = http.Get(base + "/")
	b, _ := io.ReadAll(r.Body)
	if !strings.Contains(string(b), "LE DUE VIE") {
		t.Fatal("index non servito")
	}
}
