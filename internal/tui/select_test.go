package tui

import (
	"testing"
	"time"

	"github.com/RR-T/gh-pr-radar/internal/radar"
)

func TestSelectionFollowsPR(t *testing.T) {
	now := time.Now()
	pr := func(n int, g radar.Group, h int) radar.PR {
		return radar.PR{Repo: "o/r", Number: n, Group: g, Since: now.Add(-time.Duration(h) * time.Hour)}
	}
	m := model{snap: &radar.Snapshot{Mine: []radar.PR{
		pr(1, radar.Approved, 1), pr(2, radar.Approved, 2), pr(3, radar.Approved, 3),
	}}}
	m.applyFilters()
	m.cursor[1] = 1 // #2

	// A refresh moves #1 to a later group, so #2 is now first.
	m.snap.Mine[0].Group = radar.Awaiting
	m.applyFilters()
	if got := m.view.Mine[m.cursor[1]].Number; got != 2 {
		t.Fatalf("after reorder, selected #%d, want #2", got)
	}

	// Merging #2 removes it: the selection stays in place, on the next one down.
	m.gone = map[string]time.Time{prKey(m.view.Mine[m.cursor[1]]): now}
	m.applyFilters()
	if got := m.view.Mine[m.cursor[1]].Number; got != 3 {
		t.Fatalf("after merge, selected #%d, want #3", got)
	}
}
