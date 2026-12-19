package main

import (
	"context"
	"log"
	"math/rand"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Link is one internet connection (an interface such as en0 for Wi-Fi or the
// iPhone USB interface for 4G).
type Link struct {
	Name  string
	Label string
	Index int
	IPv4  net.IP
	HasV6 bool

	enabled bool
	weight  int
	healthy bool
	fails   int
	rttMs   float64
	checked time.Time

	active atomic.Int64
	rx, tx atomic.Uint64

	lastRx, lastTx uint64
	rateRx, rateTx float64

	conns map[*countingConn]struct{}
}

type stickyEntry struct {
	link    string
	expires time.Time
}

// Manager keeps the list of links, checks their health and picks one for each
// new connection.
type Manager struct {
	cfg *Config

	mu     sync.RWMutex
	links  map[string]*Link
	sticky map[string]stickyEntry

	dnsMu    sync.Mutex
	dnsCache map[string]dnsEntry

	// test hooks
	noDiscovery bool
	noHealth    bool

	labeler func() map[string]string
}

type dnsEntry struct {
	ips     []net.IP
	expires time.Time
}

func NewManager(cfg *Config) *Manager {
	return &Manager{
		cfg:      cfg,
		links:    map[string]*Link{},
		sticky:   map[string]stickyEntry{},
		dnsCache: map[string]dnsEntry{},
		labeler:  interfaceLabels,
	}
}

// skipPrefixes lists interfaces that are never an internet uplink (or are
// tunnels that would loop the traffic).
var skipPrefixes = []string{"lo", "utun", "awdl", "llw", "bridge", "ap", "anpi", "gif", "stf",
	"docker", "veth", "virbr", "tun", "tap", "br-", "vmnet", "vboxnet", "tailscale", "wg", "zt"}

func usableInterface(ifc net.Interface) bool {
	if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
		return false
	}
	for _, p := range skipPrefixes {
		if strings.HasPrefix(ifc.Name, p) {
			return false
		}
	}
	return true
}

func interfaceAddrs(ifc net.Interface) (v4 net.IP, v6 bool) {
	addrs, err := ifc.Addrs()
	if err != nil {
		return nil, false
	}
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip := ipn.IP
		if ip.IsLinkLocalUnicast() || ip.IsLoopback() {
			continue
		}
		if ip4 := ip.To4(); ip4 != nil {
			if v4 == nil {
				v4 = ip4
			}
		} else if ip.IsGlobalUnicast() {
			v6 = true
		}
	}
	return
}

// Discover refreshes the list of links from the system interfaces.
func (m *Manager) Discover() {
	if m.noDiscovery {
		return
	}
	ifcs, err := net.Interfaces()
	if err != nil {
		log.Printf("interfacce: %v", err)
		return
	}
	labels := m.labeler()
	seen := map[string]bool{}
	for _, ifc := range ifcs {
		if !usableInterface(ifc) {
			continue
		}
		v4, v6 := interfaceAddrs(ifc)
		if v4 == nil && !v6 {
			continue
		}
		seen[ifc.Name] = true
		m.upsert(ifc.Name, ifc.Index, v4, v6, labels[ifc.Name])
	}
	m.mu.Lock()
	for name, l := range m.links {
		if !seen[name] {
			log.Printf("linea %s (%s) scollegata", l.Label, name)
			m.closeConnsLocked(l)
			delete(m.links, name)
		}
	}
	m.mu.Unlock()
}

func (m *Manager) upsert(name string, index int, v4 net.IP, v6 bool, label string) {
	if label == "" {
		label = name
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.links[name]
	if !ok {
		m.cfg.mu.Lock()
		lc, has := m.cfg.Links[name]
		if !has {
			lc = LinkCfg{Enabled: true, Weight: 5}
			m.cfg.Links[name] = lc
		}
		if !contains(m.cfg.Order, name) {
			m.cfg.Order = append(m.cfg.Order, name)
		}
		m.cfg.mu.Unlock()
		if lc.Weight < 1 {
			lc.Weight = 5
		}
		l = &Link{Name: name, enabled: lc.Enabled, weight: lc.Weight, conns: map[*countingConn]struct{}{}}
		m.links[name] = l
		log.Printf("linea %s (%s) trovata", label, name)
	}
	l.Index, l.IPv4, l.HasV6, l.Label = index, v4, v6, label
}

// AddLink is used by tests to register an interface directly.
func (m *Manager) AddLink(name string, index int, v4 net.IP, healthy bool) *Link {
	m.upsert(name, index, v4, false, name)
	m.mu.Lock()
	l := m.links[name]
	l.healthy = healthy
	m.mu.Unlock()
	return l
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- health

var healthTargets = []string{"1.1.1.1:443", "9.9.9.9:443", "8.8.8.8:443"}

func (m *Manager) checkLink(l *Link) {
	m.mu.RLock()
	idx, name := l.Index, l.Name
	m.mu.RUnlock()
	var ok bool
	var rtt time.Duration
	for i := 0; i < 2 && !ok; i++ {
		t := healthTargets[(int(time.Now().Unix())+i)%len(healthTargets)]
		d := net.Dialer{Timeout: 2500 * time.Millisecond, Control: bindControl(idx, name)}
		start := time.Now()
		c, err := d.Dial("tcp4", t)
		if err == nil {
			rtt = time.Since(start)
			c.Close()
			ok = true
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l.checked = time.Now()
	if ok {
		ms := float64(rtt.Microseconds()) / 1000
		if l.rttMs == 0 {
			l.rttMs = ms
		} else {
			l.rttMs = l.rttMs*0.7 + ms*0.3
		}
		if !l.healthy {
			log.Printf("linea %s OK (%.0f ms)", l.Label, ms)
		}
		l.healthy, l.fails = true, 0
		return
	}
	l.fails++
	if l.fails >= 2 && l.healthy {
		l.healthy = false
		log.Printf("linea %s GIÙ: chiudo %d connessioni, le app riapriranno sull'altra", l.Label, len(l.conns))
		m.closeConnsLocked(l)
	}
	if l.fails >= 2 {
		l.rttMs = 0
	}
}

func (m *Manager) closeConnsLocked(l *Link) {
	for c := range l.conns {
		go c.Close()
	}
}

// Run starts the discovery, health and statistics loops.
func (m *Manager) Run(ctx context.Context) {
	m.Discover()
	m.checkAll()
	disc := time.NewTicker(3 * time.Second)
	rate := time.NewTicker(time.Second)
	defer disc.Stop()
	defer rate.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-disc.C:
			m.Discover()
			m.checkAll()
		case <-rate.C:
			m.updateRates()
		}
	}
}

func (m *Manager) checkAll() {
	if m.noHealth {
		return
	}
	m.mu.RLock()
	ls := make([]*Link, 0, len(m.links))
	for _, l := range m.links {
		ls = append(ls, l)
	}
	m.mu.RUnlock()
	var wg sync.WaitGroup
	for _, l := range ls {
		wg.Add(1)
		go func(l *Link) { defer wg.Done(); m.checkLink(l) }(l)
	}
	wg.Wait()
}

func (m *Manager) updateRates() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, l := range m.links {
		rx, tx := l.rx.Load(), l.tx.Load()
		l.rateRx = l.rateRx*0.5 + float64(rx-l.lastRx)*0.5
		l.rateTx = l.rateTx*0.5 + float64(tx-l.lastTx)*0.5
		l.lastRx, l.lastTx = rx, tx
	}
	now := time.Now()
	for k, s := range m.sticky {
		if now.After(s.expires) {
			delete(m.sticky, k)
		}
	}
}

// ---------------------------------------------------------------- picking

// siteKey groups subdomains of the same site, so a login and its CDN stay on
// the same link when "sticky" is on (many sites drop a session if the IP
// address changes between requests).
func siteKey(host string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if net.ParseIP(host) != nil {
		return host
	}
	parts := strings.Split(host, ".")
	if len(parts) <= 2 {
		return host
	}
	// two-letter second level, e.g. co.uk, com.br
	if len(parts[len(parts)-2]) <= 3 && len(parts[len(parts)-1]) == 2 && len(parts) >= 3 {
		return strings.Join(parts[len(parts)-3:], ".")
	}
	return strings.Join(parts[len(parts)-2:], ".")
}

// Pick returns the links to try for a new connection, best first.
func (m *Manager) Pick(host string) []*Link {
	m.cfg.mu.Lock()
	mode, sticky := m.cfg.Mode, m.cfg.Sticky
	order := append([]string(nil), m.cfg.Order...)
	m.cfg.mu.Unlock()

	m.mu.RLock()
	defer m.mu.RUnlock()
	var good, all []*Link
	for _, l := range m.links {
		if !l.enabled {
			continue
		}
		all = append(all, l)
		if l.healthy {
			good = append(good, l)
		}
	}
	if len(good) == 0 {
		good = all // health may be stale: try anyway
	}
	if len(good) == 0 {
		return nil
	}
	if mode == ModeFailover {
		pos := map[string]int{}
		for i, n := range order {
			pos[n] = i
		}
		sort.SliceStable(good, func(i, j int) bool { return posOf(pos, good[i].Name) < posOf(pos, good[j].Name) })
		return good
	}
	rand.Shuffle(len(good), func(i, j int) { good[i], good[j] = good[j], good[i] })
	score := func(l *Link) float64 { return float64(l.active.Load()+1) / float64(max(l.weight, 1)) }
	sort.SliceStable(good, func(i, j int) bool { return score(good[i]) < score(good[j]) })
	if sticky {
		if s, ok := m.sticky[siteKey(host)]; ok && time.Now().Before(s.expires) {
			for i, l := range good {
				if l.Name == s.link && l.healthy {
					good[0], good[i] = good[i], good[0]
					break
				}
			}
		}
	}
	return good
}

func posOf(pos map[string]int, name string) int {
	if p, ok := pos[name]; ok {
		return p
	}
	return 1 << 20
}

func (m *Manager) noteSticky(host string, l *Link) {
	m.cfg.mu.Lock()
	sticky, mins := m.cfg.Sticky, m.cfg.StickyMinutes
	m.cfg.mu.Unlock()
	if !sticky {
		return
	}
	m.mu.Lock()
	m.sticky[siteKey(host)] = stickyEntry{link: l.Name, expires: time.Now().Add(time.Duration(mins) * time.Minute)}
	m.mu.Unlock()
}

// ---------------------------------------------------------------- settings

func (m *Manager) SetLink(name string, enabled *bool, weight *int) {
	m.mu.Lock()
	l := m.links[name]
	if l != nil {
		if enabled != nil {
			l.enabled = *enabled
			if !l.enabled {
				m.closeConnsLocked(l)
			}
		}
		if weight != nil {
			l.weight = min(max(*weight, 1), 10)
		}
	}
	m.mu.Unlock()
	m.cfg.mu.Lock()
	lc := m.cfg.Links[name]
	if enabled != nil {
		lc.Enabled = *enabled
	}
	if weight != nil {
		lc.Weight = min(max(*weight, 1), 10)
	}
	m.cfg.Links[name] = lc
	m.cfg.mu.Unlock()
}

// LinkStatus is what the panel shows for each link.
type LinkStatus struct {
	Name    string  `json:"name"`
	Label   string  `json:"label"`
	IP      string  `json:"ip"`
	Healthy bool    `json:"healthy"`
	Enabled bool    `json:"enabled"`
	Weight  int     `json:"weight"`
	RTT     float64 `json:"rtt"`
	Active  int64   `json:"active"`
	Rx      uint64  `json:"rx"`
	Tx      uint64  `json:"tx"`
	RateRx  float64 `json:"rateRx"`
	RateTx  float64 `json:"rateTx"`
}

func (m *Manager) Status() []LinkStatus {
	m.cfg.mu.Lock()
	order := append([]string(nil), m.cfg.Order...)
	m.cfg.mu.Unlock()
	pos := map[string]int{}
	for i, n := range order {
		pos[n] = i
	}
	m.mu.RLock()
	out := make([]LinkStatus, 0, len(m.links))
	for _, l := range m.links {
		ip := ""
		if l.IPv4 != nil {
			ip = l.IPv4.String()
		}
		out = append(out, LinkStatus{l.Name, l.Label, ip, l.healthy, l.enabled, l.weight, l.rttMs,
			l.active.Load(), l.rx.Load(), l.tx.Load(), l.rateRx, l.rateTx})
	}
	m.mu.RUnlock()
	sort.SliceStable(out, func(i, j int) bool { return posOf(pos, out[i].Name) < posOf(pos, out[j].Name) })
	return out
}
