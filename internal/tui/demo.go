package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/RR-T/gh-radar/internal/github"
	"github.com/RR-T/gh-radar/internal/radar"
)

// RunDemo opens the screen on made-up PRs, including two stacks, so it can be
// tried without touching GitHub. Merges pretend to work, except the web stack,
// which GitHub "refuses".
func RunDemo() error {
	demo = true
	d := newDemoData()
	src = source{
		fetchPRs: func(ctx context.Context) (radar.Snapshot, error) {
			time.Sleep(600 * time.Millisecond)
			return d.snapshot(), nil
		},
		fetchDetail: func(ctx context.Context, repo string, number int) (github.Detail, error) {
			time.Sleep(400 * time.Millisecond)
			return d.detail(repo, number), nil
		},
		cachedSummary: func(string) (string, bool) { return "", false },
		writeSummary: func(ctx context.Context, repo string, number int, title string, _ github.Detail, changes bool) (string, error) {
			time.Sleep(1200 * time.Millisecond)
			if changes {
				return "This PR pages the audit log endpoint so large tenants stop timing out.\n\n- Return a cursor instead of a page number, so new entries don't shift pages.\n- Cap the page size at 200 in AuditController.", nil
			}
			return fmt.Sprintf("Made-up summary for %s #%d: %s. In the real app Claude writes this from the PR's description, commits and diff.", repo, number, title), nil
		},
		merge: func(ctx context.Context, repo string, number int) (string, error) {
			time.Sleep(time.Second)
			d.remove(repo, number)
			return "squash", nil
		},
		fetchPeople: func(ctx context.Context, repo string) ([]github.Person, error) {
			time.Sleep(1500 * time.Millisecond) // big orgs take a few pages
			return []github.Person{
				{ID: "u1", Login: "lee-m", Name: "Lee Morgan"}, {ID: "u2", Login: "sam-k", Name: "Sam Khan"},
				{ID: "u3", Login: "alex-b", Name: "Alex Brown"}, {ID: "u4", Login: "jo-p", Name: "Jo Patel"},
				{ID: "u5", Login: "kim-t", Name: "Kim Tran"}, {ID: "u6", Login: "ray-d", Name: "Ray Dean"},
				{ID: "u0", Login: "you", Name: "You"},
			}, nil
		},
		fetchPRReview: func(ctx context.Context, repo string, number int) (github.PRReview, error) {
			time.Sleep(300 * time.Millisecond)
			return github.PRReview{ID: repo + "#" + fmt.Sprint(number), Skip: []string{"you"}, Requested: d.waitingOn(repo, number),
				Suggested: []github.Person{{ID: "u1", Login: "lee-m", Name: "Lee Morgan"}, {ID: "u2", Login: "sam-k", Name: "Sam Khan"}}}, nil
		},
		requestReviews: func(ctx context.Context, pr github.PRReview, userIDs []string) error {
			time.Sleep(800 * time.Millisecond)
			d.asked(pr.ID, userIDs)
			return nil
		},
		markReady: func(ctx context.Context, repo string, number int) error {
			time.Sleep(700 * time.Millisecond)
			d.ready(repo, number)
			return nil
		},
		mergeStack: func(ctx context.Context, pr radar.PR) error {
			time.Sleep(1500 * time.Millisecond)
			if pr.Repo == "vaiie/web" {
				return errors.New("Stack #7 could not be merged: required status check \"build\" is failing on #89.\nNothing was merged.")
			}
			d.removeStackBelow(pr)
			return nil
		},
	}
	return Run()
}

type demoData struct {
	mu   sync.Mutex
	at   time.Time
	mine []radar.PR
	rev  []radar.PR
}

func newDemoData() *demoData {
	now := time.Now()
	h := func(n float64) time.Time { return now.Add(-time.Duration(n * float64(time.Hour))) }
	st := func(num, pos, size int) radar.Stack { return radar.Stack{Number: num, Pos: pos, Size: size} }
	return &demoData{at: now,
		rev: []radar.PR{
			{Repo: "vaiie/api", Number: 401, Title: "Add retry to tenant export job", Author: "sam-k", CI: radar.CIPass, Since: h(1), Again: true},
			{Repo: "vaiie/workflows", Number: 233, Title: "Store run history", Author: "jo-p", CI: radar.CIPending, Since: h(2), Stack: st(3, 1, 2)},
			{Repo: "vaiie/workflows", Number: 234, Title: "Show run history in the editor", Author: "jo-p", CI: radar.CIPass, Since: h(2), Stack: st(3, 2, 2)},
		},
		mine: []radar.PR{
			{Repo: "vaiie/api", Number: 409, Title: "Paginate audit log endpoint", CI: radar.CIPass, Since: h(5), Group: radar.Changes, Reviewers: []string{"sam-k"}},
			{Repo: "vaiie/api", Number: 410, Title: "Add the export table", CI: radar.CIPass, Since: h(4), Group: radar.Approved, Reviewers: []string{"lee-m"}, Stack: st(4, 1, 3)},
			{Repo: "vaiie/api", Number: 411, Title: "Write exports to the table", CI: radar.CIPass, Since: h(4), Group: radar.Approved, Reviewers: []string{"lee-m"}, Stack: st(4, 2, 3)},
			{Repo: "vaiie/api", Number: 412, Title: "Show exports in settings", CI: radar.CIPending, Since: h(2), Group: radar.Awaiting, Reviewers: []string{"lee-m"}, Stack: st(4, 3, 3)},
			{Repo: "vaiie/web", Number: 88, Title: "New nav drawer", CI: radar.CIPass, Since: h(26), Group: radar.Approved, Reviewers: []string{"jo-p"}, Stack: st(7, 1, 2)},
			{Repo: "vaiie/web", Number: 89, Title: "Move settings into the nav drawer", CI: radar.CIFail, Since: h(25), Group: radar.Approved, Reviewers: []string{"jo-p"}, Stack: st(7, 2, 2)},
			{Repo: "vaiie/infra", Number: 57, Title: "Move staging slot to node 24", CI: radar.CIPass, Since: h(1), Group: radar.Approved, Reviewers: []string{"lee-m"}},
			{Repo: "vaiie/web", Number: 91, Title: "Retry failed webhook deliveries", CI: radar.CIPass, Since: h(1), Group: radar.Dismiss, Reviewers: []string{"jo-p", "sam-k"}, Blockers: []string{"sam-k"}, Next: "jo-p"},
			{Repo: "vaiie/api", Number: 416, Title: "Rate limit the public API", CI: radar.CIPass, Since: h(3), Group: radar.Handover, Reviewers: []string{"lee-m", "sam-k"}, Blockers: []string{"sam-k"}, Next: "lee-m"},
			{Repo: "vaiie/web", Number: 90, Title: "Empty states for the settings page", CI: radar.CINone, Since: h(48), Group: radar.NoReview},
			{Repo: "vaiie/api", Number: 415, Title: "Spike: stream exports as they build", CI: radar.CIPending, Since: h(3), Group: radar.NoReview, Draft: true},
		},
	}
}

func (d *demoData) snapshot() radar.Snapshot {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := radar.Snapshot{At: time.Now(), Me: "you", Review: append([]radar.PR(nil), d.rev...), Mine: append([]radar.PR(nil), d.mine...)}
	for _, l := range [][]radar.PR{s.Review, s.Mine} {
		for i := range l {
			l[i].Branch = demoBranch(l[i].Title)
		}
	}
	return s
}

// demoBranch makes up a branch name from a PR title.
func demoBranch(title string) string {
	words := strings.Fields(strings.ToLower(title))
	if len(words) > 4 {
		words = words[:4]
	}
	for i, w := range words {
		words[i] = strings.Trim(w, ":,.")
	}
	return "feature/" + strings.Join(words, "-")
}

var demoPeople = map[string]github.Person{
	"u1": {ID: "u1", Login: "lee-m", Name: "Lee Morgan"}, "u2": {ID: "u2", Login: "sam-k", Name: "Sam Khan"},
	"u3": {ID: "u3", Login: "alex-b", Name: "Alex Brown"}, "u4": {ID: "u4", Login: "jo-p", Name: "Jo Patel"},
	"u5": {ID: "u5", Login: "kim-t", Name: "Kim Tran"}, "u6": {ID: "u6", Login: "ray-d", Name: "Ray Dean"},
}

// waitingOn is who a demo PR is still waiting on.
func (d *demoData) waitingOn(repo string, number int) []github.Person {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []github.Person
	for _, p := range d.mine {
		if p.Repo == repo && p.Number == number && p.Group == radar.Awaiting {
			for _, l := range p.Reviewers {
				for _, per := range demoPeople {
					if per.Login == l {
						out = append(out, per)
					}
				}
			}
		}
	}
	return out
}

func (d *demoData) ready(repo string, number int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i, p := range d.mine {
		if p.Repo == repo && p.Number == number {
			d.mine[i].Draft = false
		}
	}
}

// asked moves a demo PR to waiting once someone is asked to review it.
func (d *demoData) asked(key string, ids []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i, p := range d.mine {
		if p.Key() == key {
			d.mine[i].Group = radar.Awaiting
			d.mine[i].Reviewers = nil
			for _, id := range ids {
				d.mine[i].Reviewers = append(d.mine[i].Reviewers, demoPeople[id].Login)
			}
		}
	}
}

func (d *demoData) remove(repo string, number int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var keep []radar.PR
	for _, p := range d.mine {
		if p.Repo != repo || p.Number != number {
			keep = append(keep, p)
		}
	}
	d.mine = keep
}

// removeStackBelow merges pr and those under it, and moves the rest down the
// stack the way GitHub does.
func (d *demoData) removeStackBelow(pr radar.PR) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var keep []radar.PR
	for _, p := range d.mine {
		if p.StackKey() == pr.StackKey() {
			if p.Stack.Pos <= pr.Stack.Pos {
				continue
			}
			p.Stack.Pos -= pr.Stack.Pos
			p.Stack.Size -= pr.Stack.Pos
		}
		keep = append(keep, p)
	}
	d.mine = keep
}

func (d *demoData) detail(repo string, number int) github.Detail {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	var pr radar.PR
	all := append(append([]radar.PR(nil), d.mine...), d.rev...)
	for _, p := range all {
		if p.Repo == repo && p.Number == number {
			pr = p
		}
	}
	det := github.Detail{
		Body: "Made-up PR for the pr-radar demo.", Base: "main", HeadSHA: "demo",
		Additions: 120, Deletions: 14, ChangedFiles: 4,
		Files:   []string{"src/one.ts", "src/two.ts"},
		Commits: []github.Commit{{SHA: "abc1234", Headline: "First pass", At: now.Add(-3 * time.Hour)}},
		Checks:  []github.Check{{Name: "build", State: map[radar.CI]string{radar.CIPass: "pass", radar.CIFail: "fail", radar.CIPending: "pending"}[pr.CI]}},
	}
	switch pr.Group {
	case radar.Approved:
		det.Reviews = []github.ReviewSummary{{Author: "lee-m", State: "APPROVED", Body: "Looks good.", At: now.Add(-time.Hour)}}
	case radar.Dismiss:
		det.Reviews = []github.ReviewSummary{{Author: "sam-k", State: "CHANGES_REQUESTED", Body: "Back off between retries.", At: now.Add(-3 * time.Hour)}, {Author: "jo-p", State: "APPROVED", Body: "Backoff looks right now.", At: now.Add(-time.Hour)}}
	case radar.Changes, radar.Handover:
		det.Reviews = []github.ReviewSummary{{Author: "sam-k", State: "CHANGES_REQUESTED", Body: "Use a cursor, and cap the page size.", At: now.Add(-2 * time.Hour)}}
		if pr.Group == radar.Handover {
			det.Pending = []string{pr.Next}
		}
		det.Threads = []github.Thread{{Path: "src/AuditController.ts", Line: 42, Comments: []github.Comment{{Author: "sam-k", Body: "Cap this at 200.", At: now.Add(-2 * time.Hour)}}}}
	case radar.Awaiting:
		det.Pending = pr.Reviewers
	}
	if pr.StackKey() != "" {
		st := &github.StackInfo{Number: pr.Stack.Number, Base: "main"}
		for _, p := range all {
			if p.StackKey() != pr.StackKey() {
				continue
			}
			dec := map[radar.Group]string{radar.Approved: "APPROVED", radar.Changes: "CHANGES_REQUESTED", radar.Awaiting: "REVIEW_REQUIRED"}[p.Group]
			if p.Author != "" {
				dec = "REVIEW_REQUIRED"
			}
			st.Entries = append(st.Entries, github.StackEntry{Pos: p.Stack.Pos, Number: p.Number, Title: p.Title, State: "OPEN", Decision: dec})
		}
		sortEntries(st.Entries)
		det.Stack = st
	}
	return det
}

func sortEntries(e []github.StackEntry) {
	for i := 1; i < len(e); i++ {
		for j := i; j > 0 && e[j].Pos < e[j-1].Pos; j-- {
			e[j], e[j-1] = e[j-1], e[j]
		}
	}
}
