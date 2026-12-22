// Package check runs one quiet check for do-things and prints its results as
// lines do-things understands:
//
//	::count <n> <label>        a count shown next to the item
//	::badge <n>                the number for the menu bar icon
//	::notify <title> | <body> | <url>
//
// The last line is a plain summary.
package check

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/RR-T/gh-radar/internal/github"
	"github.com/RR-T/gh-radar/internal/radar"
	"github.com/RR-T/gh-radar/internal/store"
)

// Run does one check and writes its lines to w.
func Run(ctx context.Context, w io.Writer) error {
	cfg, err := store.LoadConfig()
	if err != nil {
		return fmt.Errorf("reading settings: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	snap, err := github.FetchPRs(ctx)
	if err != nil {
		_ = store.UpdateState(func(s *store.State) { s.LastError = err.Error() })
		if err == github.ErrAuth {
			return fmt.Errorf("not signed in to GitHub: run gh auth login")
		}
		return err
	}

	state, _ := store.LoadState()
	f := cfg.Filters()
	cur := radar.Apply(snap, f)
	var events []radar.Event
	if state.Notified != nil {
		prev := radar.Apply(*state.Notified, f)
		events = radar.Diff(&prev, state.Notified.At, cur)
	}

	if err := store.UpdateState(func(s *store.State) {
		s.Latest, s.Notified, s.LastError = &snap, &snap, ""
	}); err != nil {
		return fmt.Errorf("saving results: %w", err)
	}

	Print(w, cur, events, cfg.Notify)
	return nil
}

// Print writes the do-things lines for a view and its events.
func Print(w io.Writer, v radar.View, events []radar.Event, n store.Notify) {
	counts := []struct {
		n     int
		label string
	}{
		{len(v.Review), "to review"},
		{v.Count(radar.Dismiss), "review to dismiss"},
		{v.Count(radar.Changes), "changes requested"},
		{v.Count(radar.Handover), "with a new reviewer"},
		{v.Count(radar.Approved), "approved"},
		{v.Count(radar.Awaiting), "awaiting review"},
		{v.Count(radar.NoReview), "no reviewer"},
	}
	var summary []string
	for _, c := range counts {
		fmt.Fprintf(w, "::count %d %s\n", c.n, c.label)
		if c.n > 0 {
			summary = append(summary, fmt.Sprintf("%d %s", c.n, c.label))
		}
	}
	fmt.Fprintf(w, "::badge %d\n", v.WaitingOnMe())
	for _, e := range events {
		if n.Allows(e.Kind) {
			title, body := Message(e)
			fmt.Fprintf(w, "::notify %s | %s | %s\n", clean(title), clean(body), e.PR.URL)
		}
	}
	if len(summary) == 0 {
		fmt.Fprintln(w, "Nothing open")
		return
	}
	fmt.Fprintln(w, strings.Join(summary, ", "))
}

// Message is the notification text for an event.
func Message(e radar.Event) (title, body string) {
	p := e.PR
	ref := fmt.Sprintf("%s #%d: %s", p.Repo, p.Number, p.Title)
	switch e.Kind {
	case radar.ReviewRequested:
		return "Review requested by " + p.Author, ref
	case radar.AskedAgain:
		return p.Author + " asked you to review again", ref
	case radar.GotApproved:
		if p.Group == radar.Dismiss {
			return p.Next + " approved, dismiss the old changes request", ref
		}
		return "PR approved", ref
	case radar.GotChanges:
		return "Changes requested", ref
	case radar.CIFailing:
		return "CI is failing", ref
	}
	return "PR update", ref
}

// clean keeps a field from breaking the " | " separated line.
func clean(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.ReplaceAll(s, " | ", " / ")
}
