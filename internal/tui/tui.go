// Package tui is pr-radar's terminal screen.
package tui

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/RR-T/gh-radar/internal/github"
	"github.com/RR-T/gh-radar/internal/radar"
	"github.com/RR-T/gh-radar/internal/store"
)

const retryAfter = time.Minute

type (
	fetchedMsg struct {
		snap radar.Snapshot
		err  error
	}
	refreshMsg struct{ gen int }
	clockMsg   struct{}
	mergedMsg  struct {
		pr     radar.PR
		stack  []radar.PR
		method string
		err    error
	}
	readyMsg struct {
		pr  radar.PR
		err error
	}
)

type model struct {
	cfg        store.Config
	snap       *radar.Snapshot
	view       radar.View
	lastViewed time.Time // PRs newer than this get a "new" mark

	loading bool
	err     error
	nextAt  time.Time
	gen     int // bumps on every refresh, so stale timers are ignored

	tab      int // 0 to review, 1 my PRs
	cursor   [2]int
	showHelp bool

	width, height int
	pal           palette
	spin          spinner.Model

	settings *settings
	panel    *panel
	picker   *picker
	people   map[string][]github.Person // each repo's possible reviewers, kept while the app is open

	confirm  *radar.PR  // waiting for y/n to merge this one
	stackUp  []radar.PR // with confirm: the stack's PRs being merged with it, bottom first
	merging  *radar.PR
	mergingN int       // how many PRs, when merging a stack
	done     string    // a green note in the bottom bar until the next key
	doneGen  int       // bumps with each note that clears itself, so older timers are ignored
	readyAsk *radar.PR // waiting for y/n to take this one out of draft
	readying *radar.PR
	mergeErr *mergeFail           // shown in a box until closed
	gone     map[string]time.Time // PRs merged here, hidden while GitHub's search catches up
}

// Run opens the screen and saves when you last looked on the way out.
func Run() error {
	cfg, err := store.LoadConfig()
	if err != nil {
		return fmt.Errorf("reading settings: %w", err)
	}
	st, _ := store.LoadState()
	if demo {
		cfg = store.Config{RefreshMinutes: cfg.RefreshMinutes, ShowDrafts: true}
		st = store.State{LastViewed: time.Now().Add(-3 * time.Hour)}
	}
	m := model{cfg: cfg, snap: st.Latest, lastViewed: st.LastViewed, width: 120, height: 32, pal: newPalette(true)}
	m.spin = spinner.New(spinner.WithSpinner(spinner.MiniDot))
	m.spin.Style = m.spin.Style.Foreground(m.pal.accent)
	m.applyFilters()
	if cfg.Watched == nil && !demo {
		m.settings = newSettings(&m)
	}

	if _, err := tea.NewProgram(m).Run(); err != nil {
		return err
	}
	if demo {
		return nil
	}
	return store.UpdateState(func(s *store.State) { s.LastViewed = time.Now() })
}

func (m model) Init() tea.Cmd {
	cmds := []tea.Cmd{tea.RequestBackgroundColor, clock(), m.startFetch()}
	if m.settings != nil {
		cmds = append(cmds, m.settings.load())
	}
	return tea.Batch(cmds...)
}

func clock() tea.Cmd {
	return tea.Tick(15*time.Second, func(time.Time) tea.Msg { return clockMsg{} })
}

func fetch() tea.Msg {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s, err := src.fetchPRs(ctx)
	return fetchedMsg{s, err}
}

// startFetch is called on a value receiver from Init, so it only returns
// commands; Update sets loading when it handles the refresh.
func (m model) startFetch() tea.Cmd { return tea.Batch(fetch, m.spin.Tick) }

func (m *model) refresh() tea.Cmd {
	if m.loading {
		return nil
	}
	m.loading = true
	m.gen++
	return m.startFetch()
}

// applyFilters rebuilds both lists. The selection stays on the same PR even
// when the list reorders; if that PR has gone (say it was just merged), it
// stays in the same place.
func (m *model) applyFilters() {
	var picked [2]string
	for t := range m.cursor {
		if rows := m.rows(t); m.cursor[t] < len(rows) {
			picked[t] = rows[m.cursor[t]].Key()
		}
	}
	if m.snap != nil {
		m.view = radar.Apply(*m.snap, m.cfg.Filters())
		m.view.Mine = m.withoutGone(m.view.Mine)
		m.view.Review = m.withoutGone(m.view.Review)
	}
	for t := range m.cursor {
		rows := m.rows(t)
		for i, pr := range rows {
			if pr.Key() == picked[t] {
				m.cursor[t] = i
			}
		}
		m.cursor[t] = max(0, min(m.cursor[t], len(rows)-1))
	}
}

func prKey(pr radar.PR) string { return fmt.Sprintf("%s#%d", pr.Repo, pr.Number) }

// withoutGone drops PRs merged from here in the last 10 minutes, since
// GitHub's search can still list them as open for a while.
func (m model) withoutGone(prs []radar.PR) []radar.PR {
	if len(m.gone) == 0 {
		return prs
	}
	out := prs[:0:0]
	for _, pr := range prs {
		if at, ok := m.gone[prKey(pr)]; ok && time.Since(at) < 10*time.Minute {
			continue
		}
		out = append(out, pr)
	}
	return out
}

func (m model) rows(t int) []radar.PR {
	if t == 0 {
		return m.view.Review
	}
	return m.view.Mine
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case tea.BackgroundColorMsg:
		m.pal = newPalette(msg.IsDark())
		m.spin.Style = m.spin.Style.Foreground(m.pal.accent)
		return m, nil
	case spinner.TickMsg:
		if m.loading || m.merging != nil || m.readying != nil || (m.settings != nil && m.settings.loading) || (m.panel != nil && (m.panel.loading() || m.panel.sumLoading)) || (m.picker != nil && (m.picker.loading() || m.picker.sending)) {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
		return m, nil
	case clockMsg:
		return m, clock()
	case doneExpiredMsg:
		if msg.gen == m.doneGen {
			m.done = ""
		}
		return m, nil
	case refreshMsg:
		if msg.gen != m.gen {
			return m, nil
		}
		return m, m.refresh()
	case fetchedMsg:
		m.loading = false
		wait := m.cfg.Refresh()
		if msg.err != nil {
			m.err = msg.err
			wait = retryAfter
		} else {
			m.err = nil
			m.snap = &msg.snap
			m.applyFilters()
			snap := msg.snap
			if !demo {
				_ = store.UpdateState(func(s *store.State) { s.Latest = &snap; s.LastError = "" })
			}
		}
		m.nextAt = time.Now().Add(wait)
		gen := m.gen
		return m, tea.Tick(wait, func(time.Time) tea.Msg { return refreshMsg{gen} })
	case detailMsg:
		return m, m.gotDetail(msg)
	case summaryMsg:
		m.gotSummary(msg)
		return m, nil
	case peopleMsg:
		m.gotPeople(msg)
		return m, nil
	case prReviewMsg:
		m.gotPRReview(msg)
		return m, nil
	case requestedMsg:
		return m, m.gotRequested(msg)
	case mergedMsg:
		m.merging = nil
		if msg.err != nil {
			m.mergeErr = &mergeFail{msg.pr, "Couldn't merge", mergeProblem(msg.err)}
			return m, nil
		}
		if m.gone == nil {
			m.gone = map[string]time.Time{}
		}
		m.gone[prKey(msg.pr)] = time.Now()
		for _, p := range msg.stack {
			m.gone[prKey(p)] = time.Now()
		}
		m.applyFilters()
		if len(msg.stack) > 1 {
			m.done = fmt.Sprintf("Merged %s stack up to #%d (%d PRs)", m.repoName(msg.pr.Repo), msg.pr.Number, len(msg.stack))
		} else {
			m.done = fmt.Sprintf("Merged %s #%d (%s)", m.repoName(msg.pr.Repo), msg.pr.Number, msg.method)
		}
		m.err = nil
		return m, m.refresh()
	case readyMsg:
		return m, m.gotReady(msg)
	case reposMsg:
		if m.settings != nil {
			m.settings.loaded(msg)
		}
		return m, nil
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		if m.settings != nil {
			return m.settingsKey(msg)
		}
		if m.panel != nil {
			return m.panelKey(msg)
		}
		if m.mergeErr != nil {
			return m.mergeErrKey(msg)
		}
		if m.picker != nil {
			return m.pickerKey(msg)
		}
		return m.mainKey(msg)
	}
	return m, nil
}

func (m model) mainKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	rows := m.rows(m.tab)
	if m.confirm != nil {
		pr := *m.confirm
		m.confirm = nil
		stack := m.stackUp
		m.stackUp = nil
		if msg.String() == "y" {
			m.merging, m.mergingN = &pr, len(stack)
			return m, tea.Batch(merge(pr, stack), m.spin.Tick)
		}
		return m, nil
	}
	if m.readyAsk != nil {
		pr := *m.readyAsk
		m.readyAsk = nil
		if msg.String() == "y" {
			m.readying = &pr
			return m, tea.Batch(markReady(pr), m.spin.Tick)
		}
		return m, nil
	}
	m.done = ""
	switch msg.String() {
	case "a":
		if m.tab != 1 || len(rows) == 0 || m.showHelp {
			return m, nil
		}
		return m, m.openPicker(rows[m.cursor[1]])
	case "d":
		if m.tab != 1 || len(rows) == 0 || m.showHelp || m.readying != nil || !rows[m.cursor[1]].Draft {
			return m, nil
		}
		pr := rows[m.cursor[1]]
		m.readyAsk = &pr
		return m, nil
	case "m":
		if m.tab != 1 || len(rows) == 0 || m.merging != nil || m.showHelp {
			return m, nil
		}
		pr := rows[m.cursor[1]]
		stack, ok := m.canMerge(pr)
		if !ok {
			return m, nil
		}
		m.confirm, m.stackUp = &pr, stack
		return m, nil
	case "q", "esc":
		if m.showHelp {
			m.showHelp = false
			return m, nil
		}
		return m, tea.Quit
	case "?":
		m.showHelp = !m.showHelp
	case "tab", "shift+tab", "left", "right", "h", "l":
		m.tab = 1 - m.tab
	case "up", "k":
		m.cursor[m.tab] = max(0, m.cursor[m.tab]-1)
	case "down", "j":
		m.cursor[m.tab] = min(len(rows)-1, m.cursor[m.tab]+1)
	case "home", "g":
		m.cursor[m.tab] = 0
	case "end", "G":
		m.cursor[m.tab] = max(0, len(rows)-1)
	case "enter", "o":
		if len(rows) > 0 {
			_ = exec.Command("open", rows[m.cursor[m.tab]].URL).Start()
		}
	case "c":
		if len(rows) > 0 {
			return m, m.copyBranch(rows[m.cursor[m.tab]])
		}
	case "r":
		if m.loading {
			return m, nil
		}
		m.err = nil
		return m, m.refresh()
	case "space", " ":
		if m.showHelp || m.err != nil && m.snap == nil {
			return m, nil
		}
		return m, m.openPanel()
	case "s":
		if demo {
			return m, nil
		}
		m.settings = newSettings(&m)
		return m, tea.Batch(m.settings.load(), m.spin.Tick)
	}
	return m, nil
}

// mergeProblem keeps GitHub's reason for refusing a merge short.
func mergeProblem(err error) string {
	s := strings.TrimPrefix(err.Error(), "GraphQL: ")
	s = strings.TrimSuffix(strings.TrimSpace(s), "(mergePullRequest)")
	return strings.TrimSpace(s)
}

func (m model) View() tea.View {
	var body string
	if m.settings != nil {
		body = m.settingsView()
	} else {
		body = m.mainView()
		if m.panel != nil {
			body = m.overlay(body)
		} else if m.mergeErr != nil {
			body = m.mergeErrBox(body)
		} else if m.picker != nil {
			body = m.pickerBox(body)
		}
	}
	v := tea.NewView(body)
	v.AltScreen = true
	return v
}

// problem turns an error into a short reason for the banner.
func problem(err error) string {
	var ne net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	case errors.As(err, &ne):
		return "no network"
	}
	s := err.Error()
	if strings.Contains(strings.ToLower(s), "rate limit") {
		return "rate limited"
	}
	return fit(s, 50)
}

func (m model) mainView() string {
	p, w, now := m.pal, m.width, time.Now()
	var lines []string

	// Header: what's happening on the right.
	var right []cell
	updated := "never updated"
	if m.snap != nil {
		updated = updatedText(m.snap.At, now)
	}
	switch {
	case m.loading && m.snap == nil:
		right = []cell{{text: m.spin.View() + " "}, p.c("first check", p.accent), p.c("  ·  ", p.faint), p.c(updated, p.dim)}
	case m.loading:
		right = []cell{{text: m.spin.View() + " "}, p.c("refreshing", p.accent), p.c("  ·  ", p.faint), p.c(updated, p.dim)}
	case errors.Is(m.err, github.ErrAuth):
		right = []cell{p.c("not signed in", p.red)}
	case m.err != nil:
		right = []cell{p.c(updated, p.amber), p.c("  ·  ", p.faint), p.c("retrying in "+until(m.nextAt, now), p.dim)}
	default:
		right = []cell{p.c(updated, p.dim), p.c("  ·  ", p.faint), p.c("next check in "+until(m.nextAt, now), p.dim)}
	}
	if demo {
		right = append([]cell{p.b("DEMO", p.pink), p.c(", made-up PRs  ·  ", p.dim)}, right...)
	}
	lines = append(lines, "", p.header(nil, right, w), "")

	count := func(n int) string {
		if m.snap == nil {
			return "·"
		}
		return fmt.Sprint(n)
	}
	lines = append(lines, p.tabs([]tab{
		{"To review", count(len(m.view.Review)), m.tab == 0},
		{"My PRs", count(len(m.view.Mine)), m.tab == 1},
	}, w)...)

	footer := []key{{"tab", "switch"}, {"↑/↓", "move"}, {"enter", "open"}, {"space", "summary"}, {"c", "copy branch"}, {"r", "refresh"}, {"s", "settings"}, {"?", "help"}, {"q", "quit"}}
	if rows := m.rows(1); m.tab == 1 && len(rows) > 0 {
		pr := rows[m.cursor[1]]
		extra := []key{{"a", "reviewers"}}
		switch {
		case m.mergeable(pr):
			extra = []key{{"m", "merge"}}
		case pr.Draft:
			extra = append([]key{{"d", "ready for review"}}, extra...)
		case pr.Group == radar.NoReview:
			extra = []key{{"a", "ask for review"}}
		}
		footer = append(footer[:4], append(extra, footer[4:]...)...)
	}
	if m.confirm != nil {
		footer = []key{{"y", "merge"}, {"n", "cancel"}}
	}
	if m.readyAsk != nil {
		footer = []key{{"y", "ready"}, {"n", "cancel"}}
	}

	switch {
	case errors.Is(m.err, github.ErrAuth):
		lines = m.centred(lines, [][]cell{
			{p.b("✗  ", p.red), p.b("Can't sign in to GitHub", p.fg)},
			nil,
			{p.c("pr-radar uses the same login as the gh command, and it has run out or is missing.", p.dim)},
			{p.c("Run this in any terminal, then press ", p.dim), p.b("r", p.accent), p.c(" here:", p.dim)},
			nil,
			{cell{"  gh auth login  ", p.b("", p.fg).style.Background(p.selBg)}},
		})
		footer = []key{{"r", "try again"}, {"q", "quit"}}
	case m.snap == nil && m.err != nil:
		lines = m.centred(lines, [][]cell{
			{p.b("✗  ", p.red), p.b("Couldn't reach GitHub ("+problem(m.err)+")", p.fg)},
			nil,
			{p.c("Trying again in "+until(m.nextAt, now)+", or press ", p.dim), p.b("r", p.accent), p.c(" now.", p.dim)},
		})
		footer = []key{{"r", "try again"}, {"s", "settings"}, {"q", "quit"}}
	case m.snap == nil:
		n := "all"
		if m.cfg.Watched != nil {
			n = fmt.Sprint(len(m.cfg.Watched))
		}
		lines = append(lines, "")
		lines = append(lines, m.tableHead()...)
		lines = m.centred(lines, [][]cell{
			{cell{m.spin.View() + "  ", p.b("", p.accent).style}, p.b("Fetching your PRs from GitHub", p.fg)},
			nil,
			{p.c("Checking "+n+" repos for review requests and your open PRs", p.dim)},
		})
		footer = []key{{"s", "settings"}, {"q", "quit"}}
	case m.showHelp:
		lines = append(lines, "")
		lines = append(lines, m.helpLines()...)
		footer = []key{{"?", "close help"}, {"q", "quit"}}
	default:
		if m.err != nil {
			msg := []cell{cell{" ✗ ", p.b("", p.red).style}, p.c("Couldn't reach GitHub ("+problem(m.err)+"). Showing results "+strings.TrimPrefix(updatedText(m.snap.At, now), "updated ")+".", p.fg)}
			right := []cell{p.b("r", p.fg), p.c(" retry now ", p.dim)}
			lines = append(lines, "", render(append([]cell{{text: "  "}}, spread(msg, right, w-4)...), w-2, p.warnBg))
		}
		lines = append(lines, "")
		lines = append(lines, m.table(len(lines))...)
	}

	for len(lines) < m.height-1 {
		lines = append(lines, "")
	}
	lines = lines[:max(0, m.height-1)]
	bottom := p.footer(footer, w)
	if bar := m.mergeBar(); bar != "" {
		bottom = bar
	}
	return strings.Join(append(lines, bottom), "\n")
}

// centred adds message lines in the middle of the space left.
func (m model) centred(lines []string, msg [][]cell) []string {
	top := max(len(lines)+1, (m.height-len(msg))/2)
	for len(lines) < top {
		lines = append(lines, "")
	}
	for _, c := range msg {
		lines = append(lines, render(center(c, m.width), m.width, nil))
	}
	return lines
}

func until(t, now time.Time) string {
	d := t.Sub(now)
	if t.IsZero() || d <= 0 {
		return "a moment"
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm", int(d.Minutes()+0.5))
}

// Column widths. The title takes whatever is left.
const (
	colMark   = 2
	colWho    = 12
	colAge    = 4
	colCI     = 4
	colStatus = 15
)

// narrow windows drop the reviewer column and the org part of repo names.
func (m model) narrow() bool { return m.width < 110 }

func (m model) whoWidth() int {
	if m.narrow() {
		return 0
	}
	return colWho
}

func (m model) repoName(repo string) string {
	if i := strings.Index(repo, "/"); m.narrow() && i >= 0 {
		return repo[i+1:]
	}
	return repo
}

func (m model) repoWidth() int {
	w := 12
	for _, rows := range [][]radar.PR{m.view.Review, m.view.Mine} {
		for _, p := range rows {
			w = max(w, len(m.repoName(p.Repo))+len(fmt.Sprint(p.Number))+4)
		}
	}
	return min(w, 36)
}

func (m model) titleWidth() int {
	return max(16, m.width-4-colMark-m.repoWidth()-1-m.whoWidth()-colAge-3-colCI-colStatus)
}

func (m model) tableHead() []string {
	p := m.pal
	who := "AUTHOR"
	if m.tab == 1 {
		who = "REVIEWERS"
	}
	head := "    " + fit("REPO", m.repoWidth()) + fit("TITLE", m.titleWidth()) + " " + fit(who, m.whoWidth()) + rfit("AGE", colAge) + "   " + fit("CI", colCI) + "STATUS"
	return []string{
		render([]cell{p.b(head, p.dim)}, m.width, nil),
		render([]cell{{text: "  "}, p.c(strings.Repeat("─", max(0, m.width-4)), p.line)}, m.width, nil),
	}
}

// table draws the column headings, the rows that fit, and a note under them.
func (m model) table(used int) []string {
	p, now := m.pal, time.Now()
	rows := m.rows(m.tab)
	if len(rows) == 0 {
		return m.emptyLines(used)
	}
	out := m.tableHead()

	visible := max(1, m.height-used-len(out)-4)
	cur := m.cursor[m.tab]
	off := max(0, cur-visible+1)

	for i := off; i < min(len(rows), off+visible); i++ {
		pr := rows[i]
		sel := i == cur
		mark := p.c("  ", p.accent)
		stack := stackMark(rows, i)
		tw := m.titleWidth() - len([]rune(stack))
		titleCell := p.c(fit(pr.Title, tw)+" ", p.fg)
		if sel {
			mark = p.b("› ", p.accent)
			titleCell = p.b(fit(pr.Title, tw)+" ", p.fg)
		}
		num := fmt.Sprintf(" #%d", pr.Number)
		short := m.repoName(pr.Repo)
		repo := fit(short+num, m.repoWidth())
		repoName := repo
		repoNum := ""
		if strings.HasPrefix(repo, short) {
			repoName, repoNum = short, repo[len(short):]
		}
		ci := map[radar.CI]cell{
			radar.CIPass: p.c("✓", p.green), radar.CIFail: p.c("✗", p.red),
			radar.CIPending: p.c("●", p.amber), radar.CINone: p.c("-", p.dim),
		}[pr.CI]
		ci.text = fit(ci.text, colCI)
		status, who := m.status(pr)
		cells := []cell{
			mark, p.c(repoName, p.dim), p.c(repoNum, p.fg), p.c(stack, p.accent), titleCell,
			p.c(fit(who, m.whoWidth()), p.dim), p.c(rfit(ago(pr.Since, now), colAge)+"   ", p.dim), ci, status,
		}
		var bg = p.selBg
		if !sel {
			bg = nil
		}
		out = append(out, render([]cell{{text: "  "}}, 2, nil)+render(cells, m.width-4, bg))
	}

	note := ""
	if len(rows) > visible {
		note = fmt.Sprintf("%d-%d of %d  ·  ", off+1, min(len(rows), off+visible), len(rows))
	}
	if m.tab == 1 {
		note += fmt.Sprintf("%d open", len(rows))
		if m.view.HiddenDrafts > 0 {
			note += fmt.Sprintf("  ·  %d draft hidden", m.view.HiddenDrafts)
			if m.view.HiddenDrafts > 1 {
				note += "s"
			}
		}
	} else {
		note += fmt.Sprintf("%d waiting on you  ·  team requests hidden", len(rows))
	}
	out = append(out, "", render([]cell{{text: "  "}, p.c(note, p.dim)}, m.width, nil))
	return out
}

// isNew is true for something that happened since you last opened pr-radar.
func (m model) isNew(pr radar.PR) bool {
	return !m.lastViewed.IsZero() && pr.Since.After(m.lastViewed)
}

func (m model) status(pr radar.PR) (cell, string) {
	p := m.pal
	newMark := ""
	if m.isNew(pr) {
		newMark = " ●"
	}
	if m.tab == 0 {
		who := "@" + pr.Author
		switch {
		case pr.Again:
			return p.c(fit("◆ asked again"+newMark, colStatus), p.accent), who
		case m.isNew(pr):
			return p.c(fit("● new", colStatus), p.pink), who
		}
		return p.c(fit("", colStatus), p.dim), who
	}

	who := "-"
	if n := len(pr.Reviewers); n > 0 {
		who = "@" + pr.Reviewers[0]
		if n > 1 {
			who += fmt.Sprintf(" +%d", n-1)
		}
	}
	if pr.Draft {
		return p.c(fit("◌ draft", colStatus), p.dim), who
	}
	if pr.Group != radar.Changes && pr.Group != radar.Approved {
		newMark = ""
	}
	switch pr.Group {
	case radar.Dismiss:
		return p.c(fit("! dismiss old", colStatus), p.amber), who
	case radar.Changes:
		return p.c(fit("✗ changes"+newMark, colStatus), p.red), who
	case radar.Handover:
		return p.c(fit("○ new reviewer", colStatus), p.amber), who
	case radar.Approved:
		return p.c(fit("✓ approved"+newMark, colStatus), p.green), who
	case radar.Awaiting:
		return p.c(fit("○ waiting", colStatus), p.amber), who
	}
	return p.c(fit("- no reviewer", colStatus), p.dim), who
}

func (m model) emptyLines(used int) []string {
	p := m.pal
	var msg [][]cell
	if m.tab == 0 {
		n := "all your"
		if m.cfg.Watched != nil {
			n = fmt.Sprint(len(m.cfg.Watched))
		}
		msg = [][]cell{
			{p.b("✓  ", p.green), p.b("Nothing waiting on you", p.fg)},
			nil,
			{p.c("You'll get a notification when someone asks for your review.", p.dim)},
			{p.c("Watching "+n+" repos  ·  press ", p.dim), p.b("s", p.accent), p.c(" to change", p.dim)},
		}
	} else {
		msg = [][]cell{
			{p.b("○  ", p.dim), p.b("No open PRs", p.fg)},
			nil,
			{p.c("PRs you open in a watched repo will show here.", p.dim)},
		}
		if m.view.HiddenDrafts > 0 {
			msg = append(msg, []cell{p.c(fmt.Sprintf("%d draft hidden  ·  turn drafts on in settings", m.view.HiddenDrafts), p.dim)})
		}
	}
	fake := make([]string, used)
	return m.centred(fake, msg)[used:]
}

func (m model) helpLines() []string {
	p := m.pal
	row := func(label string, cells ...cell) string {
		return render(append([]cell{{text: "    "}, p.b(fit(label, 10), p.accent)}, cells...), m.width, nil)
	}
	sep := p.c("    ", p.fg)
	return []string{
		row("CI", p.c("✓", p.green), p.c(" passing", p.dim), sep, p.c("✗", p.red), p.c(" failing", p.dim), sep, p.c("●", p.amber), p.c(" running", p.dim), sep, p.c("-", p.dim), p.c(" no checks", p.dim)),
		"",
		row("My PRs", p.c("✗ changes", p.red), p.c(" someone asked for changes", p.dim), sep, p.c("✓ approved", p.green), p.c(" ready to merge", p.dim)),
		row("", p.c("○ waiting", p.amber), p.c(" a reviewer hasn't answered", p.dim), sep, p.c("- no reviewer", p.dim), p.c(" nobody asked yet", p.dim)),
		row("", p.c("○ new reviewer", p.amber), p.c(" changes were asked for, and since then you asked someone else", p.dim)),
		row("", p.c("! dismiss old", p.amber), p.c(" someone else approved since the changes request; dismiss it to merge", p.dim)),
		"",
		row("To review", p.c("◆ asked again", p.accent), p.c(" the author wants another look", p.dim), sep, p.c("● new", p.pink), p.c(" since you last opened pr-radar", p.dim)),
		"",
		row("Keys", p.c("tab", p.fg), p.c(" switch list   ", p.dim), p.c("↑/↓ j/k", p.fg), p.c(" move   ", p.dim), p.c("g/G", p.fg), p.c(" top/bottom   ", p.dim), p.c("enter/o", p.fg), p.c(" open in browser", p.dim)),
		row("", p.c("space", p.fg), p.c(" summary of the selected PR, written by Claude when you open it", p.dim)),
		row("", p.c("c", p.fg), p.c(" copy the selected PR's branch name", p.dim)),
		row("", p.c("m", p.fg), p.c(" merge your selected PR once it's approved (asks first); in a stack, merges everything below it too", p.dim)),
		row("", p.c("a", p.fg), p.c(" ask people to review your selected PR, or change who's asked", p.dim)),
		row("", p.c("d", p.fg), p.c(" take your selected draft PR out of draft (asks first)", p.dim)),
		row("Stacks", p.c("┌ ├ └", p.accent), p.c(" PRs in one GitHub stack, bottom first, with their place in it", p.dim)),
		row("", p.c("r", p.fg), p.c(" refresh now   ", p.dim), p.c("s", p.fg), p.c(" settings   ", p.dim), p.c("q", p.fg), p.c(" quit", p.dim)),
	}
}

func updatedText(at, now time.Time) string {
	if a := ago(at, now); a != "now" {
		return "updated " + a + " ago"
	}
	return "updated just now"
}
