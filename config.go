package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/BurntSushi/toml"
)

// Config is ~/.config/paneboard/config.toml; every field is optional.
type Config struct {
	Stuck struct {
		Quiet duration `toml:"quiet"` // working, no tool running, nothing logged
		Tool  duration `toml:"tool"`  // a tool call without a result
		Wait  duration `toml:"wait"`  // waiting on subagents or background jobs
		Idle  duration `toml:"idle"`  // waiting on you this long counts as idle
	} `toml:"stuck"`
	Notify struct {
		On []string `toml:"on"` // stuck, needs-you, your-turn, done
	} `toml:"notify"`
	Agents struct {
		Disabled []string `toml:"disabled"`
	} `toml:"agents"`
}

type duration struct{ time.Duration }

func (d *duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	d.Duration = v
	return err
}

func configPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		dir = filepath.Join(os.Getenv("HOME"), ".config")
	}
	return filepath.Join(dir, "paneboard", "config.toml")
}

var cfg = defaultConfig()

func defaultConfig() Config {
	var c Config
	c.Stuck.Quiet.Duration = 10 * time.Minute
	c.Stuck.Tool.Duration = 30 * time.Minute
	c.Stuck.Wait.Duration = 45 * time.Minute
	c.Stuck.Idle.Duration = time.Hour
	c.Notify.On = []string{"stuck"}
	return c
}

// loadConfig overlays the config file on the defaults; a missing file is not an error.
func loadConfig() error {
	c := defaultConfig()
	_, err := toml.DecodeFile(configPath(), &c)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("%s: %w", configPath(), err)
	}
	cfg = c
	return nil
}

func (c *Config) notifies(event string) bool { return slices.Contains(c.Notify.On, event) }

func (c *Config) agentEnabled(name string) bool { return !slices.Contains(c.Agents.Disabled, name) }
