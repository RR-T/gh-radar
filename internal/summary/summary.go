// Package summary asks Claude for a short summary of a PR, and keeps the
// answers so the same version of a PR is only summarised once.
package summary

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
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

// Key names one version of a PR and its discussion, so new commits, reviews,
// comments or resolved threads all get a fresh summary.
func Key(repo string, number int, d github.Detail, changes bool) string {
	h := fnv.New64a()
	h.Write([]byte(discussion(d)))
	k := fmt.Sprintf("%s#%d@%s+talk:%x", repo, number, d.HeadSHA, h.Sum64())
	if changes {
		k += "+changes"
	}
	return k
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
reviewer should watch out for.
Then, only if the discussion below has something worth knowing (an open question, a point
still being argued, a concern nobody has answered, or where things stand after the latest
comments), add a blank line and up to 3 points about it, one per line, starting with "- ".
Focus on the most recent comments, say who raised each point, and leave out praise, anything
already resolved, and routine output from bots. If there is nothing worth knowing, write no points.
No preamble, no headings, no markdown other than the "- " at the start of each point.
Never use em dashes or en dashes.`

const changesInstructions = `Reviewers have asked for changes on this pull request. Help its author
see quickly what they need to do.
First write one short sentence of plain English saying what the PR does.
Then a blank line, then each thing the reviewers want changed, one per line, starting with "- ".
Merge points that say the same thing, leave out praise, anything already resolved and routine
output from bots, and mention the file when it helps. Later comments can settle or replace
earlier asks, so go by where the discussion ended up. Keep each point to one short sentence.
No preamble, no headings, no markdown other than the "- " at the start of each point.
Never use em dashes or en dashes.`

// Write asks Claude for a summary and saves it. With changes set, it says
// briefly what the PR does and then what the reviewers want changed.
func Write(ctx context.Context, repo string, number int, title string, d github.Detail, changes bool) (string, error) {
	key := Key(repo, number, d, changes)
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
	if changes {
		in.WriteString(changesInstructions)
	} else {
		in.WriteString(instructions)
	}
	in.WriteString("\n\n" + discussion(d))
	fmt.Fprintf(&in, "\n\nTitle: %s\nRepo: %s\nSize: +%d -%d in %d files\n\nDescription:\n%s\n\nCommits:\n%s\n\nDiff:\n%s\n",
		title, repo, d.Additions, d.Deletions, d.ChangedFiles, orNone(d.Body), strings.Join(commits, "\n"), diff)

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
	text := tidy(out.String())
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

// talkLimit is how many of the latest reviews and comments Claude sees, and
// bodyLimit how much of each.
const (
	talkLimit = 30
	bodyLimit = 800
)

// discussion lists the latest reviews, open line comments and conversation
// comments, oldest first, with their times so Claude can tell what came last.
func discussion(d github.Detail) string {
	type item struct {
		at   time.Time
		text string
	}
	var items []item
	add := func(at time.Time, where, author, label, body string) {
		body = strings.Join(strings.Fields(body), " ")
		if len(body) > bodyLimit {
			body = body[:bodyLimit] + "..."
		}
		items = append(items, item{at, fmt.Sprintf("- %s %s%s (%s): %s", at.Format("2006-01-02 15:04"), where, author, label, body)})
	}
	for _, r := range d.Reviews {
		if r.State == "PENDING" || (r.State == "COMMENTED" && r.Body == "") {
			continue
		}
		add(r.At, "", r.Author, "review, "+strings.ToLower(strings.ReplaceAll(r.State, "_", " ")), orNone(r.Body))
	}
	for _, t := range d.Threads {
		if t.Resolved {
			continue
		}
		for _, c := range t.Comments {
			add(c.At, fmt.Sprintf("%s:%d, ", t.Path, t.Line), c.Author, "open line comment", c.Body)
		}
	}
	for _, c := range d.Comments {
		add(c.At, "", c.Author, "comment", c.Body)
	}
	if len(items) == 0 {
		return "Discussion: (none)\n"
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].at.Before(items[j].at) })
	var b strings.Builder
	b.WriteString("Discussion, oldest first:\n")
	if len(items) > talkLimit {
		fmt.Fprintf(&b, "(%d earlier items left out)\n", len(items)-talkLimit)
		items = items[len(items)-talkLimit:]
	}
	for _, it := range items {
		b.WriteString(it.text + "\n")
	}
	return b.String()
}

// tidy trims each line and keeps at most one blank line between paragraphs.
func tidy(s string) string {
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		l = strings.Join(strings.Fields(l), " ")
		if l == "" && (len(out) == 0 || out[len(out)-1] == "") {
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}
