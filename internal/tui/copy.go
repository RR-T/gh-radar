package tui

import (
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/RR-T/gh-pr-radar/internal/radar"
)

// copyBranch puts a PR's branch name on the clipboard and says so in the
// bottom bar. It uses pbcopy where there is one, and otherwise asks the
// terminal to do it.
func (m *model) copyBranch(pr radar.PR) tea.Cmd {
	if pr.Branch == "" {
		m.done = "No branch name yet, press r to refresh"
		return nil
	}
	m.done = "Copied " + pr.Branch
	if _, err := exec.LookPath("pbcopy"); err == nil {
		cmd := exec.Command("pbcopy")
		cmd.Stdin = strings.NewReader(pr.Branch)
		if cmd.Run() == nil {
			return nil
		}
	}
	return tea.SetClipboard(pr.Branch)
}
