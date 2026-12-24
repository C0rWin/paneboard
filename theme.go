package main

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// palette holds every color the dashboard draws with; [theme.colors] overrides it by role.
type palette map[string]lipgloss.Color

var palettes = map[string]palette{
	"dark": {
		"stuck": "#ff5555", "need": "#ffb86c", "blocked": "#ff79c6", "turn": "#8be9fd",
		"working": "#50fa7b", "done": "#bd93f9", "idle": "#6272a4", "unknown": "#f1fa8c",
		"accent": "#bd93f9", "dim": "#6272a4", "fg": "#f8f8f2", "selection": "#44475a", "badge-text": "#282a36",
	},
	"light": {
		"stuck": "#c62828", "need": "#b85c00", "blocked": "#a3218a", "turn": "#00739e",
		"working": "#2e7d32", "done": "#6a3fb5", "idle": "#6e7781", "unknown": "#8a6d00",
		"accent": "#6a3fb5", "dim": "#6e7781", "fg": "#1f2328", "selection": "#d8dee6", "badge-text": "#ffffff",
	},
}

// Colors and styles derived from the active palette; applyTheme sets them.
var (
	statusColor  map[Status]lipgloss.Color
	cDark        lipgloss.Color // text on colored badges
	cSel         lipgloss.Color
	cFg          lipgloss.Color
	cAccent      lipgloss.Color
	dimStyle     lipgloss.Style
	hitStyle     lipgloss.Style
	sectionStyle lipgloss.Style
	keyStyle     lipgloss.Style
	titleStyle   lipgloss.Style
)

// darkTheme is the resolved palette, passed on to tools the dashboard starts.
var darkTheme bool

func init() { applyTheme("dark", nil) }

// applyTheme picks dark or light ("auto" asks the terminal for its background) and applies
// overrides; unknown roles are ignored.
func applyTheme(name string, overrides map[string]string) {
	switch strings.ToLower(name) {
	case "light":
	case "dark":
	default:
		name = "dark"
		if !lipgloss.HasDarkBackground() {
			name = "light"
		}
	}
	darkTheme = strings.ToLower(name) == "dark"
	p := palette{}
	for k, v := range palettes[strings.ToLower(name)] {
		p[k] = v
	}
	for k, v := range overrides {
		if _, ok := p[k]; ok && v != "" {
			p[k] = lipgloss.Color(v)
		}
	}
	statusColor = map[Status]lipgloss.Color{
		StStuck: p["stuck"], StNeed: p["need"], StBlocked: p["blocked"], StTurn: p["turn"],
		StWorking: p["working"], StDone: p["done"], StIdle: p["idle"], StShell: p["idle"], StUnknown: p["unknown"],
	}
	cDark, cSel, cFg, cAccent = p["badge-text"], p["selection"], p["fg"], p["accent"]
	dimStyle = lipgloss.NewStyle().Foreground(p["dim"])
	hitStyle = lipgloss.NewStyle().Reverse(true)
	sectionStyle = lipgloss.NewStyle().Bold(true).Foreground(cAccent)
	keyStyle = lipgloss.NewStyle().Background(cSel).Foreground(cFg).Bold(true)
	titleStyle = lipgloss.NewStyle().Bold(true).Foreground(cFg)
}
