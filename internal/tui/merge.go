package tui

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/RR-T/gh-pr-radar/internal/radar"
	"github.com/charmbracelet/x/ansi"
)

type mergeFail struct {
	pr     radar.PR
	title  string
	reason string
}

// mergeBar takes the footer's place while asking, merging, and after a
// merge, so nothing above it moves. It is empty the rest of the time.
func (m model) mergeBar() string {
	p, w := m.pal, m.width
	var left, right []cell
	bg := p.selBg
	switch {
	case m.confirm != nil && len(m.stackUp) > 1:
		pr := m.confirm
		var nums []string
		for _, q := range m.stackUp {
			nums = append(nums, fmt.Sprintf("#%d", q.Number))
		}
		left = []cell{p.b(" Merge stack ", p.accent), p.b(m.repoName(pr.Repo)+" "+strings.Join(nums, " → "), p.fg),
			p.c(fmt.Sprintf("  %d PRs, all or nothing", len(m.stackUp)), p.dim)}
		right = []cell{p.b("y", p.green), p.c(" merge   ", p.dim), p.b("n", p.red), p.c(" cancel ", p.dim)}
	case m.confirm != nil:
		pr := m.confirm
		left = []cell{p.b(" Merge ", p.accent), p.b(fmt.Sprintf("%s #%d", m.repoName(pr.Repo), pr.Number), p.fg), p.c("  "+pr.Title, p.dim)}
		right = []cell{p.b("y", p.green), p.c(" merge   ", p.dim), p.b("n", p.red), p.c(" cancel ", p.dim)}
	case m.readyAsk != nil:
		pr := m.readyAsk
		left = []cell{p.b(" Ready for review ", p.accent), p.b(fmt.Sprintf("%s #%d", m.repoName(pr.Repo), pr.Number), p.fg), p.c("  "+pr.Title, p.dim)}
		right = []cell{p.b("y", p.green), p.c(" ready   ", p.dim), p.b("n", p.red), p.c(" cancel ", p.dim)}
	case m.readying != nil:
		left = []cell{{text: " " + m.spin.View() + " "}, p.c(fmt.Sprintf("Marking %s #%d ready for review", m.repoName(m.readying.Repo), m.readying.Number), p.fg)}
	case m.merging != nil:
		what := fmt.Sprintf("Merging %s #%d", m.repoName(m.merging.Repo), m.merging.Number)
		if m.mergingN > 1 {
			what = fmt.Sprintf("Merging %s stack up to #%d (%d PRs)", m.repoName(m.merging.Repo), m.merging.Number, m.mergingN)
		}
		left = []cell{{text: " " + m.spin.View() + " "}, p.c(what, p.fg)}
	case m.done != "":
		left = []cell{p.b(" ✓ ", p.green), p.c(m.done, p.fg)}
		right = []cell{p.c("any key to dismiss ", p.dim)}
		bg = p.okBg
	default:
		return ""
	}
	// Keep the keys on screen when the title is long.
	room := w - 2 - widthOf(right) - 1
	l := ansi.Truncate(render(left, room, bg), room, "…")
	gap := strings.Repeat(" ", max(1, w-2-ansi.StringWidth(l)-widthOf(right)))
	return " " + l + render([]cell{{text: gap}}, len(gap), bg) + render(right, widthOf(right), bg)
}

// mergeErrBox is the red box shown when GitHub won't merge.
func (m model) mergeErrBox(base string) string {
	p, f := m.pal, m.mergeErr
	w := min(68, m.width-4)
	inner := w - 4
	red := lipgloss.NewStyle().Foreground(p.red)
	edge := func(cells []cell) string {
		return red.Render("│ ") + ansi.Truncate(render(cells, inner, nil), inner, "…") + strings.Repeat(" ", max(0, inner-widthOf(cells))) + red.Render(" │")
	}
	title := " " + f.title + " "
	box := []string{red.Render("╭─") + red.Bold(true).Render(title) + red.Render(strings.Repeat("─", max(0, w-3-len(title)))+"╮"), edge(nil)}
	box = append(box, edge([]cell{p.c(fmt.Sprintf("%s #%d", f.pr.Repo, f.pr.Number), p.dim)}))
	box = append(box, edge([]cell{p.b(f.pr.Title, p.fg)}), edge(nil))
	for _, l := range strings.Split(ansi.Wrap(f.reason, inner, ""), "\n") {
		box = append(box, edge([]cell{p.c(l, p.fg)}))
	}
	box = append(box, edge(nil), edge([]cell{p.b("enter", p.fg), p.c(" open on GitHub   ", p.dim), p.b("esc", p.fg), p.c(" close", p.dim)}),
		red.Render("╰"+strings.Repeat("─", w-2)+"╯"))
	top := max(0, (m.height-len(box))/2)
	return m.fadeBehind(base, box, (m.width-w)/2, w, top)
}

func (m model) mergeErrKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter", "o":
		_ = exec.Command("open", m.mergeErr.pr.URL).Start()
		m.mergeErr = nil
	case "esc", "q", "space", " ":
		m.mergeErr = nil
	}
	return m, nil
}

// canMerge says whether m can merge pr, and for a stacked PR returns the
// stack's PRs from the bottom up to it, which merge together. Every one of
// them has to be approved.
func (m model) canMerge(pr radar.PR) ([]radar.PR, bool) {
	ok := func(p radar.PR) bool { return p.Group == radar.Approved && !p.Draft }
	if pr.StackKey() == "" || m.snap == nil {
		return nil, ok(pr)
	}
	below := radar.StackBelow(m.withoutGone(m.snap.Mine), pr)
	for _, p := range below {
		if !ok(p) {
			return nil, false
		}
	}
	return below, len(below) > 0
}

func (m model) mergeable(pr radar.PR) bool {
	_, ok := m.canMerge(pr)
	return ok
}

func merge(pr radar.PR, stack []radar.PR) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		if pr.StackKey() == "" {
			method, err := src.merge(ctx, pr.Repo, pr.Number)
			return mergedMsg{pr: pr, method: method, err: err}
		}
		return mergedMsg{pr: pr, stack: stack, err: src.mergeStack(ctx, pr)}
	}
}

// mergeStack merges a stack up to pr in one go, using the gh stack extension.
func mergeStack(ctx context.Context, pr radar.PR) error {
	cmd := exec.CommandContext(ctx, "gh", "stack", "merge", fmt.Sprint(pr.Number), "--yes")
	cmd.Env = append(os.Environ(), "GH_REPO="+pr.Repo)
	cmd.Dir = os.TempDir() // away from any local checkout, so GH_REPO decides
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("the stack merge took too long; check it on GitHub")
		}
		if strings.Contains(out.String(), "unknown command") {
			return fmt.Errorf("merging a stack needs the gh stack extension: gh extension install github/gh-stack")
		}
		var lines []string
		for _, l := range strings.Split(ansi.Strip(out.String()), "\n") {
			if l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "✗")); l != "" {
				lines = append(lines, l)
			}
		}
		if len(lines) == 0 {
			return err
		}
		return fmt.Errorf("%s", strings.Join(lines, "\n"))
	}
	return nil
}

// stackMark links a stack's rows in the list: ┌ for the first one shown,
// ├ in the middle, └ for the last, then the PR's place in the stack.
func stackMark(rows []radar.PR, i int) string {
	pr := rows[i]
	k := pr.StackKey()
	if k == "" {
		return ""
	}
	prev := i > 0 && rows[i-1].StackKey() == k
	next := i < len(rows)-1 && rows[i+1].StackKey() == k
	glyph := "├"
	switch {
	case !prev && !next:
		glyph = "▪"
	case !prev:
		glyph = "┌"
	case !next:
		glyph = "└"
	}
	return fmt.Sprintf("%s %d/%d ", glyph, pr.Stack.Pos, pr.Stack.Size)
}

func markReady(pr radar.PR) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		return readyMsg{pr, src.markReady(ctx, pr.Repo, pr.Number)}
	}
}

// gotReady shows the PR as out of draft straight away; the next check
// confirms it.
func (m *model) gotReady(msg readyMsg) tea.Cmd {
	m.readying = nil
	if msg.err != nil {
		m.mergeErr = &mergeFail{msg.pr, "Couldn't mark ready", mergeProblem(msg.err)}
		return nil
	}
	group := msg.pr.Group
	if m.snap != nil {
		for i, p := range m.snap.Mine {
			if p.Key() == msg.pr.Key() {
				m.snap.Mine[i].Draft = false
				group = p.Group
			}
		}
		m.applyFilters()
	}
	m.done = fmt.Sprintf("%s #%d is ready for review", m.repoName(msg.pr.Repo), msg.pr.Number)
	if group == radar.NoReview {
		m.done += ", press a to assign reviewer"
	}
	return nil
}
