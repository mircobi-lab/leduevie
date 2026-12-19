// LeDueVie (MBStudio91): uses two internet connections at once, such as Wi-Fi
// and 4G, through a local proxy that sends each new connection out of the
// best link and moves new connections to the other link when one drops.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

var version = "dev"

//go:embed web
var webFS embed.FS

type App struct {
	m        *Manager
	cfg      *Config
	mu       sync.Mutex
	sysProxy bool
	sysErr   string
	quit     chan struct{}
	qonce    sync.Once
}

func main() {
	platformInit()
	noBrowser := flag.Bool("no-browser", false, "non aprire il pannello nel browser")
	sysProxy := flag.Bool("sysproxy", false, "attiva subito il proxy di sistema")
	cfgPath := flag.String("config", filepath.Join(configDir(), "config.json"), "file di configurazione")
	showVer := flag.Bool("version", false, "mostra la versione")
	// Finder on old macOS passes -psn_…: drop it before parsing.
	var args []string
	for _, x := range os.Args[1:] {
		if len(x) < 5 || x[:5] != "-psn_" {
			args = append(args, x)
		}
	}
	_ = flag.CommandLine.Parse(args)
	if *showVer {
		fmt.Println("LeDueVie", version)
		return
	}
	cfg := loadConfig(*cfgPath)
	uiURL := "http://" + cfg.UIAddr + "/"

	uiLn, err := net.Listen("tcp", cfg.UIAddr)
	if err != nil {
		// already running: just show the panel
		log.Printf("LeDueVie è già in funzione (%v): apro il pannello", err)
		if !*noBrowser {
			openBrowser(uiURL)
		}
		return
	}
	socksLn, err := net.Listen("tcp", cfg.SocksAddr)
	if err != nil {
		log.Fatalf("porta SOCKS %s occupata: %v", cfg.SocksAddr, err)
	}
	httpLn, err := net.Listen("tcp", cfg.HTTPAddr)
	if err != nil {
		log.Fatalf("porta HTTP %s occupata: %v", cfg.HTTPAddr, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	app := &App{m: NewManager(cfg), cfg: cfg, quit: make(chan struct{})}
	go app.m.Run(ctx)
	go app.m.ServeSOCKS(socksLn)
	go (&http.Server{Handler: httpProxy{app.m}, ReadHeaderTimeout: 20 * time.Second}).Serve(httpLn)
	go (&http.Server{Handler: app.routes(), ReadHeaderTimeout: 10 * time.Second}).Serve(uiLn)

	log.Printf("LeDueVie %s: SOCKS5 %s, HTTP %s, pannello %s", version, cfg.SocksAddr, cfg.HTTPAddr, uiURL)
	if *sysProxy {
		app.setSys(true)
	}
	if !*noBrowser {
		time.AfterFunc(400*time.Millisecond, func() { openBrowser(uiURL) })
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	select {
	case <-sig:
	case <-app.quit:
	}
	log.Printf("spegnimento")
	app.mu.Lock()
	on := app.sysProxy
	app.mu.Unlock()
	if on {
		if err := setSystemProxy(false, cfg.HTTPAddr, cfg.SocksAddr); err != nil {
			log.Printf("proxy di sistema: %v", err)
		}
	}
	_ = cfg.Save()
	cancel()
	socksLn.Close()
	httpLn.Close()
}

func (a *App) setSys(on bool) {
	err := setSystemProxy(on, a.cfg.HTTPAddr, a.cfg.SocksAddr)
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil {
		a.sysErr = err.Error()
		log.Printf("proxy di sistema: %v", err)
		if on {
			return
		}
	} else {
		a.sysErr = ""
	}
	a.sysProxy = on
}

// ---------------------------------------------------------------- panel API

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFS, "web")
	mux.Handle("/", http.FileServer(http.FS(sub)))
	mux.HandleFunc("/api/status", a.status)
	mux.HandleFunc("/api/set", a.set)
	mux.HandleFunc("/api/sysproxy", a.sysproxy)
	mux.HandleFunc("/api/quit", a.quitH)
	return localOnly(mux)
}

// localOnly blocks DNS-rebinding pages and cross-site POSTs: the Host must be
// the loopback address and changes need our own header (forces a preflight).
func localOnly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.Host)
		if host == "" {
			host = r.Host
		}
		if host != "127.0.0.1" && host != "localhost" && host != "::1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Header.Get("X-LeDueVie") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		h.ServeHTTP(w, r)
	})
}

func (a *App) status(w http.ResponseWriter, _ *http.Request) {
	a.cfg.mu.Lock()
	st := map[string]any{
		"version": version, "mode": a.cfg.Mode, "sticky": a.cfg.Sticky,
		"socks": a.cfg.SocksAddr, "http": a.cfg.HTTPAddr,
	}
	a.cfg.mu.Unlock()
	a.mu.Lock()
	st["sysproxy"], st["sysErr"] = a.sysProxy, a.sysErr
	a.mu.Unlock()
	st["links"] = a.m.Status()
	writeJSON(w, st)
}

type setReq struct {
	Mode   *string `json:"mode"`
	Sticky *bool   `json:"sticky"`
	Link   *struct {
		Name    string `json:"name"`
		Enabled *bool  `json:"enabled"`
		Weight  *int   `json:"weight"`
		Up      bool   `json:"up"` // move up in the failover priority
	} `json:"link"`
}

func (a *App) set(w http.ResponseWriter, r *http.Request) {
	var q setReq
	if r.Method != http.MethodPost || json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	a.cfg.mu.Lock()
	if q.Mode != nil && (*q.Mode == ModeBalance || *q.Mode == ModeFailover) {
		a.cfg.Mode = *q.Mode
	}
	if q.Sticky != nil {
		a.cfg.Sticky = *q.Sticky
	}
	if q.Link != nil && q.Link.Up {
		o := a.cfg.Order
		for i := 1; i < len(o); i++ {
			if o[i] == q.Link.Name {
				o[i-1], o[i] = o[i], o[i-1]
				break
			}
		}
	}
	a.cfg.mu.Unlock()
	if q.Link != nil {
		a.m.SetLink(q.Link.Name, q.Link.Enabled, q.Link.Weight)
	}
	_ = a.cfg.Save()
	a.status(w, r)
}

func (a *App) sysproxy(w http.ResponseWriter, r *http.Request) {
	var q struct {
		On bool `json:"on"`
	}
	if r.Method != http.MethodPost || json.NewDecoder(http.MaxBytesReader(w, r.Body, 256)).Decode(&q) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	a.setSys(q.On)
	a.status(w, r)
}

func (a *App) quitH(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
	a.qonce.Do(func() { time.AfterFunc(200*time.Millisecond, func() { close(a.quit) }) })
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
