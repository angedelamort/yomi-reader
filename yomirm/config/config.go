// Package config loads yomi-rm settings from a JSON file on the tablet.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Config is stored at ~/.config/yomi-rm/config.json on the device.
// server_url can be set from the in-app Settings screen.
type Config struct {
	ServerURL string `json:"server_url"`
	ProxyURL  string `json:"proxy_url"`
	Username  string `json:"username"`
	Password  string `json:"password"`
	// FullRefreshEvery requests a GC16 FULL waveform every N page turns.
	FullRefreshEvery int `json:"full_refresh_every"`
	// InvertButtons swaps left/right physical buttons (manga RTL feel).
	InvertButtons bool `json:"invert_buttons"`
	// FitWholePage displays every complete source image, including spreads.
	FitWholePage bool `json:"fit_whole_page"`
	// AutoRotateSpreads displays landscape source pages in landscape orientation.
	AutoRotateSpreads bool `json:"auto_rotate_spreads"`
	// Contrast adjusts the grayscale midtones of reading pages locally.
	Contrast int `json:"contrast"`
}

const (
	ContrastMin = -2
	ContrastMax = 2
)

// Default returns a blank config suitable for first-run Settings.
func Default() *Config {
	return &Config{FullRefreshEvery: 6}
}

// DefaultPath returns the usual config path for the current user.
func DefaultPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "/home/root"
	}
	return filepath.Join(home, ".config", "yomi-rm", "config.json")
}

// Load reads JSON config from path (or DefaultPath when path is empty).
// Empty server_url is allowed so the UI can open Settings on first run.
func Load(path string) (*Config, error) {
	if path == "" {
		path = DefaultPath()
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	c.applyDefaults()
	return &c, nil
}

// LoadOrCreate loads path, or writes and returns Default() when missing.
func LoadOrCreate(path string) (*Config, string, error) {
	if path == "" {
		path = DefaultPath()
	}
	c, err := Load(path)
	if err == nil {
		return c, path, nil
	}
	if !os.IsNotExist(err) {
		return nil, path, err
	}
	c = Default()
	if err := Save(path, c); err != nil {
		return nil, path, err
	}
	return c, path, nil
}

// Save writes cfg as indented JSON, creating parent directories as needed.
func Save(path string, cfg *Config) error {
	if path == "" {
		path = DefaultPath()
	}
	if cfg == nil {
		return fmt.Errorf("nil config")
	}
	cfg.applyDefaults()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return os.WriteFile(path, b, 0o644)
}

func (c *Config) applyDefaults() {
	if c.FullRefreshEvery <= 0 {
		c.FullRefreshEvery = 6
	}
	c.Contrast = max(ContrastMin, min(ContrastMax, c.Contrast))
}

// CacheDir returns the on-device screen cache directory.
func CacheDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "/home/root"
	}
	return filepath.Join(home, ".cache", "yomi-rm")
}
