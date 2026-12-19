package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sync"
)

// LinkCfg holds the settings the user chose for one network interface.
type LinkCfg struct {
	Enabled bool `json:"enabled"`
	Weight  int  `json:"weight"`
}

// Config is saved as JSON in the user's config folder.
type Config struct {
	Mode          string             `json:"mode"` // "bilancia" or "riserva"
	Sticky        bool               `json:"sticky"`
	StickyMinutes int                `json:"stickyMinutes"`
	Order         []string           `json:"order"` // priority for "riserva"
	Links         map[string]LinkCfg `json:"links"`
	DNS           []string           `json:"dns"`
	SocksAddr     string             `json:"socksAddr"`
	HTTPAddr      string             `json:"httpAddr"`
	UIAddr        string             `json:"uiAddr"`

	mu   sync.Mutex `json:"-"`
	path string     `json:"-"`
}

const (
	ModeBalance  = "bilancia"
	ModeFailover = "riserva"
)

func defaultConfig() *Config {
	return &Config{
		Mode:          ModeBalance,
		Sticky:        true,
		StickyMinutes: 10,
		Links:         map[string]LinkCfg{},
		DNS:           []string{"1.1.1.1:53", "9.9.9.9:53", "8.8.8.8:53"},
		SocksAddr:     "127.0.0.1:1080",
		HTTPAddr:      "127.0.0.1:8118",
		UIAddr:        "127.0.0.1:9191",
	}
}

func configDir() string {
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "MBStudio91", "LeDueVie")
	}
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "leduevie")
	}
	return filepath.Join(home, ".config", "leduevie")
}

func loadConfig(path string) *Config {
	c := defaultConfig()
	c.path = path
	b, err := os.ReadFile(path)
	if err == nil {
		_ = json.Unmarshal(b, c)
	}
	if c.Links == nil {
		c.Links = map[string]LinkCfg{}
	}
	if c.Mode != ModeFailover {
		c.Mode = ModeBalance
	}
	if c.StickyMinutes <= 0 {
		c.StickyMinutes = 10
	}
	if len(c.DNS) == 0 {
		c.DNS = defaultConfig().DNS
	}
	return c
}

func (c *Config) Save() error {
	if c.path == "" {
		return nil
	}
	c.mu.Lock()
	b, err := json.MarshalIndent(c, "", "  ")
	c.mu.Unlock()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o755); err != nil {
		return err
	}
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, c.path)
}
