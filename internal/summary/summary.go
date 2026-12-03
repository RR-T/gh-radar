// Package summary asks Claude for a short summary of a PR, and keeps the
// answers so the same version of a PR is only summarised once.
package summary

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RR-T/pr-radar/internal/github"
)

const diffLimit = 40_000

var mu sync.Mutex

func cachePath() string {
	if d := os.Getenv("XDG_CACHE_HOME"); d != "" {
		return filepath.Join(d, "pr-radar", "summaries.json")
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".cache", "pr-radar", "summaries.json")
}

type entry struct {
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

func loadCache() map[string]entry {
	m := map[string]entry{}
	b, err := os.ReadFile(cachePath())
	if err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// Key names one version of a PR, so new commits get a fresh summary.
func Key(repo string, number int, headSHA string) string {
	return fmt.Sprintf("%s#%d@%s", repo, number, headSHA)
}

// Cached returns a saved summary for this version of the PR, if there is one.
func Cached(key string) (string, bool) {
	mu.Lock()
	defer mu.Unlock()
	e, ok := loadCache()[key]
	return e.Text, ok
}

func save(key, text string) {
	mu.Lock()
	defer mu.Unlock()
	m := loadCache()
	m[key] = entry{text, time.Now()}
	// Drop summaries nobody has looked at for a month.
	for k, e := range m {
		if time.Since(e.At) > 30*24*time.Hour {
			delete(m, k)
		}
	}
	b, _ := json.Marshal(m)
	_ = os.MkdirAll(filepath.Dir(cachePath()), 0o755)
	_ = os.WriteFile(cachePath(), b, 0o644)
}

const instructions = `Summarise this pull request for a teammate deciding whether to look at it now.
Write 2 or 3 short sentences of plain English: what it changes and why, and anything a
reviewer should watch out for. No preamble, no headings, no bullet points, no markdown.
Never use em dashes or en dashes.`

// Write asks Claude for a summary and saves it.
func Write(ctx context.Context, repo string, number int, title string, d github.Detail) (string, error) {
	key := Key(repo, number, d.HeadSHA)
	diff, err := github.FetchDiff(ctx, repo, number, diffLimit)
	if err != nil {
		diff = "(diff not available)"
	} else if len(diff) >= diffLimit {
		diff += "\n(diff cut short)"
	}

	var commits []string
	for _, c := range d.Commits {
		commits = append(commits, "- "+c.Headline)
	}
	var in bytes.Buffer
	fmt.Fprintf(&in, "%s\n\nTitle: %s\nRepo: %s\nSize: +%d -%d in %d files\n\nDescription:\n%s\n\nCommits:\n%s\n\nDiff:\n%s\n",
		instructions, title, repo, d.Additions, d.Deletions, d.ChangedFiles, orNone(d.Body), strings.Join(commits, "\n"), diff)

	cmd := exec.CommandContext(ctx, "claude", "-p", "--model", "haiku", "--tools", "", "--no-session-persistence")
	cmd.Stdin = &in
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("Claude took too long")
		}
		if _, lookErr := exec.LookPath("claude"); lookErr != nil {
			return "", fmt.Errorf("the claude command isn't installed")
		}
		return "", fmt.Errorf("Claude failed: %s", lastLine(stderr.String(), err))
	}
	text := strings.Join(strings.Fields(out.String()), " ")
	if text == "" {
		return "", fmt.Errorf("Claude returned nothing")
	}
	save(key, text)
	return text, nil
}

func orNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(none)"
	}
	return s
}

func lastLine(s string, err error) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
		return l
	}
	return err.Error()
}
