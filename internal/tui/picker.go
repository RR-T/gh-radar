package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/RR-T/gh-pr-radar/internal/github"
	"github.com/RR-T/gh-pr-radar/internal/radar"
	"github.com/charmbracelet/x/ansi"
)

// picker is the box for asking people to review one of my PRs.
type picker struct {
	pr      radar.PR
	people  []github.Person  // everyone in the repo, nil while loading
	info    *github.PRReview // the PR's ID and suggestions, nil while loading
	err     error            // loading or sending failed
	filter  string
	cursor  int
	picked  map[string]bool
	sending bool
}

type (
	peopleMsg struct {
		repo   string
		people []github.Person
		err    error
	}
	prReviewMsg struct {
		key  string
		info github.PRReview
		err  error
	}
	requestedMsg struct {
		pr     radar.PR
		logins []string
		err    error
	}
)

// openPicker shows the box. The repo's people are kept while the app is open,
// so only the PR's own details load the second time.
func (m *model) openPicker(pr radar.PR) tea.Cmd {
	m.picker = &picker{pr: pr, picked: map[string]bool{}, people: m.people[pr.Repo]}
	cmds := []tea.Cmd{m.spin.Tick, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		info, err := src.fetchPRReview(ctx, pr.Repo, pr.Number)
		return prReviewMsg{pr.Key(), info, err}
	}}
	if m.picker.people == nil {
		cmds = append(cmds, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			p, err := src.fetchPeople(ctx, pr.Repo)
			return peopleMsg{pr.Repo, p, err}
		})
	}
	return tea.Batch(cmds...)
}

func (pk *picker) loading() bool { return pk.err == nil && (pk.people == nil || pk.info == nil) }

func (pk *picker) suggested() map[string]bool {
	out := map[string]bool{}
	if pk.info != nil {
		for _, p := range pk.info.Suggested {
			out[p.Login] = true
		}
	}
	return out
}

func (pk *picker) requested() map[string]bool {
	out := map[string]bool{}
	if pk.info != nil {
		for _, p := range pk.info.Requested {
			out[p.Login] = true
		}
	}
	return out
}

// shown is the people matching the filter: those already asked first, then
// GitHub's suggestions, then everyone else by name.
func (pk *picker) shown() []github.Person {
	if pk.people == nil {
		return nil
	}
	skip := map[string]bool{}
	var all []github.Person
	if pk.info != nil {
		for _, l := range pk.info.Skip {
			skip[l] = true
		}
		all = append(all, pk.info.Requested...)
		all = append(all, pk.info.Suggested...)
	}
	rest := append([]github.Person(nil), pk.people...)
	sort.SliceStable(rest, func(i, j int) bool { return strings.ToLower(rest[i].Login) < strings.ToLower(rest[j].Login) })
	all = append(all, rest...)

	f := strings.ToLower(strings.TrimPrefix(pk.filter, "@"))
	var out []github.Person
	for _, p := range all {
		if skip[p.Login] {
			continue
		}
		skip[p.Login] = true
		if f == "" || strings.Contains(strings.ToLower(p.Login), f) || strings.Contains(strings.ToLower(p.Name), f) {
			out = append(out, p)
		}
	}
	return out
}

func (pk *picker) chosen() (ids, logins []string) {
	for _, p := range pk.shownAll() {
		if pk.picked[p.Login] {
			ids, logins = append(ids, p.ID), append(logins, p.Login)
		}
	}
	return ids, logins
}

// shownAll is everyone who can be picked, ignoring the filter.
func (pk *picker) shownAll() []github.Person {
	f := pk.filter
	pk.filter = ""
	defer func() { pk.filter = f }()
	return pk.shown()
}

func (m model) pickerKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	pk := m.picker
	if pk.sending {
		return m, nil
	}
	shown := pk.shown()
	switch k := msg.String(); k {
	case "esc":
		m.picker = nil
	case "up", "ctrl+p":
		pk.cursor = max(0, pk.cursor-1)
	case "down", "ctrl+n":
		pk.cursor = min(len(shown)-1, pk.cursor+1)
	case "space", " ":
		if len(shown) > 0 {
			l := shown[pk.cursor].Login
			pk.picked[l] = !pk.picked[l]
		}
	case "enter":
		ids, logins := pk.chosen()
		if len(ids) == 0 && len(shown) > 0 {
			// Enter with nobody ticked asks the person under the cursor.
			p := shown[pk.cursor]
			pk.picked[p.Login] = true
			ids, logins = []string{p.ID}, []string{p.Login}
		}
		if len(ids) == 0 || pk.info == nil {
			return m, nil
		}
		pk.sending, pk.err = true, nil
		pr, info := pk.pr, *pk.info
		send := func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			return requestedMsg{pr, logins, src.requestReviews(ctx, info, ids)}
		}
		return m, tea.Batch(send, m.spin.Tick)
	case "backspace":
		if r := []rune(pk.filter); len(r) > 0 {
			pk.filter = string(r[:len(r)-1])
			pk.cursor = 0
		}
	default:
		if t := msg.Key().Text; t != "" && pk.people != nil {
			pk.filter += t
			pk.cursor = 0
		}
	}
	return m, nil
}

func (m *model) gotPeople(msg peopleMsg) {
	if msg.err == nil {
		if m.people == nil {
			m.people = map[string][]github.Person{}
		}
		m.people[msg.repo] = msg.people
	}
	if pk := m.picker; pk != nil && pk.pr.Repo == msg.repo {
		pk.people, pk.err = msg.people, msg.err
	}
}

func (m *model) gotPRReview(msg prReviewMsg) {
	if pk := m.picker; pk != nil && pk.pr.Key() == msg.key {
		if msg.err != nil {
			pk.err = msg.err
			return
		}
		pk.info = &msg.info
		// Start with whoever is already asked ticked, so unticking someone
		// stops asking them.
		for _, p := range msg.info.Requested {
			pk.picked[p.Login] = true
		}
	}
}

func (m *model) gotRequested(msg requestedMsg) tea.Cmd {
	pk := m.picker
	if pk != nil {
		pk.sending = false
	}
	if msg.err != nil {
		if pk != nil {
			pk.err = msg.err
		}
		return nil
	}
	m.picker = nil
	// Show it as waiting straight away; the next check confirms it.
	if m.snap != nil {
		for i, p := range m.snap.Mine {
			if p.Key() == msg.pr.Key() {
				m.snap.Mine[i].Group = radar.Awaiting
				m.snap.Mine[i].Reviewers = msg.logins
			}
		}
		m.applyFilters()
	}
	m.done = fmt.Sprintf("Reviewers now %s on %s #%d", "@"+strings.Join(msg.logins, ", @"), m.repoName(msg.pr.Repo), msg.pr.Number)
	return nil
}

// pickerBox draws the picker over the screen.
func (m model) pickerBox(base string) string {
	p, pk := m.pal, m.picker
	w := min(72, m.width-4)
	inner := w - 4
	acc := lipgloss.NewStyle().Foreground(p.accent)
	edge := func(cells []cell, bg ...lipglossColor) string {
		var b lipglossColor
		if len(bg) > 0 {
			b = bg[0]
		}
		body := ansi.Truncate(render(cells, inner, b), inner, "…")
		return acc.Render("│ ") + body + strings.Repeat(" ", max(0, inner-ansi.StringWidth(body))) + acc.Render(" │")
	}
	title := " Ask for a review "
	if pk.info != nil && len(pk.info.Requested) > 0 {
		title = " Change reviewers "
	}
	box := []string{acc.Render("╭─") + acc.Bold(true).Render(title) + acc.Render(strings.Repeat("─", max(0, w-3-len(title)))+"╮"), edge(nil)}
	box = append(box,
		edge([]cell{p.c(fmt.Sprintf("%s #%d", m.repoName(pk.pr.Repo), pk.pr.Number), p.dim), p.c("  "+pk.pr.Title, p.fg)}),
		edge(nil))

	listRows := max(3, min(12, m.height-16))
	switch {
	case pk.people == nil && pk.err != nil:
		box = append(box, edge([]cell{p.b("✗ ", p.red), p.c("Couldn't load people ("+problem(pk.err)+")", p.fg)}))
	case pk.people == nil:
		box = append(box, edge([]cell{p.c(m.spin.View()+" ", p.accent), p.c("Loading who can review in "+pk.pr.Repo, p.dim)}))
	default:
		box = append(box, edge([]cell{p.c("Filter  ", p.dim), p.b(pk.filter, p.fg), p.c("▏", p.accent)}), edge(nil))
		shown, sugg, asked := pk.shown(), pk.suggested(), pk.requested()
		if len(shown) == 0 {
			box = append(box, edge([]cell{p.c("Nobody matches", p.dim)}))
			listRows--
		}
		off := max(0, pk.cursor-listRows+1)
		for i := off; i < min(len(shown), off+listRows); i++ {
			per := shown[i]
			mark, tick := "  ", p.c("[ ] ", p.dim)
			if pk.picked[per.Login] {
				tick = p.b("[x] ", p.green)
			}
			var bg lipglossColor
			if i == pk.cursor {
				mark, bg = "› ", p.selBg
			}
			cells := []cell{p.b(mark, p.accent), tick, p.b(fit("@"+per.Login, 22), p.fg), p.c(fit(per.Name, inner-40), p.dim)}
			switch {
			case asked[per.Login]:
				cells = append(cells, p.c(" asked", p.amber))
			case sugg[per.Login]:
				cells = append(cells, p.c(" suggested", p.accent))
			}
			box = append(box, edge(cells, bg))
		}
		if more := len(shown) - (off + listRows); more > 0 {
			box = append(box, edge([]cell{p.c(fmt.Sprintf("  %d more, type to filter", more), p.dim)}))
		}
	}
	box = append(box, edge(nil))
	switch {
	case pk.sending:
		box = append(box, edge([]cell{p.c(m.spin.View()+" ", p.accent), p.c("Asking…", p.dim)}))
	case pk.people != nil && pk.err != nil:
		box = append(box, edge([]cell{p.b("✗ ", p.red), p.c("Couldn't ask: "+mergeProblem(pk.err), p.fg)}))
	}
	_, logins := pk.chosen()
	ask := "ask"
	if pk.info != nil && len(pk.info.Requested) > 0 {
		ask = "save"
	} else if len(logins) > 0 {
		ask = fmt.Sprintf("ask %d", len(logins))
	}
	var keys []cell
	for i, k := range []key{{"↑/↓", "move"}, {"space", "pick"}, {"enter", ask}, {"esc", "cancel"}} {
		if i > 0 {
			keys = append(keys, p.c(" • ", p.faint))
		}
		keys = append(keys, p.b(k.k, p.dim), p.c(" "+k.desc, p.dim))
	}
	box = append(box, edge([]cell{p.c(strings.Repeat("─", inner), p.line)}), edge(keys), acc.Render("╰"+strings.Repeat("─", w-2)+"╯"))
	top := max(1, (m.height-len(box))/2)
	return m.fadeBehind(base, box, (m.width-w)/2, w, top)
}
