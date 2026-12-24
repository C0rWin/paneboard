package main

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

type hit struct {
	pane Pane
	line int
	text string
}

type searchMsg struct {
	query string
	hits  []hit
	texts map[string][]string
}

func (m *model) updateResults(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q":
		m.mode = modeList
		m.reload()
		return m, m.previewCmd()
	case "up", "k":
		m.hcur = max(m.hcur-1, 0)
	case "down", "j":
		m.hcur = min(m.hcur+1, max(len(m.hits)-1, 0))
	case "pgup":
		m.hcur = max(m.hcur-(m.h-3), 0)
	case "pgdown":
		m.hcur = min(m.hcur+(m.h-3), max(len(m.hits)-1, 0))
	case "enter":
		if m.hcur < len(m.hits) {
			return m, m.open(m.hits[m.hcur].pane.ID, strings.TrimSpace(m.hits[m.hcur].text))
		}
	case "f", "/":
		return m, m.startInput(modeSearchInput, m.query)
	}
	return m, nil
}

// searchPanes greps every pane's scrollback; newest matches first within each pane.
func searchPanes(be backend, query string, panes []Pane) tea.Cmd {
	panes = append([]Pane(nil), panes...)
	return func() tea.Msg {
		q := strings.ToLower(query)
		texts := make([][]string, len(panes))
		done := make(chan struct{})
		sem := make(chan struct{}, 8)
		for i := range panes {
			go func() {
				sem <- struct{}{}
				defer func() { <-sem; done <- struct{}{} }()
				texts[i] = be.screen(panes[i].ID, 5000, false)
			}()
		}
		for range panes {
			<-done
		}
		res := searchMsg{query: query, texts: map[string][]string{}}
		for i, lines := range texts {
			var mine []hit
			seen := map[string]int{}
			// TUI redraws repeat lines in scrollback; keep the newest copy of each.
			for n, l := range lines {
				if !strings.Contains(strings.ToLower(l), q) {
					continue
				}
				t := strings.TrimSpace(l)
				if k, ok := seen[t]; ok {
					mine[k].line = n
					continue
				}
				seen[t] = len(mine)
				mine = append(mine, hit{pane: panes[i], line: n, text: l})
			}
			if len(mine) == 0 {
				continue
			}
			res.texts[panes[i].ID] = lines
			for k := len(mine) - 1; k >= 0 && len(res.hits) < 2000; k-- {
				res.hits = append(res.hits, mine[k])
			}
		}
		return res
	}
}
