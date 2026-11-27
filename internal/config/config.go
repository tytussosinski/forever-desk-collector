package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sync"
)

// Config stores local user settings (kept strictly outside WoW addon directory).
type Config struct {
	ClientID              string  `json:"client_id"`
	ClientSecret          string  `json:"client_secret"`
	Region                string  `json:"region"`                   // "eu" | "us"
	RulesetID             int     `json:"ruleset_id"`               // 1 = PvP, 2 = Normal, 3 = RP, 15 = RPPVP
	Faction               string  `json:"faction"`                  // "Horde" | "Alliance"
	HouseID               int     `json:"house_id"`                 // auto-detected active Horde PvP house ID
	AllianceHouseID       int     `json:"alliance_house_id"`        // optional for cross-faction radar
	NeutralHouseID        int     `json:"neutral_house_id"`         // optional Blackwater house ID
	EnableCrossFaction    bool    `json:"enable_cross_faction"`     // off by default
	WowForeverDir         string  `json:"wow_forever_dir"`          // e.g. C:\Program Files (x86)\World of Warcraft\_forever_
	AccountName           string  `json:"account_name"`             // auto-detected under WTF/Account/<account>
	ListenAddr            string  `json:"listen_addr"`              // default 127.0.0.1:8787
	DefaultBudgetGold     float64 `json:"default_budget_gold"`      // default 200
	DefaultMode           string  `json:"default_mode"`             // "passive_15m" | "active_session"
	MinROIPct             float64 `json:"min_roi_pct"`              // default 15% net ROI
	MaxCancelsPerHour     int     `json:"max_cancels_per_hour"`     // Anti-Economy-Hold guard (default 20)
	PollIntervalMinutes   int     `json:"poll_interval_minutes"`    // default 15 (uses If-Modified-Since, only downloads when new hourly dump lands)
	MinActiveMinutes      int     `json:"active_session_minutes"`   // default 60
	PassiveSessionMinutes int     `json:"passive_session_minutes"`  // default 15
	RiskMaxItemPctPassive float64 `json:"risk_max_item_pct_passive"` // default 15
	RiskMaxItemPctActive  float64 `json:"risk_max_item_pct_active"`  // default 20
	BootstrapDone         bool    `json:"bootstrap_done"`
	RemoteSyncURL         string  `json:"remote_sync_url"`           // optional 24/7 GitHub Release sync_bundle.json.gz URL
	RemoteSyncToken       string  `json:"remote_sync_token"`         // optional Bearer token if private repo
}

func DefaultConfig() *Config {
	wowDir := `C:\Program Files (x86)\World of Warcraft\_forever_`
	if runtime.GOOS != "windows" {
		wslPath := "/mnt/c/Program Files (x86)/World of Warcraft/_forever_"
		if st, err := os.Stat(wslPath); err == nil && st.IsDir() {
			wowDir = wslPath
		}
	}
	return &Config{
		Region:                "eu",
		RulesetID:             1,
		Faction:               "Horde",
		WowForeverDir:         wowDir,
		ListenAddr:            "127.0.0.1:8787",
		DefaultBudgetGold:     100,
		DefaultMode:           "passive_15m",
		MinROIPct:             15,
		MaxCancelsPerHour:     20,
		PollIntervalMinutes:   15,
		MinActiveMinutes:      60,
		PassiveSessionMinutes: 15,
		RiskMaxItemPctPassive: 15,
		RiskMaxItemPctActive:  20,
	}
}

type Manager struct {
	mu   sync.RWMutex
	path string
	cfg  *Config
}

func LoadManager(path string) (*Manager, error) {
	cfg := DefaultConfig()
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, cfg)
	}
	if cfg.Region == "" {
		cfg.Region = "eu"
	}
	if cfg.RulesetID == 0 {
		cfg.RulesetID = 1
	}
	if cfg.Faction == "" {
		cfg.Faction = "Horde"
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = "127.0.0.1:8787"
	}
	if cfg.MaxCancelsPerHour <= 0 {
		cfg.MaxCancelsPerHour = 20
	}
	if cfg.PollIntervalMinutes <= 0 {
		cfg.PollIntervalMinutes = 15
	}
	if cfg.DefaultMode == "" {
		cfg.DefaultMode = "passive_15m"
	}
	if cfg.DefaultBudgetGold <= 0 {
		cfg.DefaultBudgetGold = 100
	}
	if cfg.MinROIPct <= 0 {
		cfg.MinROIPct = 15
	}
	if cfg.PassiveSessionMinutes <= 0 {
		cfg.PassiveSessionMinutes = 15
	}
	if cfg.MinActiveMinutes <= 0 {
		cfg.MinActiveMinutes = 60
	}
	if cfg.RiskMaxItemPctPassive <= 0 {
		cfg.RiskMaxItemPctPassive = 15
	}
	if cfg.RiskMaxItemPctActive <= 0 {
		cfg.RiskMaxItemPctActive = 20
	}
	if cfg.AccountName == "" {
		cfg.AccountName = detectAccountDir(cfg.WowForeverDir)
	}
	m := &Manager{path: path, cfg: cfg}
	_ = m.Save()
	return m, nil
}

func detectAccountDir(wowDir string) string {
	if wowDir == "" {
		return ""
	}
	acctRoot := filepath.Join(wowDir, "WTF", "Account")
	entries, err := os.ReadDir(acctRoot)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.IsDir() && e.Name() != "SavedVariables" {
			return e.Name()
		}
	}
	return ""
}

func (m *Manager) Get() Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return *m.cfg
}

func (m *Manager) Update(fn func(*Config)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	fn(m.cfg)
	if m.cfg.AccountName == "" {
		m.cfg.AccountName = detectAccountDir(m.cfg.WowForeverDir)
	}
	return m.saveLocked()
}

func (m *Manager) Save() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saveLocked()
}

func (m *Manager) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(m.path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m.cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(m.path, b, 0o600)
}

func (c Config) SavedVariablesDir() string {
	if c.WowForeverDir == "" || c.AccountName == "" {
		return ""
	}
	return filepath.Join(c.WowForeverDir, "WTF", "Account", c.AccountName, "SavedVariables")
}

func (c Config) AddonDir() string {
	if c.WowForeverDir == "" {
		return ""
	}
	return filepath.Join(c.WowForeverDir, "Interface", "AddOns", "ForeverDesk")
}

func (c Config) AuctionatorSVPath() string {
	sv := c.SavedVariablesDir()
	if sv == "" {
		return ""
	}
	return filepath.Join(sv, "Auctionator.lua")
}

func (c Config) CraftShuffleSVPath() string {
	sv := c.SavedVariablesDir()
	if sv == "" {
		return ""
	}
	return filepath.Join(sv, "CraftShuffle.lua")
}

func (c Config) ForeverDeskSVPath() string {
	sv := c.SavedVariablesDir()
	if sv == "" {
		return ""
	}
	return filepath.Join(sv, "ForeverDesk.lua")
}
