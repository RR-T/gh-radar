package tui

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// palette holds the fixed colours. Normal text uses the terminal's own
// colour, so it suits whatever theme Ghostty is using.
type palette struct {
	fg, dim, faint, line, accent, pink, green, red, amber, pillBg, pillFg, selBg, warnBg, okBg color.Color
}

func newPalette(dark bool) palette {
	c := lipgloss.Color
	if dark {
		return palette{lipgloss.NoColor{}, c("#8d8d99"), c("#4a4b55"), c("#33343d"), c("#a48cff"), c("#ee6ff8"),
			c("#3fcf8e"), c("#ff6b78"), c("#e8b64c"), c("#5f5fd7"), c("#ffffd7"), c("#2a2450"), c("#3a1d24"), c("#16301f")}
	}
	return palette{lipgloss.NoColor{}, c("#5e5e6a"), c("#b4b4be"), c("#dcdce2"), c("#6236d8"), c("#a8219a"),
		c("#0d7a4e"), c("#c02838"), c("#8a5700"), c("#5f5fd7"), c("#ffffff"), c("#ebe5ff"), c("#fde8eb"), c("#e3f5ea")}
}

// cell is a piece of text in one style. A row is a list of cells, which lets
// a selected row get one background all the way across.
type cell struct {
	text  string
	style lipgloss.Style
}

func (p palette) c(text string, fg color.Color) cell {
	return cell{text, lipgloss.NewStyle().Foreground(fg)}
}

func (p palette) b(text string, fg color.Color) cell {
	return cell{text, lipgloss.NewStyle().Foreground(fg).Bold(true)}
}

func widthOf(cells []cell) int {
	n := 0
	for _, c := range cells {
		n += lipgloss.Width(c.text)
	}
	return n
}

// render joins cells. With bg set, every cell and the padding up to width get
// that background.
func render(cells []cell, width int, bg color.Color) string {
	var sb strings.Builder
	for _, c := range cells {
		st := c.style
		if bg != nil {
			st = st.Background(bg)
		}
		sb.WriteString(st.Render(c.text))
	}
	if bg != nil {
		if pad := width - widthOf(cells); pad > 0 {
			sb.WriteString(lipgloss.NewStyle().Background(bg).Render(strings.Repeat(" ", pad)))
		}
	}
	return sb.String()
}

// fit cuts text to n columns with an ellipsis, or pads it to n.
func fit(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if lipgloss.Width(s) > n {
		s = ansi.Truncate(s, n, "…")
	}
	return s + strings.Repeat(" ", max(0, n-lipgloss.Width(s)))
}

// rfit right-aligns text in n columns.
func rfit(s string, n int) string {
	return strings.Repeat(" ", max(0, n-lipgloss.Width(s))) + s
}

// spread puts left and right cells at either end of a line.
func spread(left, right []cell, width int) []cell {
	gap := max(1, width-widthOf(left)-widthOf(right))
	return append(append(left, cell{text: strings.Repeat(" ", gap)}), right...)
}

// center puts cells in the middle of a line.
func center(cells []cell, width int) []cell {
	pad := max(0, (width-widthOf(cells))/2)
	return append([]cell{{text: strings.Repeat(" ", pad)}}, cells...)
}

// ago is a short age like 5m, 3h or 2d.
func ago(t time.Time, now time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 14*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case d < 60*24*time.Hour:
		return fmt.Sprintf("%dw", int(d.Hours()/24/7))
	}
	return fmt.Sprintf("%dmo", int(d.Hours()/24/30))
}

type key struct{ k, desc string }

func (p palette) footer(keys []key, width int) string {
	// When the keys don't fit, drop the ones everyone already knows first.
	for _, obvious := range []string{"↑/↓", "tab", "r"} {
		if footerWidth(keys) <= width {
			break
		}
		for i, k := range keys {
			if k.k == obvious {
				keys = append(keys[:i:i], keys[i+1:]...)
				break
			}
		}
	}
	cells := []cell{{text: "  "}}
	for i, k := range keys {
		if i > 0 {
			cells = append(cells, p.c(" • ", p.faint))
		}
		cells = append(cells, p.b(k.k, p.dim), p.c(" "+k.desc, p.dim))
	}
	return ansi.Truncate(render(cells, width, nil), width, "…")
}

// footerWidth is how wide footer draws keys.
func footerWidth(keys []key) int {
	w := 2
	for i, k := range keys {
		if i > 0 {
			w += 3
		}
		w += ansi.StringWidth(k.k) + 1 + ansi.StringWidth(k.desc)
	}
	return w
}

func (p palette) header(left []cell, right []cell, width int) string {
	// The radar comes from the icon set Ghostty ships with. Ghostty draws an
	// icon two cells wide when a space follows it, so it shows larger.
	l := append([]cell{{text: "  "}, {text: "\U000F0437", style: lipgloss.NewStyle().Foreground(p.accent)}, {text: "   "}, {text: " pr-radar ", style: lipgloss.NewStyle().Bold(true).Foreground(p.pillFg).Background(p.pillBg)}}, left...)
	return render(spread(l, append(right, cell{text: "  "}), width), width, nil)
}

type tab struct {
	label string
	count string
	on    bool
}

func (p palette) tabs(ts []tab, width int) []string {
	top := []cell{{text: "  "}}
	under := []cell{{text: "  "}}
	for i, t := range ts {
		if i > 0 {
			top = append(top, cell{text: "    "})
			under = append(under, p.c("────", p.line))
		}
		col := p.dim
		if t.on {
			col = p.accent
		}
		label := " " + t.label + " "
		if t.on {
			top = append(top, p.b(label, col))
		} else {
			top = append(top, p.c(label, col))
		}
		n := ""
		if t.count != "" {
			n = t.count + " "
			top = append(top, p.c(n, col))
		}
		w := lipgloss.Width(label + n)
		if t.on {
			under = append(under, p.c(strings.Repeat("━", w), p.accent))
		} else {
			under = append(under, p.c(strings.Repeat("─", w), p.line))
		}
	}
	under = append(under, p.c(strings.Repeat("─", max(0, width-2-widthOf(under))), p.line))
	return []string{render(top, width, nil), render(under, width, nil)}
}
