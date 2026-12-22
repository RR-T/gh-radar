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
	Dismiss  Group = "dismiss"  // someone else approved after a changes request, which now needs dismissing
	Changes  Group = "changes"  // someone asked for changes
	Handover Group = "handover" // changes requested, and someone else has since been asked to review
	Approved Group = "approved" // approved, nothing still asking for changes
	Awaiting Group = "awaiting" // a reviewer was asked but hasn't answered
	NoReview Group = "none"     // nobody has been asked
)

// GroupOrder is the order groups are shown and ranked in.
var GroupOrder = []Group{Dismiss, Changes, Handover, Approved, Awaiting, NoReview}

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
	Branch    string    `json:"branch,omitempty"`
	CI        CI        `json:"ci"`
	Since     time.Time `json:"since"` // what the age column counts from
	Group     Group     `json:"group,omitempty"`
	Reviewers []string  `json:"reviewers,omitempty"` // my PRs: who is or was asked
	Blockers  []string  `json:"blockers,omitempty"`  // my PRs: whose changes request still stands
	Next      string    `json:"next,omitempty"`      // Dismiss: who approved since; Handover: who was asked since
	Again     bool      `json:"again,omitempty"`     // review list: author asked me again
	Stack     Stack     `json:"stack,omitempty"`
}

// Stack is where a PR sits in a GitHub stack. Number is 0 when it isn't in one.
type Stack struct {
	Number int `json:"number,omitempty"` // the stack's number in its repo
	Pos    int `json:"pos,omitempty"`    // 1 sits on the base branch, 2 on top of 1, and so on
	Size   int `json:"size,omitempty"`
}

// StackKey names a PR's stack, or is empty when it isn't in one.
func (p PR) StackKey() string {
	if p.Stack.Number == 0 {
		return ""
	}
	return p.Repo + "@" + strconv.Itoa(p.Stack.Number)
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
	Branch    string
	CreatedAt time.Time
	Pending   []string // people with an open review request (teams left out)
	Requests  []Request
	Reviews   []Review
	CIState   string // GitHub's statusCheckRollup state, or empty
	Stack     Stack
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
	return PR{Repo: r.Repo, Number: r.Number, Title: r.Title, URL: r.URL, Author: r.Author, Draft: r.Draft, Branch: r.Branch, CI: ciOf(r.CIState), Since: r.CreatedAt, Stack: r.Stack}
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
// before. A changes request is softened when, after it, someone else approved
// (Dismiss: the old review needs dismissing) or someone else was asked and
// hasn't answered yet (Handover).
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

	changesAt, blocked := latest("CHANGES_REQUESTED")
	if blocked {
		for l, o := range opinions {
			if o.state == "CHANGES_REQUESTED" {
				p.Blockers = append(p.Blockers, l)
			}
		}
		sort.Strings(p.Blockers)
	}

	switch {
	case blocked:
		p.Group, p.Since = Changes, changesAt
		for l, o := range opinions {
			if o.state == "APPROVED" && o.at.After(changesAt) && (p.Group != Dismiss || o.at.After(p.Since)) {
				p.Group, p.Since, p.Next = Dismiss, o.at, l
			}
		}
		if p.Group == Dismiss {
			break
		}
		for _, q := range r.Requests {
			if pending[q.Login] && q.At.After(changesAt) && (p.Group != Handover || q.At.After(p.Since)) {
				p.Group, p.Since, p.Next = Handover, q.At, q.Login
			}
		}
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

// Apply filters and sorts a snapshot. Both lists are limited to watched repos
// (nil means every repo).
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
		if f.Watched != nil && !watched[p.Repo] {
			continue
		}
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
	v.Review, v.Mine = keepStacksTogether(v.Review), keepStacksTogether(v.Mine)
	return v
}

// keepStacksTogether moves each stack's PRs up to where its first one sits,
// bottom of the stack first.
func keepStacksTogether(prs []PR) []PR {
	stacks := map[string][]PR{}
	for _, p := range prs {
		if k := p.StackKey(); k != "" {
			stacks[k] = append(stacks[k], p)
		}
	}
	if len(stacks) == 0 {
		return prs
	}
	out := make([]PR, 0, len(prs))
	done := map[string]bool{}
	for _, p := range prs {
		k := p.StackKey()
		switch {
		case k == "":
			out = append(out, p)
		case !done[k]:
			done[k] = true
			members := stacks[k]
			sort.SliceStable(members, func(i, j int) bool { return members[i].Stack.Pos < members[j].Stack.Pos })
			out = append(out, members...)
		}
	}
	return out
}

// StackBelow returns the PRs in pr's stack from the bottom up to and
// including pr, as far as they are in prs.
func StackBelow(prs []PR, pr PR) []PR {
	var out []PR
	for _, p := range prs {
		if k := pr.StackKey(); k != "" && p.StackKey() == k && p.Stack.Pos <= pr.Stack.Pos {
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Stack.Pos < out[j].Stack.Pos })
	return out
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
// changes requested or an old review to dismiss.
func (v View) WaitingOnMe() int { return len(v.Review) + v.Count(Changes) + v.Count(Dismiss) }

func has(_ time.Time, ok bool) bool       { return ok }
func first(t time.Time, _ bool) time.Time { return t }
