package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/RR-T/pr-radar/internal/github"
	"github.com/RR-T/pr-radar/internal/store"
)

type reposMsg struct {
	repos []github.Repo
	err   error
}

// settings is the settings screen: a repo picker and a few general options.
// Every change is saved straight away.
type settings struct {
	section   int // 0 repos, 1 general
	repos     []github.Repo
	loading   bool
	err       error
	watched   map[string]bool
	known     map[string]bool // repos seen on an earlier visit
	folded    map[string]bool
	filter    string
	filtering bool
	cursor    int
	general   int
}

var refreshChoices = []int{5, 10, 15, 30, 60}

func newSettings(m *model) *settings {
	s := &settings{loading: true, watched: map[string]bool{}, known: map[string]bool{}, folded: map[string]bool{}}
	if m.cfg.Watched == nil && m.snap != nil {
		// First visit: start with the repos you've already been asked to review in.
		for _, p := range m.snap.Review {
			s.watched[p.Repo] = true
		}
	}
	for _, r := range m.cfg.Watched {
		s.watched[r] = true
	}
	for _, r := range m.cfg.Known {
		s.known[r] = true
	}
	return s
}

func (s *settings) load() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		r, err := github.FetchRepos(ctx)
		return reposMsg{r, err}
	}
}

func (s *settings) loaded(msg reposMsg) {
	s.loading, s.repos, s.err = false, msg.repos, msg.err
	// Fold every owner except the first, so a long list starts tidy.
	for i, o := range s.owners() {
		if i > 0 {
			s.folded[o] = true
		}
	}
}

func (s *settings) owners() []string {
	var out []string
	seen := map[string]bool{}
	for _, r := range s.repos {
		if !seen[r.Owner] {
			seen[r.Owner] = true
			out = append(out, r.Owner)
		}
	}
	return out
}

// item is one line in the repo list: an owner heading or a repo.
type item struct {
	owner string
	repo  *github.Repo
}

func (s *settings) items() []item {
	var out []item
	f := strings.ToLower(s.filter)
	for _, o := range s.owners() {
		var rs []item
		for i := range s.repos {
			r := &s.repos[i]
			if r.Owner != o || (f != "" && !strings.Contains(strings.ToLower(r.FullName()), f)) {
				continue
			}
			rs = append(rs, item{owner: o, repo: r})
		}
		if f != "" && len(rs) == 0 {
			continue
		}
		out = append(out, item{owner: o})
		if !s.folded[o] || f != "" {
			out = append(out, rs...)
		}
	}
	return out
}

func (s *settings) setOwner(owner string, on bool) {
	for _, r := range s.repos {
		if r.Owner == owner {
			s.watched[r.FullName()] = on
		}
	}
}

func (s *settings) watchedList() []string {
	out := []string{}
	for r, on := range s.watched {
		if on {
			out = append(out, r)
		}
	}
	sort.Strings(out)
	return out
}

// save writes the repo choices. A repo list that never loaded leaves them alone.
func (m *model) saveSettings(leaving bool) {
	s := m.settings
	if s.repos != nil {
		m.cfg.Watched = s.watchedList()
		if leaving {
			m.cfg.Known = nil
			for _, r := range s.repos {
				m.cfg.Known = append(m.cfg.Known, r.FullName())
			}
		}
	}
	_ = store.SaveConfig(m.cfg)
	m.applyFilters()
}

func (m model) settingsKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	s := m.settings
	k := msg.String()

	if s.filtering {
		switch k {
		case "esc":
			s.filtering, s.filter = false, ""
		case "enter", "down", "up":
			s.filtering = false
		case "backspace":
			if r := []rune(s.filter); len(r) > 0 {
				s.filter = string(r[:len(r)-1])
			}
		default:
			if t := msg.Key().Text; t != "" {
				s.filter += t
			}
		}
		s.cursor = 0
		return m, nil
	}

	switch k {
	case "esc", "q":
		if s.filter != "" {
			s.filter = ""
			return m, nil
		}
		m.saveSettings(true)
		m.settings = nil
		return m, nil
	case "tab", "shift+tab":
		s.section = 1 - s.section
		return m, nil
	}

	if s.section == 1 {
		return m.generalKey(k)
	}

	items := s.items()
	if len(items) == 0 {
		if k == "/" {
			s.filtering = true
		}
		return m, nil
	}
	s.cursor = max(0, min(s.cursor, len(items)-1))
	it := items[s.cursor]
	switch k {
	case "up", "k":
		s.cursor = max(0, s.cursor-1)
	case "down", "j":
		s.cursor = min(len(items)-1, s.cursor+1)
	case "g", "home":
		s.cursor = 0
	case "G", "end":
		s.cursor = len(items) - 1
	case "/":
		s.filtering = true
	case "left", "h":
		s.folded[it.owner] = true
		for i, x := range s.items() {
			if x.repo == nil && x.owner == it.owner {
				s.cursor = i
			}
		}
	case "right", "l":
		s.folded[it.owner] = false
	case " ", "space", "enter", "x":
		if it.repo == nil {
			s.folded[it.owner] = !s.folded[it.owner]
		} else {
			n := it.repo.FullName()
			s.watched[n] = !s.watched[n]
			m.saveSettings(false)
		}
	case "a":
		s.setOwner(it.owner, true)
		m.saveSettings(false)
	case "n":
		s.setOwner(it.owner, false)
		m.saveSettings(false)
	}
	return m, nil
}

func (m model) generalKey(k string) (tea.Model, tea.Cmd) {
	s := m.settings
	const last = 5
	switch k {
	case "up", "k":
		s.general = max(0, s.general-1)
	case "down", "j":
		s.general = min(last, s.general+1)
	case " ", "space", "enter", "x", "left", "right", "h", "l":
		n := &m.cfg.Notify
		switch s.general {
		case 0:
			m.cfg.ShowDrafts = !m.cfg.ShowDrafts
		case 1:
			n.Review = !n.Review
		case 2:
			n.Approved = !n.Approved
		case 3:
			n.Changes = !n.Changes
		case 4:
			n.CI = !n.CI
		case 5:
			step := 1
			if k == "left" || k == "h" {
				step = -1
			}
			i := 0
			for j, v := range refreshChoices {
				if v == m.cfg.RefreshMinutes {
					i = j
				}
			}
			m.cfg.RefreshMinutes = refreshChoices[(i+step+len(refreshChoices))%len(refreshChoices)]
		}
		m.saveSettings(false)
	}
	return m, nil
}

func (m model) settingsView() string {
	p, w, s := m.pal, m.width, m.settings
	lines := []string{"", p.header(
		[]cell{p.c("  ›  ", p.faint), p.b("Settings", p.fg)},
		[]cell{p.c("changes save as you go", p.dim)}, w), ""}
	lines = append(lines, p.tabs([]tab{
		{"Repos", fmt.Sprint(len(s.watchedList())), s.section == 0},
		{"General", "", s.section == 1},
	}, w)...)
	lines = append(lines, "")

	var keys []key
	if s.section == 0 {
		lines, keys = m.reposView(lines)
	} else {
		lines, keys = m.generalView(lines)
	}

	for len(lines) < m.height-1 {
		lines = append(lines, "")
	}
	lines = lines[:max(0, m.height-1)]
	return strings.Join(append(lines, p.footer(keys, w)), "\n")
}

func (m model) reposView(lines []string) ([]string, []key) {
	p, w, s, now := m.pal, m.width, m.settings, time.Now()
	keys := []key{{"space", "watch"}, {"a", "all in org"}, {"n", "none in org"}, {"←/→", "fold org"}, {"/", "filter"}, {"tab", "section"}, {"esc", "back"}}

	intro := []cell{{text: "  "}, p.c("Pick the repos whose review requests you want to see. Your own PRs always show, from any repo.", p.dim)}
	switch {
	case s.filtering:
		intro = []cell{{text: "  "}, p.b("/ ", p.accent), p.c(s.filter, p.fg), p.c("█", p.accent)}
		keys = []key{{"type", "to filter"}, {"enter", "done"}, {"esc", "clear"}}
	case s.filter != "":
		intro = []cell{{text: "  "}, p.b("/ ", p.accent), p.c(s.filter, p.fg), p.c("   esc to clear", p.dim)}
	}
	lines = append(lines, render(intro, w, nil), "")

	if s.loading {
		lines = m.centred(lines, [][]cell{{{text: m.spin.View() + "  "}, p.c("Loading your repos", p.fg)}})
		return lines, []key{{"esc", "back"}}
	}
	if s.err != nil {
		lines = m.centred(lines, [][]cell{
			{p.b("✗  ", p.red), p.b("Couldn't load your repos ("+problem(s.err)+")", p.fg)},
			nil,
			{p.c("Press esc and open settings again to retry.", p.dim)},
		})
		return lines, []key{{"esc", "back"}}
	}

	nameW := max(20, min(44, w-50))
	head := "        " + fit("REPO", nameW) + rfit("OPEN PRS", 8) + "    " + fit("LAST ACTIVITY", 16)
	lines = append(lines,
		render([]cell{p.b(head, p.dim)}, w, nil),
		render([]cell{{text: "  "}, p.c(strings.Repeat("─", max(0, w-4)), p.line)}, w, nil))

	items := s.items()
	if len(items) == 0 {
		lines = append(lines, render([]cell{{text: "  "}, p.c("No repos match.", p.dim)}, w, nil))
		return lines, keys
	}
	cur := max(0, min(s.cursor, len(items)-1))
	visible := max(1, m.height-len(lines)-2)
	off := max(0, cur-visible+1)

	counts := map[string][2]int{}
	for _, r := range s.repos {
		c := counts[r.Owner]
		c[1]++
		if s.watched[r.FullName()] {
			c[0]++
		}
		counts[r.Owner] = c
	}

	for i := off; i < min(len(items), off+visible); i++ {
		it := items[i]
		sel := i == cur && !s.filtering
		var bg = p.selBg
		if !sel {
			bg = nil
		}
		var cells []cell
		if it.repo == nil {
			arrow := "▾ "
			if s.folded[it.owner] && s.filter == "" {
				arrow = "▸ "
			}
			c := counts[it.owner]
			cells = []cell{p.b(arrow+it.owner, p.accent), p.c(fmt.Sprintf("   %d of %d watched", c[0], c[1]), p.dim)}
		} else {
			r := it.repo
			on := s.watched[r.FullName()]
			box := p.c("[ ] ", p.dim)
			nameCol := p.dim
			if on {
				box, nameCol = p.b("[x] ", p.green), p.fg
			}
			name := p.c(fit(r.Name, nameW), nameCol)
			if sel {
				name = p.b(fit(r.Name, nameW), p.fg)
			}
			cells = []cell{{text: "  "}, box, name, p.c(rfit(fmt.Sprint(r.OpenPRs), 8), p.dim), p.c("    "+fit(ago(r.PushedAt, now)+" ago", 16), p.dim)}
			if len(s.known) > 0 && !s.known[r.FullName()] {
				cells = append(cells, p.c("● new repo", p.pink))
			}
		}
		lines = append(lines, "  "+render(cells, w-4, bg))
	}
	if len(items) > visible {
		lines = append(lines, render([]cell{{text: "      "}, p.c(fmt.Sprintf("%d-%d of %d  ·  scroll or / to filter", off+1, min(len(items), off+visible), len(items)), p.dim)}, w, nil))
	}
	return lines, keys
}

func (m model) generalView(lines []string) ([]string, []key) {
	p, w, s := m.pal, m.width, m.settings
	box := func(on bool) cell {
		if on {
			return p.b("[x] ", p.green)
		}
		return p.c("[ ] ", p.dim)
	}
	row := func(idx int, cells ...cell) string {
		var bg = p.selBg
		if idx != s.general {
			bg = nil
		}
		return "  " + render(append([]cell{{text: "  "}}, cells...), w-4, bg)
	}
	head := func(t, note string) string {
		c := []cell{{text: "  "}, p.b(t, p.accent)}
		if note != "" {
			c = append(c, p.c("   "+note, p.dim))
		}
		return render(c, w, nil)
	}
	n := m.cfg.Notify
	lines = append(lines,
		head("SHOW", ""),
		row(0, box(m.cfg.ShowDrafts), p.c("Draft PRs in My PRs", p.fg)),
		"",
		head("NOTIFY ME WHEN", "shown by do-things"),
		row(1, box(n.Review), p.c("Someone asks me to review, or asks again", p.fg)),
		row(2, box(n.Approved), p.c("One of my PRs is approved", p.fg)),
		row(3, box(n.Changes), p.c("Changes are requested on one of my PRs", p.fg)),
		row(4, box(n.CI), p.c("CI starts failing on one of my PRs", p.fg)),
		"",
		head("REFRESH", ""),
		row(5, p.c(fit("While this screen is open", 44), p.fg), p.b(fmt.Sprintf("‹ every %dm ›", m.cfg.Refresh()/time.Minute), p.accent)),
		render([]cell{{text: "      "}, p.c("In the background, do-things runs a check on its own timer.", p.dim)}, w, nil),
	)
	return lines, []key{{"space", "toggle"}, {"←/→", "change"}, {"↑/↓", "move"}, {"tab", "section"}, {"esc", "back"}}
}
