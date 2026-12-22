package radar

import (
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func at(h int) time.Time { return t0.Add(time.Duration(h) * time.Hour) }

func mine(r Raw) PR {
	r.Repo, r.Number, r.Author, r.CreatedAt = "org/api", 1, "me", t0
	return ClassifyMine(r)
}

func TestClassifyMineGroups(t *testing.T) {
	cases := []struct {
		name  string
		raw   Raw
		group Group
		since time.Time
	}{
		{"nobody asked", Raw{}, NoReview, t0},
		{"asked, no answer", Raw{Pending: []string{"sam"}, Requests: []Request{{"sam", at(1)}}}, Awaiting, at(1)},
		{"approved", Raw{Reviews: []Review{{"sam", "APPROVED", at(2)}}}, Approved, at(2)},
		{"changes requested", Raw{Reviews: []Review{{"sam", "CHANGES_REQUESTED", at(2)}}}, Changes, at(2)},
		{"later approval replaces own changes request", Raw{Reviews: []Review{
			{"sam", "CHANGES_REQUESTED", at(1)}, {"sam", "APPROVED", at(2)},
		}}, Approved, at(2)},
		{"a comment doesn't undo an approval", Raw{Reviews: []Review{
			{"sam", "APPROVED", at(1)}, {"sam", "COMMENTED", at(2)},
		}}, Approved, at(1)},
		{"dismissed review is forgotten", Raw{Reviews: []Review{
			{"sam", "CHANGES_REQUESTED", at(1)}, {"sam", "DISMISSED", at(2)},
		}}, Awaiting, at(2)},
		{"asked again after changes means waiting", Raw{
			Pending:  []string{"sam"},
			Requests: []Request{{"sam", at(1)}, {"sam", at(3)}},
			Reviews:  []Review{{"sam", "CHANGES_REQUESTED", at(2)}},
		}, Awaiting, at(3)},
		{"approval after someone else's changes request needs a dismiss", Raw{Reviews: []Review{
			{"sam", "CHANGES_REQUESTED", at(2)}, {"lee", "APPROVED", at(4)},
		}}, Dismiss, at(4)},
		{"a later changes request beats an earlier approval", Raw{Reviews: []Review{
			{"lee", "APPROVED", at(2)}, {"sam", "CHANGES_REQUESTED", at(3)},
		}}, Changes, at(3)},
		{"approval only counts after the latest changes request", Raw{Reviews: []Review{
			{"sam", "CHANGES_REQUESTED", at(1)}, {"lee", "APPROVED", at(2)}, {"kim", "CHANGES_REQUESTED", at(3)},
		}}, Changes, at(3)},
		{"someone new asked after changes", Raw{
			Pending:  []string{"lee"},
			Requests: []Request{{"sam", at(1)}, {"lee", at(3)}},
			Reviews:  []Review{{"sam", "CHANGES_REQUESTED", at(2)}},
		}, Handover, at(3)},
		{"someone asked before the changes request isn't a handover", Raw{
			Pending:  []string{"lee"},
			Requests: []Request{{"sam", at(1)}, {"lee", at(1)}},
			Reviews:  []Review{{"sam", "CHANGES_REQUESTED", at(2)}},
		}, Changes, at(2)},
		{"approval beats a pending handover", Raw{
			Pending:  []string{"kim"},
			Requests: []Request{{"lee", at(3)}, {"kim", at(3)}},
			Reviews:  []Review{{"sam", "CHANGES_REQUESTED", at(2)}, {"lee", "APPROVED", at(4)}},
		}, Dismiss, at(4)},
		{"only comments so far", Raw{Reviews: []Review{{"sam", "COMMENTED", at(2)}}}, Awaiting, at(2)},
		{"my own comments don't count", Raw{Reviews: []Review{{"me", "COMMENTED", at(2)}}}, NoReview, t0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := mine(c.raw)
			if p.Group != c.group {
				t.Fatalf("group = %s, want %s", p.Group, c.group)
			}
			if !p.Since.Equal(c.since) {
				t.Fatalf("since = %v, want %v", p.Since, c.since)
			}
		})
	}
}

func TestClassifyMineNames(t *testing.T) {
	p := mine(Raw{Reviews: []Review{{"sam", "CHANGES_REQUESTED", at(1)}, {"lee", "APPROVED", at(2)}}})
	if p.Next != "lee" || len(p.Blockers) != 1 || p.Blockers[0] != "sam" {
		t.Fatalf("next %q blockers %v", p.Next, p.Blockers)
	}
	p = mine(Raw{Pending: []string{"lee"}, Requests: []Request{{"lee", at(2)}}, Reviews: []Review{{"sam", "CHANGES_REQUESTED", at(1)}}})
	if p.Next != "lee" || len(p.Blockers) != 1 || p.Blockers[0] != "sam" {
		t.Fatalf("next %q blockers %v", p.Next, p.Blockers)
	}
}

func TestClassifyMineReviewers(t *testing.T) {
	p := mine(Raw{Pending: []string{"lee"}, Reviews: []Review{{"sam", "COMMENTED", at(1)}}})
	if len(p.Reviewers) != 2 || p.Reviewers[0] != "lee" || p.Reviewers[1] != "sam" {
		t.Fatalf("reviewers = %v", p.Reviewers)
	}
}

func TestClassifyReview(t *testing.T) {
	r := Raw{Repo: "org/web", Number: 2, CreatedAt: t0, Requests: []Request{{"other", at(5)}, {"me", at(1)}}}
	p := ClassifyReview(r, "me")
	if !p.Since.Equal(at(1)) || p.Again {
		t.Fatalf("first ask: since %v again %v", p.Since, p.Again)
	}

	r.Reviews = []Review{{"me", "CHANGES_REQUESTED", at(2)}}
	r.Requests = append(r.Requests, Request{"me", at(4)})
	p = ClassifyReview(r, "me")
	if !p.Since.Equal(at(4)) || !p.Again {
		t.Fatalf("asked again: since %v again %v", p.Since, p.Again)
	}
}

func TestCI(t *testing.T) {
	for in, want := range map[string]CI{"SUCCESS": CIPass, "FAILURE": CIFail, "ERROR": CIFail, "PENDING": CIPending, "EXPECTED": CIPending, "": CINone} {
		if got := ciOf(in); got != want {
			t.Errorf("ciOf(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestApply(t *testing.T) {
	s := Snapshot{
		Review: []PR{
			{Repo: "org/api", Number: 1, Since: at(1)},
			{Repo: "org/web", Number: 2, Since: at(2)},
			{Repo: "org/api", Number: 3, Since: at(3), Draft: true},
		},
		Mine: []PR{
			{Repo: "x/y", Number: 1, Group: NoReview, Since: at(1)},
			{Repo: "x/y", Number: 2, Group: Changes, Since: at(1)},
			{Repo: "x/y", Number: 3, Group: Approved, Since: at(1)},
			{Repo: "x/y", Number: 4, Group: Changes, Since: at(2)},
			{Repo: "x/y", Number: 5, Group: Awaiting, Draft: true},
			{Repo: "x/unwatched", Number: 6, Group: Approved, Since: at(3)},
		},
	}

	v := Apply(s, Filters{Watched: []string{"org/api", "x/y"}})
	if len(v.Review) != 1 || v.Review[0].Number != 1 {
		t.Fatalf("review = %+v", v.Review)
	}
	got := []int{}
	for _, p := range v.Mine {
		got = append(got, p.Number)
	}
	if want := []int{4, 2, 3, 1}; !equal(got, want) {
		t.Fatalf("mine order = %v, want %v", got, want)
	}
	if v.HiddenDrafts != 1 || v.WaitingOnMe() != 3 {
		t.Fatalf("hidden %d, waiting %d", v.HiddenDrafts, v.WaitingOnMe())
	}

	all := Apply(s, Filters{ShowDrafts: true})
	if len(all.Review) != 2 || len(all.Mine) != 6 || all.Review[0].Number != 2 {
		t.Fatalf("nil watched should show all repos, newest first: %+v", all.Review)
	}
}

func equal(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestStacksStayTogether(t *testing.T) {
	st := func(pos int) Stack { return Stack{Number: 4, Pos: pos, Size: 3} }
	s := Snapshot{Mine: []PR{
		{Repo: "x/y", Number: 10, Group: Awaiting, Since: at(1), Stack: st(1)},
		{Repo: "x/y", Number: 20, Group: Awaiting, Since: at(5)},
		{Repo: "x/y", Number: 12, Group: Changes, Since: at(1), Stack: st(3)},
		{Repo: "x/y", Number: 11, Group: Approved, Since: at(1), Stack: st(2)},
		{Repo: "x/z", Number: 10, Group: Approved, Since: at(1), Stack: Stack{Number: 4, Pos: 1, Size: 1}},
	}}
	got := []string{}
	for _, p := range Apply(s, Filters{}).Mine {
		got = append(got, p.Key())
	}
	want := []string{"x/y#10", "x/y#11", "x/y#12", "x/z#10", "x/y#20"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("order = %v, want %v", got, want)
	}
	below := StackBelow(s.Mine, s.Mine[3])
	if len(below) != 2 || below[0].Number != 10 || below[1].Number != 11 {
		t.Fatalf("below = %+v", below)
	}
}
