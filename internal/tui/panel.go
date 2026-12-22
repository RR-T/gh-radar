package tui

import (
	"context"
	"fmt"
	"image/color"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/RR-T/gh-radar/internal/github"
	"github.com/RR-T/gh-radar/internal/radar"
	"github.com/RR-T/gh-radar/internal/summary"
	"github.com/charmbracelet/x/ansi"
)

// panelKind picks what the summary panel focuses on.
type panelKind int

const (
	panelBasic   panelKind = iota
	panelChanges           // changes requested on one of my PRs
	panelAgain             // I've been asked to review again
)

// panel is the summary shown over the list when you press space. Claude is
// only asked for a summary when a panel opens, never in the background.
type panel struct {
	pr         radar.PR
	kind       panelKind
	detail     *github.Detail
	err        error
	sum        string
	sumErr     error
	sumLoading bool
	scroll     int
}

type (
	detailMsg struct {
		key string
		d   github.Detail
		err error
	}
	summaryMsg struct {
		key  string
		text string
		err  error
	}
)

func (pn *panel) loading() bool { return pn.detail == nil && pn.err == nil }

func (m *model) openPanel() tea.Cmd {
	rows := m.rows(m.tab)
	if len(rows) == 0 {
		return nil
	}
	pr := rows[m.cursor[m.tab]]
	kind := panelBasic
	switch {
	case m.tab == 1 && (pr.Group == radar.Changes || pr.Group == radar.Handover):
		kind = panelChanges
	case m.tab == 0 && pr.Again:
		kind = panelAgain
	}
	m.panel = &panel{pr: pr, kind: kind}
	key := pr.Key()
	fetch := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		d, err := src.fetchDetail(ctx, pr.Repo, pr.Number)
		return detailMsg{key, d, err}
	}
	// Something may have changed since the list was last fetched, so bring it
	// up to date behind the panel. Skipped if it was fetched moments ago, so
	// flicking through PRs doesn't refetch every time.
	var again tea.Cmd
	if m.snap == nil || time.Since(m.snap.At) > panelRefreshAfter {
		again = m.refresh()
	}
	return tea.Batch(fetch, m.spin.Tick, again)
}

// panelRefreshAfter is how old the list must be before opening a panel
// refreshes it.
const panelRefreshAfter = 30 * time.Second

// gotDetail fills the panel and starts the Claude summary unless one is saved
// for this version of the PR.
func (m *model) gotDetail(msg detailMsg) tea.Cmd {
	pn := m.panel
	if pn == nil || pn.pr.Key() != msg.key {
		return nil
	}
	if msg.err != nil {
		pn.err = msg.err
		return nil
	}
	pn.detail = &msg.d
	changes := pn.kind == panelChanges
	if text, ok := src.cachedSummary(summary.Key(pn.pr.Repo, pn.pr.Number, msg.d, changes)); ok {
		pn.sum = text
		return nil
	}
	pn.sumLoading = true
	pr, d := pn.pr, msg.d
	write := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		text, err := src.writeSummary(ctx, pr.Repo, pr.Number, pr.Title, d, changes)
		return summaryMsg{pr.Key(), text, err}
	}
	return tea.Batch(write, m.spin.Tick)
}

func (m *model) gotSummary(msg summaryMsg) {
	if pn := m.panel; pn != nil && pn.pr.Key() == msg.key {
		pn.sumLoading, pn.sum, pn.sumErr = false, msg.text, msg.err
	}
}

func (m model) panelKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	pn := m.panel
	switch msg.String() {
	case "space", " ", "esc", "q":
		m.panel = nil
	case "enter", "o":
		_ = exec.Command("open", pn.pr.URL).Start()
	case "c":
		m.panel = nil
		return m, m.copyBranch(pn.pr)
	case "up", "k":
		pn.scroll = max(0, pn.scroll-1)
	case "down", "j":
		pn.scroll++
	case "pgup", "b":
		pn.scroll = max(0, pn.scroll-10)
	case "pgdown", "f":
		pn.scroll += 10
	case "g", "home":
		pn.scroll = 0
	}
	return m, nil
}

// panelBox works out where the panel sits on screen.
func (m model) panelBox() (x, w, top, bottom int) {
	w = min(100, m.width-4)
	return (m.width - w) / 2, w, 2, m.height - 3
}

// overlay draws the panel over a dimmed copy of the screen behind it.
func (m model) overlay(base string) string {
	p := m.pal
	x, w, top, bottom := m.panelBox()
	inner := w - 4
	body := bottom - top - 4 // borders, a blank line, the rule and the keys

	content := m.panelLines(inner)
	pn := m.panel
	pn.scroll = max(0, min(pn.scroll, len(content)-body))
	more := len(content) > pn.scroll+body

	bg := lipgloss.NewStyle().Foreground(p.accent)
	edge := func(cells []cell) string {
		pad := strings.Repeat(" ", max(0, inner-widthOf(cells)))
		return bg.Render("│ ") + ansi.Truncate(render(cells, inner, nil), inner, "…") + pad + " " + bg.Render("│")
	}
	title := " Summary "
	box := []string{bg.Render("╭─") + bg.Bold(true).Render(title) + bg.Render(strings.Repeat("─", max(0, w-3-len(title)))+"╮"), edge(nil)}
	for i := 0; i < body; i++ {
		var c []cell
		if j := pn.scroll + i; j < len(content) {
			c = content[j]
		}
		box = append(box, edge(c))
	}
	keys := []cell{}
	for i, k := range []key{{"↑/↓", "scroll"}, {"enter", "open PR"}, {"c", "copy branch"}, {"space", "close"}} {
		if i > 0 {
			keys = append(keys, p.c(" • ", p.faint))
		}
		keys = append(keys, p.b(k.k, p.dim), p.c(" "+k.desc, p.dim))
	}
	if more {
		keys = append(keys, p.c("      more below ↓", p.accent))
	}
	box = append(box, edge([]cell{p.c(strings.Repeat("─", inner), p.line)}), edge(keys), bg.Render("╰"+strings.Repeat("─", w-2)+"╯"))

	return m.fadeBehind(base, box, x, w, top)
}

// fadeBehind draws box over the screen at column x and line top, and fades
// everything around it.
func (m model) fadeBehind(base string, box []string, x, w, top int) string {
	faint := lipgloss.NewStyle().Foreground(m.pal.faint)
	lines := strings.Split(base, "\n")
	for i := range lines {
		plain := ansi.Strip(lines[i])
		b := i - top
		if b < 0 || b >= len(box) {
			lines[i] = faint.Render(plain)
			continue
		}
		plain += strings.Repeat(" ", max(0, m.width-lipgloss.Width(plain)))
		left := ansi.Truncate(plain, x, "")
		right := ansi.TruncateLeft(plain, x+w, "")
		lines[i] = faint.Render(left) + box[b] + faint.Render(right)
	}
	return strings.Join(lines, "\n")
}

var (
	htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	mdImage     = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	mdLink      = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	mdHeading   = regexp.MustCompile(`(?m)^#{1,6}\s+`)
	htmlTag     = regexp.MustCompile(`<[^>]+>`)
)

// plainText tidies a GitHub comment for the terminal: no HTML comments or
// images, links reduced to their text, blank lines squeezed.
func plainText(s string) []string {
	s = htmlComment.ReplaceAllString(s, "")
	s = mdImage.ReplaceAllString(s, "")
	s = mdLink.ReplaceAllString(s, "$1")
	s = mdHeading.ReplaceAllString(s, "")
	s = htmlTag.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "**", "")
	var out []string
	blank := false
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimRight(l, " \t")
		if strings.TrimSpace(l) == "" {
			if len(out) > 0 && !blank {
				out = append(out, "")
			}
			blank = true
			continue
		}
		blank = false
		out = append(out, l)
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

// panelLines builds the panel's content, one entry per line, inner columns wide.
func (m model) panelLines(inner int) [][]cell {
	p, now, pn := m.pal, time.Now(), m.panel
	pr := pn.pr
	var out [][]cell
	row := func(c ...cell) { out = append(out, c) }
	gap := func() { out = append(out, nil) }
	dot := p.c("  ·  ", p.faint)
	head := func(t, note string) {
		c := []cell{p.b(t, p.accent)}
		if note != "" {
			c = append(c, p.c("   "+note, p.dim))
		}
		row(c...)
	}
	// para wraps text under an indent. maxLines 0 means no limit.
	para := func(text, indent string, col lipglossColor, bar bool, maxLines int) {
		width := inner - len(indent)
		if bar {
			width -= 2
		}
		n := 0
		for _, src := range plainText(text) {
			// A "- " point wraps with its later lines tucked under its text.
			hang := ""
			if strings.HasPrefix(src, "- ") {
				hang = "  "
			}
			for i, l := range strings.Split(ansi.Wrap(src, width-len(hang), ""), "\n") {
				if i > 0 {
					l = hang + l
				}
				if maxLines > 0 && n == maxLines {
					row(p.c(indent, p.fg), p.c("…", p.dim))
					return
				}
				c := []cell{p.c(indent, p.fg)}
				if bar {
					c = append(c, p.c("│ ", p.faint))
				}
				row(append(c, p.c(l, col))...)
				n++
			}
		}
	}
	who := func(login string) string {
		if m.snap != nil && login == m.snap.Me {
			return "you"
		}
		return "@" + login
	}

	// Header.
	row(p.b(fit(pr.Title, inner), p.fg))
	status, statusCol := "", p.dim
	switch {
	case pn.kind == panelAgain:
		status, statusCol = "◆ @"+pr.Author+" asked you to review again", p.accent
	case m.tab == 0:
		status, statusCol = "review requested by @"+pr.Author, p.fg
	case pr.Group == radar.Dismiss:
		status, statusCol = "! "+who(pr.Next)+" approved, dismiss "+names(pr.Blockers, who)+" changes request", p.amber
	case pr.Group == radar.Changes:
		status, statusCol = "✗ changes requested", p.red
	case pr.Group == radar.Handover:
		status, statusCol = "○ waiting on "+who(pr.Next)+", "+names(pr.Blockers, who)+" changes request still stands", p.amber
	case pr.Group == radar.Approved:
		status, statusCol = "✓ approved", p.green
	case pr.Group == radar.Awaiting:
		status, statusCol = "○ waiting for review", p.amber
	default:
		status = "- no reviewer yet"
	}
	row(p.c(fmt.Sprintf("%s #%d", pr.Repo, pr.Number), p.dim), dot, p.b(status, statusCol), p.c(" "+ago(pr.Since, now)+" ago", p.dim))

	switch {
	case pn.err != nil:
		gap()
		row(p.b("✗ ", p.red), p.c("Couldn't load this PR ("+problem(pn.err)+"). Close and press space to try again.", p.fg))
		return out
	case pn.loading():
		gap()
		row(p.c(m.spin.View()+" ", p.accent), p.c("Loading details", p.dim))
		return out
	}
	d := pn.detail
	ci := map[radar.CI]cell{radar.CIPass: p.c("✓ checks passing", p.green), radar.CIFail: p.c("✗ checks failing", p.red), radar.CIPending: p.c("● checks running", p.amber), radar.CINone: p.c("no checks", p.dim)}[pr.CI]
	row(p.c(fmt.Sprintf("+%d −%d in %s", d.Additions, d.Deletions, plural(d.ChangedFiles, "file")), p.dim), dot, ci, dot, p.c("into "+d.Base, p.dim))
	gap()

	// Claude's summary, for every PR.
	head("SUMMARY", "written by Claude")
	switch {
	case pn.sumLoading:
		row(p.c(m.spin.View()+" ", p.accent), p.c("Claude is reading the PR", p.dim))
	case pn.sumErr != nil:
		row(p.c("Couldn't get a summary: "+pn.sumErr.Error(), p.dim))
	default:
		para(pn.sum, "", p.fg, true, 0)
	}

	if st := d.Stack; st != nil {
		gap()
		head("STACK", fmt.Sprintf("#%d  ·  %s into %s  ·  merges bottom first", st.Number, plural(len(st.Entries), "PR"), st.Base))
		for _, e := range st.Entries {
			mark, col := "  ", p.fg
			if e.Number == pr.Number {
				mark, col = "› ", p.accent
			}
			status := map[string]cell{
				"APPROVED": p.c("✓ approved", p.green), "CHANGES_REQUESTED": p.c("✗ changes", p.red), "REVIEW_REQUIRED": p.c("○ waiting", p.amber),
			}[e.Decision]
			switch {
			case e.State == "MERGED":
				status = p.c("merged", p.dim)
			case e.State == "CLOSED":
				status = p.c("closed", p.dim)
			case e.Draft:
				status = p.c("◌ draft", p.dim)
			case status.text == "":
				status = p.c("- no reviewer", p.dim)
			}
			num := fmt.Sprintf("%d  #%-6d", e.Pos, e.Number)
			title := fit(e.Title, max(10, inner-2-len(num)-16))
			row(p.b(mark, p.accent), p.c(num, p.dim), p.c(title+"  ", col), status)
		}
	}

	switch pn.kind {
	case panelChanges:
		m.changesLines(d, head, row, gap, para, who)
	case panelAgain:
		m.againLines(d, head, row, gap, para, who)
	default:
		m.basicLines(d, head, row, gap, para, who)
	}
	return out
}

type (
	lipglossColor = color.Color
	headFn        func(t, note string)
	rowFn         func(c ...cell)
	paraFn        func(text, indent string, col lipglossColor, bar bool, maxLines int)
	whoFn         func(login string) string
)

// changesLines shows what reviewers asked for on one of my PRs.
func (m model) changesLines(d *github.Detail, head headFn, row rowFn, gap func(), para paraFn, who whoFn) {
	p, now := m.pal, time.Now()
	latest := map[string]github.ReviewSummary{}
	for _, r := range d.Reviews {
		if r.State == "APPROVED" || r.State == "CHANGES_REQUESTED" || r.State == "DISMISSED" {
			latest[r.Author] = r
		}
	}
	pending := map[string]bool{}
	for _, l := range d.Pending {
		pending[l] = true
	}
	var asks []github.ReviewSummary
	for _, r := range latest {
		if r.State == "CHANGES_REQUESTED" && !pending[r.Author] {
			asks = append(asks, r)
		}
	}
	sort.Slice(asks, func(i, j int) bool { return asks[i].At.After(asks[j].At) })
	for _, r := range asks {
		gap()
		head("WHAT NEEDS TO CHANGE", who(r.Author)+"'s review  ·  "+ago(r.At, now)+" ago")
		if len(plainText(r.Body)) == 0 {
			row(p.c("No overall comment. See the line comments below.", p.dim))
		} else {
			para(r.Body, "", p.fg, true, 12)
		}
	}
	m.threadLines(d, head, row, gap, para, who, func(t github.Thread) bool { return true })
}

// againLines shows what changed since my last review.
func (m model) againLines(d *github.Detail, head headFn, row rowFn, gap func(), para paraFn, who whoFn) {
	p, now, me := m.pal, time.Now(), ""
	if m.snap != nil {
		me = m.snap.Me
	}
	var mine time.Time
	for _, r := range d.Reviews {
		if r.Author == me && r.At.After(mine) {
			mine = r.At
		}
	}
	var commits []github.Commit
	for _, c := range d.Commits {
		if c.At.After(mine) {
			commits = append(commits, c)
		}
	}
	gap()
	note := "since " + ago(mine, now) + " ago"
	if mine.IsZero() {
		note = ""
	}
	head("SINCE YOUR REVIEW", plural(len(commits), "commit")+"  ·  "+note)
	if len(commits) == 0 {
		row(p.c("No new commits.", p.dim))
	}
	for i := len(commits) - 1; i >= 0 && i >= len(commits)-8; i-- {
		c := commits[i]
		row(p.c(c.SHA+"  ", p.dim), p.c(fit(c.Headline, 80), p.fg))
	}
	if len(commits) > 8 {
		row(p.c(fmt.Sprintf("and %d older", len(commits)-8), p.dim))
	}

	// Anything the author wrote outside line comments since my review.
	type note2 struct {
		body string
		at   time.Time
	}
	var notes []note2
	for _, c := range d.Comments {
		if c.Author == m.panel.pr.Author && c.At.After(mine) && strings.TrimSpace(c.Body) != "" {
			notes = append(notes, note2{c.Body, c.At})
		}
	}
	for _, r := range d.Reviews {
		if r.Author == m.panel.pr.Author && r.At.After(mine) && strings.TrimSpace(r.Body) != "" {
			notes = append(notes, note2{r.Body, r.At})
		}
	}
	sort.Slice(notes, func(i, j int) bool { return notes[i].at.After(notes[j].at) })
	if len(notes) > 0 {
		gap()
		head("THEIR NOTE", "@"+m.panel.pr.Author+"  ·  "+ago(notes[0].at, now)+" ago")
		para(notes[0].body, "", p.fg, true, 10)
	}

	m.threadLines(d, head, row, gap, para, who, func(t github.Thread) bool {
		return len(t.Comments) > 0 && t.Comments[0].Author == me
	})
}

// threadLines lists line comments. On my PRs it shows the open ones; when I'm
// re-reviewing it shows mine, resolved or not, with the replies.
func (m model) threadLines(d *github.Detail, head headFn, row rowFn, gap func(), para paraFn, who whoFn, keep func(github.Thread) bool) {
	p, now := m.pal, time.Now()
	again := m.panel.kind == panelAgain
	var shown []github.Thread
	open, resolved := 0, 0
	for _, t := range d.Threads {
		if !keep(t) || len(t.Comments) == 0 {
			continue
		}
		if t.Resolved {
			resolved++
		} else {
			open++
		}
		if again || !t.Resolved {
			shown = append(shown, t)
		}
	}
	if open+resolved == 0 {
		return
	}
	gap()
	title, note := "COMMENTS", fmt.Sprintf("%d open", open)
	if again {
		title = "YOUR COMMENTS"
		note = fmt.Sprintf("%d resolved  ·  %d open", resolved, open)
	} else if resolved > 0 {
		note += fmt.Sprintf("  ·  %d resolved, hidden", resolved)
	}
	head(title, note)
	for i, t := range shown {
		if i > 0 {
			gap()
		}
		mark := p.c("○ ", p.amber)
		if t.Resolved {
			mark = p.c("✓ ", p.green)
		}
		where := t.Path
		if t.Line > 0 {
			where = fmt.Sprintf("%s:%d", t.Path, t.Line)
		}
		first := t.Comments[0]
		row(mark, p.c(where, p.dim), p.c("   "+who(first.Author)+" · "+ago(first.At, now), p.faint))
		para(first.Body, "  ", p.fg, false, 6)
		for _, c := range t.Comments[1:] {
			text := strings.Join(plainText(c.Body), " ")
			row(p.c("  ↳ ", p.faint), p.c(who(c.Author)+": ", p.dim), p.c(fit(text, max(10, m.panelInner()-6-len(who(c.Author)))), p.fg))
		}
	}
}

func (m model) panelInner() int {
	_, w, _, _ := m.panelBox()
	return w - 4
}

// basicLines shows checks, reviewers and recent activity.
func (m model) basicLines(d *github.Detail, head headFn, row rowFn, gap func(), para paraFn, who whoFn) {
	p, now := m.pal, time.Now()

	if desc := plainText(d.Body); len(desc) > 0 {
		gap()
		head("DESCRIPTION", "")
		para(d.Body, "", p.dim, true, 6)
	}

	if len(d.Checks) > 0 {
		pass, fail, run := 0, 0, 0
		var cells []cell
		seen := map[string]bool{}
		for _, c := range d.Checks {
			if seen[c.Name+c.State] {
				continue
			}
			seen[c.Name+c.State] = true
			g := map[string]cell{"pass": p.c("✓ ", p.green), "fail": p.c("✗ ", p.red), "pending": p.c("● ", p.amber)}[c.State]
			switch c.State {
			case "pass":
				pass++
			case "fail":
				fail++
			default:
				run++
			}
			cells = append(cells, g, p.c(c.Name+"     ", p.fg))
		}
		gap()
		var parts []string
		for _, x := range []struct {
			n int
			s string
		}{{pass, "passing"}, {fail, "failing"}, {run, "running"}} {
			if x.n > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", x.n, x.s))
			}
		}
		head("CHECKS", strings.Join(parts, "  ·  "))
		var line []cell
		for i := 0; i < len(cells); i += 2 {
			if widthOf(line)+widthOf(cells[i:i+2]) > m.panelInner() && len(line) > 0 {
				row(line...)
				line = nil
			}
			line = append(line, cells[i:i+2]...)
		}
		if len(line) > 0 {
			row(line...)
		}
	}

	latest := map[string]github.ReviewSummary{}
	for _, r := range d.Reviews {
		if r.Author == m.panel.pr.Author {
			continue
		}
		if old, ok := latest[r.Author]; !ok || r.State != "COMMENTED" || old.State == "COMMENTED" {
			latest[r.Author] = r
		}
	}
	if len(latest)+len(d.Pending) > 0 {
		gap()
		head("REVIEWERS", "")
		for _, l := range d.Pending {
			row(p.c("○ ", p.amber), p.c(fit(who(l), 16), p.fg), p.c("asked, no review yet", p.dim))
			delete(latest, l)
		}
		var names []string
		for l := range latest {
			names = append(names, l)
		}
		sort.Strings(names)
		for _, l := range names {
			r := latest[l]
			mark, text := p.c("· ", p.dim), "commented "+ago(r.At, now)+" ago"
			switch r.State {
			case "APPROVED":
				mark, text = p.c("✓ ", p.green), "approved "+ago(r.At, now)+" ago"
			case "CHANGES_REQUESTED":
				mark, text = p.c("✗ ", p.red), "asked for changes "+ago(r.At, now)+" ago"
			}
			row(mark, p.c(fit(who(l), 16), p.fg), p.c(text, p.dim))
		}
	}

	gap()
	head("ACTIVITY", "")
	parts := []string{}
	if n := len(d.Commits); n > 0 {
		parts = append(parts, fmt.Sprintf("%d commits", n), "last push "+ago(d.Commits[n-1].At, now)+" ago")
	}
	open := 0
	for _, t := range d.Threads {
		if !t.Resolved {
			open++
		}
	}
	parts = append(parts, fmt.Sprintf("%d comments", len(d.Comments)), fmt.Sprintf("%d open line comments", open))
	row(p.c(strings.Join(parts, "  ·  "), p.dim))
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// names lists logins as possessives, like "@sam's" or "@sam's and @lee's".
func names(logins []string, who func(string) string) string {
	out := make([]string, len(logins))
	for i, l := range logins {
		out[i] = who(l) + "'s"
	}
	if len(out) > 1 {
		return strings.Join(out[:len(out)-1], ", ") + " and " + out[len(out)-1]
	}
	return strings.Join(out, "")
}
