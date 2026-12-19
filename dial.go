package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

// raceDelay: if the first link has not connected yet after this time, the next
// link starts a parallel attempt and the first to answer wins.
const raceDelay = 900 * time.Millisecond

var errNoLink = errors.New("nessuna linea disponibile")

// Dial opens a TCP connection to host:port through the best link.
func (m *Manager) Dial(parent context.Context, host, port string) (net.Conn, error) {
	cands := m.Pick(host)
	if len(cands) == 0 {
		return nil, errNoLink
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()

	type result struct {
		c   net.Conn
		l   *Link
		err error
	}
	ch := make(chan result, len(cands))
	start := func(l *Link) {
		go func() {
			c, err := m.dialVia(ctx, l, host, port)
			ch <- result{c, l, err}
		}()
	}
	started, pending := 1, 1
	start(cands[0])
	timer := time.NewTimer(raceDelay)
	defer timer.Stop()
	var lastErr error
	for pending > 0 {
		select {
		case r := <-ch:
			pending--
			if r.err == nil {
				// close any late winner
				go func(n int) {
					for i := 0; i < n; i++ {
						if x := <-ch; x.c != nil {
							x.c.Close()
						}
					}
				}(pending)
				m.noteSticky(host, r.l)
				return m.track(r.c, r.l), nil
			}
			lastErr = fmt.Errorf("%s: %w", r.l.Label, r.err)
			if started < len(cands) {
				start(cands[started])
				started++
				pending++
			}
		case <-timer.C:
			if started < len(cands) {
				start(cands[started])
				started++
				pending++
				timer.Reset(raceDelay)
			}
		}
	}
	return nil, lastErr
}

func (m *Manager) dialVia(ctx context.Context, l *Link, host, port string) (net.Conn, error) {
	m.mu.RLock()
	idx, name, v6 := l.Index, l.Name, l.HasV6
	m.mu.RUnlock()
	ips, err := m.resolve(ctx, idx, name, v6, host)
	if err != nil {
		return nil, err
	}
	d := net.Dialer{Timeout: 8 * time.Second, KeepAlive: 15 * time.Second, Control: bindControl(idx, name)}
	var lastErr error
	for i, ip := range ips {
		if i >= 3 {
			break
		}
		network := "tcp4"
		if ip.To4() == nil {
			network = "tcp6"
		}
		c, err := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return c, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("nessun indirizzo per %s", host)
	}
	return nil, lastErr
}

// resolve looks the name up with DNS queries sent out of the same link, so a
// link without the Wi-Fi router's DNS still works. Results are cached briefly.
func (m *Manager) resolve(ctx context.Context, idx int, name string, v6 bool, host string) ([]net.IP, error) {
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		return []net.IP{ip}, nil
	}
	key := strings.ToLower(host)
	m.dnsMu.Lock()
	if e, ok := m.dnsCache[key]; ok && time.Now().Before(e.expires) {
		m.dnsMu.Unlock()
		return e.ips, nil
	}
	m.dnsMu.Unlock()

	m.cfg.mu.Lock()
	servers := append([]string(nil), m.cfg.DNS...)
	m.cfg.mu.Unlock()
	r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		d := net.Dialer{Timeout: 2 * time.Second, Control: bindControl(idx, name)}
		nw := "udp4"
		if strings.HasPrefix(network, "tcp") {
			nw = "tcp4"
		}
		var err error
		for _, s := range servers {
			var c net.Conn
			if c, err = d.DialContext(ctx, nw, s); err == nil {
				return c, nil
			}
		}
		return nil, err
	}}
	lctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	ips, err := r.LookupIP(lctx, "ip4", host)
	if (err != nil || len(ips) == 0) && v6 {
		ips, err = r.LookupIP(lctx, "ip6", host)
	}
	if err != nil || len(ips) == 0 {
		// last resort: the system resolver
		ips, err = net.DefaultResolver.LookupIP(ctx, "ip", host)
	}
	if err != nil {
		return nil, err
	}
	m.dnsMu.Lock()
	m.dnsCache[key] = dnsEntry{ips: ips, expires: time.Now().Add(60 * time.Second)}
	m.dnsMu.Unlock()
	return ips, nil
}

// ---------------------------------------------------------------- tracking

type countingConn struct {
	net.Conn
	l    *Link
	m    *Manager
	once sync.Once
}

func (m *Manager) track(c net.Conn, l *Link) net.Conn {
	cc := &countingConn{Conn: c, l: l, m: m}
	l.active.Add(1)
	m.mu.Lock()
	l.conns[cc] = struct{}{}
	m.mu.Unlock()
	return cc
}

func (c *countingConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.l.rx.Add(uint64(n))
	return n, err
}

func (c *countingConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.l.tx.Add(uint64(n))
	return n, err
}

func (c *countingConn) CloseWrite() error {
	if t, ok := c.Conn.(*net.TCPConn); ok {
		return t.CloseWrite()
	}
	return c.Close()
}

func (c *countingConn) Close() error {
	c.once.Do(func() {
		c.l.active.Add(-1)
		c.m.mu.Lock()
		delete(c.l.conns, c)
		c.m.mu.Unlock()
	})
	return c.Conn.Close()
}

type closeWriter interface{ CloseWrite() error }

// relay copies both ways until both sides are done.
func relay(a, b net.Conn) {
	var wg sync.WaitGroup
	cp := func(dst, src net.Conn) {
		defer wg.Done()
		_, _ = io.Copy(dst, src)
		if cw, ok := dst.(closeWriter); ok {
			_ = cw.CloseWrite()
		} else {
			dst.Close()
		}
	}
	wg.Add(2)
	go cp(a, b)
	go cp(b, a)
	wg.Wait()
	a.Close()
	b.Close()
}
