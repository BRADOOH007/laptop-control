package main

// Config lives in %LOCALAPPDATA%\LaptopControl\config.json. The Telegram
// token is the only secret; chat authorization is an explicit allow-list.

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type WatchItem struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type Config struct {
	TelegramToken string      `json:"telegram_token"`
	AllowedChats  []int64     `json:"allowed_chat_ids"`
	Watch         []WatchItem `json:"watch"`
	BotEnabled    bool        `json:"bot_enabled"`

	// Phase-2 settings.
	Pin       string              `json:"pin,omitempty"`        // required for destructive commands when set
	InboxDir  string              `json:"inbox_dir,omitempty"`  // where /put files land
	Groups    map[string][]string `json:"groups,omitempty"`     // named exe groups
	AutoStart bool                `json:"auto_start,omitempty"` // run --bot at login

	// Console window size remembered across launches.
	ConsoleCols int `json:"console_cols,omitempty"`
	ConsoleRows int `json:"console_rows,omitempty"`
}

func (c *Config) inboxDir() string {
	if c.InboxDir != "" {
		return c.InboxDir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Downloads", "laptopctl_inbox")
}

func configPath() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "LaptopControl", "config.json")
}

func loadConfig() *Config {
	cfg := &Config{BotEnabled: true}
	if raw, err := os.ReadFile(configPath()); err == nil {
		_ = json.Unmarshal(raw, cfg)
	}
	return cfg
}

func (c *Config) save() error {
	path := configPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

func (c *Config) allowed(chatID int64) bool {
	for _, id := range c.AllowedChats {
		if id == chatID {
			return true
		}
	}
	return false
}

func (c *Config) allow(chatID int64) {
	if c.allowed(chatID) {
		return
	}
	c.AllowedChats = append(c.AllowedChats, chatID)
	_ = c.save()
}
