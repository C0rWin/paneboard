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
		Hung  duration `toml:"hung"`  // a tool's processes using no CPU this long; 0 turns it off
	} `toml:"stuck"`
	Notify struct {
		On []string `toml:"on"` // stuck, needs-you, your-turn, done
	} `toml:"notify"`
	Agents struct {
		Disabled []string `toml:"disabled"`
	} `toml:"agents"`
	Git struct {
		PR        bool     `toml:"pr"`         // ask gh for the branch's pull request and checks
		PRRefresh duration `toml:"pr_refresh"` // per branch; gh calls count against the API quota
		Unpushed  string   `toml:"unpushed"`   // finished with unpushed work: "mark", "needs-you" or "off"
	} `toml:"git"`
	Push struct {
		On            []string `toml:"on"`             // same events as [notify]
		Ntfy          string   `toml:"ntfy"`           // topic URL, e.g. https://ntfy.sh/my-agents
		TelegramToken string   `toml:"telegram_token"` // bot token from @BotFather
		TelegramChat  string   `toml:"telegram_chat"`  // chat id to send to
	} `toml:"push"`
	Theme struct {
		Name   string            `toml:"name"`   // auto, dark or light
		Colors map[string]string `toml:"colors"` // overrides by role, e.g. stuck = "#ff0000"
	} `toml:"theme"`
	Tools struct {
		Disabled []string `toml:"disabled"` // optional programs never to run, e.g. ["gh"]
	} `toml:"tools"`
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
	c.Stuck.Hung.Duration = 10 * time.Minute
	c.Notify.On = []string{"stuck"}
	c.Git.PR = true
	c.Git.PRRefresh.Duration = 2 * time.Minute
	c.Git.Unpushed = "mark"
	c.Push.On = []string{"stuck", "needs-you"}
	c.Theme.Name = "auto"
	return c
}

// loadConfig overlays the config file on the defaults; a missing file is not an error.
func loadConfig() error {
	c := defaultConfig()
	_, err := toml.DecodeFile(configPath(), &c)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("%s: %w", configPath(), err)
	}
	if err := checkTools(c.Tools.Disabled); err != nil {
		return fmt.Errorf("%s: %w", configPath(), err)
	}
	cfg = c
	return nil
}

func (c *Config) notifies(event string) bool { return slices.Contains(c.Notify.On, event) }

func (c *Config) agentEnabled(name string) bool { return !slices.Contains(c.Agents.Disabled, name) }
