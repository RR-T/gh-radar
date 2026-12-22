package radar

import "time"

// EventKind is something worth a notification.
type EventKind string

const (
	ReviewRequested EventKind = "review"   // someone asked me to review
	AskedAgain      EventKind = "again"    // someone asked me to review again
	GotApproved     EventKind = "approved" // one of my PRs was approved
	GotChanges      EventKind = "changes"  // changes were requested on one of mine
	CIFailing       EventKind = "ci"       // CI started failing on one of mine
)

// Event is one change between two checks.
type Event struct {
	Kind EventKind
	PR   PR
}

// lag allows for GitHub search taking a little while to catch up, so a request
// made just before the last check still counts as new.
const lag = 15 * time.Minute

// Diff lists what changed between the last check and this one. With no last
// check it returns nothing, so the first run never floods you.
//
// A review request only counts if it was made since the last check. That way
// ticking a new repo in settings doesn't notify you about old requests there.
func Diff(prev *View, prevAt time.Time, cur View) []Event {
	if prev == nil {
		return nil
	}
	var out []Event

	before := map[string]PR{}
	for _, p := range prev.Review {
		before[p.Key()] = p
	}
	for _, p := range cur.Review {
		old, ok := before[p.Key()]
		recent := p.Since.After(prevAt.Add(-lag))
		switch {
		case !ok && recent && p.Again:
			out = append(out, Event{AskedAgain, p})
		case !ok && recent:
			out = append(out, Event{ReviewRequested, p})
		case ok && p.Since.After(old.Since):
			out = append(out, Event{AskedAgain, p})
		}
	}

	mine := map[string]PR{}
	for _, p := range prev.Mine {
		mine[p.Key()] = p
	}
	for _, p := range cur.Mine {
		old, ok := mine[p.Key()]
		if !ok || old.Group != p.Group {
			switch p.Group {
			case Approved, Dismiss:
				out = append(out, Event{GotApproved, p})
			case Changes:
				out = append(out, Event{GotChanges, p})
			}
		}
		if ok && p.CI == CIFail && old.CI != CIFail {
			out = append(out, Event{CIFailing, p})
		}
	}
	return out
}
