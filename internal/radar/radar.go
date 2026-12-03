// Package radar holds the rules for sorting PRs into groups and spotting what
// changed between two checks. It does no network or file work, so it is easy
// to test.
package radar

import (
	"sort"
	"strconv"
	"time"
)

// Group is where one of my own PRs sits.
type Group string

const (
	Changes  Group = "changes"  // someone asked for changes
	Approved Group = "approved" // approved, nothing still asking for changes
	Awaiting Group = "awaiting" // a reviewer was asked but hasn't answered
	NoReview Group = "none"     // nobody has been asked
)

// GroupOrder is the order groups are shown and ranked in.
var GroupOrder = []Group{Changes, Approved, Awaiting, NoReview}

// CI is the combined state of a PR's checks.
type CI string

const (
	CIPass    CI = "pass"
	CIFail    CI = "fail"
	CIPending CI = "pending"
	CINone    CI = "none"
)

// PR is one pull request, already classified.
type PR struct {
	Repo      string    `json:"repo"`
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	Author    string    `json:"author"`
	Draft     bool      `json:"draft"`
	CI        CI        `json:"ci"`
	Since     time.Time `json:"since"` // what the age column counts from
	Group     Group     `json:"group,omitempty"`
	Reviewers []string  `json:"reviewers,omitempty"` // my PRs: who is or was asked
	Again     bool      `json:"again,omitempty"`     // review list: author asked me again
}

// Key identifies a PR across checks.
func (p PR) Key() string { return p.Repo + "#" + strconv.Itoa(p.Number) }

// Review is one submitted review.
type Review struct {
	Login string
	State string // APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED
	At    time.Time
}

// Request is one "review requested" event from the PR timeline.
type Request struct {
	Login string
	At    time.Time
}

// Raw is a PR as fetched, before any rules are applied.
type Raw struct {
	Repo      string
	Number    int
	Title     string
	URL       string
	Author    string
	Draft     bool
	CreatedAt time.Time
	Pending   []string // people with an open review request (teams left out)
	Requests  []Request
	Reviews   []Review
	CIState   string // GitHub's statusCheckRollup state, or empty
}

// Snapshot is everything one check found, before filtering.
type Snapshot struct {
	At     time.Time `json:"at"`
	Me     string    `json:"me"`
	Review []PR      `json:"review"` // PRs where I'm personally asked to review
	Mine   []PR      `json:"mine"`   // my own open PRs
}

func ciOf(state string) CI {
	switch state {
	case "SUCCESS":
		return CIPass
	case "FAILURE", "ERROR":
		return CIFail
	case "PENDING", "EXPECTED":
		return CIPending
	}
	return CINone
}

func base(r Raw) PR {
	return PR{Repo: r.Repo, Number: r.Number, Title: r.Title, URL: r.URL, Author: r.Author, Draft: r.Draft, CI: ciOf(r.CIState), Since: r.CreatedAt}
}

// ClassifyReview turns a PR I've been asked to review into a row.
// Since is when I was last asked. Again is true when I had already reviewed
// before that, which means the author asked me to look again.
func ClassifyReview(r Raw, me string) PR {
	p := base(r)
	for _, q := range r.Requests {
		if q.Login == me && q.At.After(p.Since) {
			p.Since = q.At
		}
	}
	for _, v := range r.Reviews {
		if v.Login == me && v.At.Before(p.Since) {
			p.Again = true
		}
	}
	return p
}

// ClassifyMine puts one of my PRs in a group, checked in order:
// changes requested, approved, awaiting review, no reviewer.
// A reviewer the author has asked again counts as waiting, whatever they said
// before.
func ClassifyMine(r Raw) PR {
	p := base(r)
	pending := map[string]bool{}
	for _, l := range r.Pending {
		pending[l] = true
	}

	reviews := append([]Review(nil), r.Reviews...)
	sort.SliceStable(reviews, func(i, j int) bool { return reviews[i].At.Before(reviews[j].At) })
	type opinion struct {
		state string
		at    time.Time
	}
	opinions := map[string]opinion{}
	seen := map[string]bool{}
	var lastReview time.Time
	for _, v := range reviews {
		if v.Login == "" || v.Login == r.Author {
			continue
		}
		seen[v.Login] = true
		lastReview = v.At
		switch v.State {
		case "APPROVED", "CHANGES_REQUESTED":
			opinions[v.Login] = opinion{v.State, v.At}
		case "DISMISSED":
			delete(opinions, v.Login)
		}
	}
	for l := range pending {
		delete(opinions, l)
	}

	latest := func(state string) (time.Time, bool) {
		var t time.Time
		found := false
		for _, o := range opinions {
			if o.state == state {
				found = true
				if o.at.After(t) {
					t = o.at
				}
			}
		}
		return t, found
	}

	switch {
	case has(latest("CHANGES_REQUESTED")):
		p.Group, p.Since = Changes, first(latest("CHANGES_REQUESTED"))
	case has(latest("APPROVED")):
		p.Group, p.Since = Approved, first(latest("APPROVED"))
	case len(pending) > 0:
		p.Group = Awaiting
		for _, q := range r.Requests {
			if pending[q.Login] && q.At.After(p.Since) {
				p.Since = q.At
			}
		}
	case len(seen) > 0:
		// Only comments so far: still waiting on a proper review.
		p.Group, p.Since = Awaiting, lastReview
	default:
		p.Group = NoReview
	}

	names := map[string]bool{}
	for _, l := range r.Pending {
		names[l] = true
	}
	for l := range seen {
		names[l] = true
	}
	for l := range names {
		p.Reviewers = append(p.Reviewers, l)
	}
	sort.Strings(p.Reviewers)
	return p
}

// Filters decide what the screens and the background check show.
type Filters struct {
	Watched    []string // repos whose review requests to show; nil means all
	ShowDrafts bool
}

// View is a snapshot after filtering, ready to show.
type View struct {
	Review       []PR
	Mine         []PR
	HiddenDrafts int
}

// Apply filters and sorts a snapshot. Review requests are limited to watched
// repos; my own PRs show from every repo.
func Apply(s Snapshot, f Filters) View {
	var v View
	watched := map[string]bool{}
	for _, r := range f.Watched {
		watched[r] = true
	}
	for _, p := range s.Review {
		if p.Draft || (f.Watched != nil && !watched[p.Repo]) {
			continue
		}
		v.Review = append(v.Review, p)
	}
	for _, p := range s.Mine {
		if p.Draft && !f.ShowDrafts {
			v.HiddenDrafts++
			continue
		}
		v.Mine = append(v.Mine, p)
	}
	sort.SliceStable(v.Review, func(i, j int) bool { return v.Review[i].Since.After(v.Review[j].Since) })
	rank := map[Group]int{}
	for i, g := range GroupOrder {
		rank[g] = i
	}
	sort.SliceStable(v.Mine, func(i, j int) bool {
		a, b := v.Mine[i], v.Mine[j]
		if rank[a.Group] != rank[b.Group] {
			return rank[a.Group] < rank[b.Group]
		}
		return a.Since.After(b.Since)
	})
	return v
}

// Count returns how many of my PRs are in a group.
func (v View) Count(g Group) int {
	n := 0
	for _, p := range v.Mine {
		if p.Group == g {
			n++
		}
	}
	return n
}

// WaitingOnMe is the number for the menu bar: PRs to review plus my PRs with
// changes requested.
func (v View) WaitingOnMe() int { return len(v.Review) + v.Count(Changes) }

func has(_ time.Time, ok bool) bool       { return ok }
func first(t time.Time, _ bool) time.Time { return t }
