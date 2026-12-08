package github

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
)

// Comment is one comment, from a review, a line thread or the PR itself.
type Comment struct {
	Author string
	Body   string
	At     time.Time
}

// Thread is a line comment and its replies.
type Thread struct {
	Path     string
	Line     int
	Resolved bool
	Comments []Comment
}

// ReviewSummary is one submitted review.
type ReviewSummary struct {
	Author string
	State  string
	Body   string
	At     time.Time
}

// Commit is one commit on the PR.
type Commit struct {
	SHA      string
	Headline string
	At       time.Time
}

// Check is one CI check.
type Check struct {
	Name  string
	State string // pass, fail, pending
}

// Detail is everything the summary panel shows for one PR.
type Detail struct {
	Body         string
	Base         string
	HeadSHA      string
	Additions    int
	Deletions    int
	ChangedFiles int
	Reviews      []ReviewSummary
	Threads      []Thread
	Commits      []Commit
	Comments     []Comment
	Checks       []Check
	Pending      []string // reviewers asked who haven't answered
	Files        []string
	Stack        *StackInfo // nil when the PR isn't in a stack
}

// StackInfo is the whole stack a PR is in, bottom first.
type StackInfo struct {
	Number  int
	Base    string
	Entries []StackEntry
}

// StackEntry is one PR in a stack.
type StackEntry struct {
	Pos      int
	Number   int
	Title    string
	State    string // OPEN, MERGED, CLOSED
	Draft    bool
	Decision string // APPROVED, CHANGES_REQUESTED, REVIEW_REQUIRED, or empty
}

const detailQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      body baseRefName headRefOid additions deletions changedFiles
      stack { number baseRefName entries(first: 30) { nodes {
        position pullRequest { number title state isDraft reviewDecision }
      } } }
      files(first: 60) { nodes { path } }
      reviewRequests(first: 30) { nodes { requestedReviewer { ... on User { login } } } }
      reviews(last: 40) { nodes { author { login } state body submittedAt } }
      reviewThreads(first: 60) { nodes {
        isResolved path line originalLine
        comments(first: 20) { nodes { author { login } body createdAt } }
      } }
      comments(last: 20) { nodes { author { login } body createdAt } }
      commits(last: 40) { nodes { commit {
        abbreviatedOid messageHeadline committedDate
        statusCheckRollup { contexts(first: 40) { nodes {
          __typename
          ... on CheckRun { name status conclusion }
          ... on StatusContext { context state }
        } } }
      } } }
    }
  }
}`

type commentNode struct {
	Author    *login    `json:"author"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"createdAt"`
}

func (c commentNode) comment() Comment {
	return Comment{Author: name(c.Author), Body: strings.TrimSpace(c.Body), At: c.CreatedAt}
}

// FetchDetail gets the details for one PR.
func FetchDetail(ctx context.Context, repo string, number int) (Detail, error) {
	owner, nm, ok := strings.Cut(repo, "/")
	if !ok {
		return Detail{}, fmt.Errorf("bad repo name %q", repo)
	}
	c, err := client()
	if err != nil {
		return Detail{}, err
	}
	var resp struct {
		Repository struct {
			PullRequest struct {
				Body         string `json:"body"`
				BaseRefName  string `json:"baseRefName"`
				HeadRefOid   string `json:"headRefOid"`
				Additions    int    `json:"additions"`
				Deletions    int    `json:"deletions"`
				ChangedFiles int    `json:"changedFiles"`
				Stack        *struct {
					Number      int    `json:"number"`
					BaseRefName string `json:"baseRefName"`
					Entries     struct {
						Nodes []struct {
							Position    int `json:"position"`
							PullRequest struct {
								Number         int    `json:"number"`
								Title          string `json:"title"`
								State          string `json:"state"`
								IsDraft        bool   `json:"isDraft"`
								ReviewDecision string `json:"reviewDecision"`
							} `json:"pullRequest"`
						} `json:"nodes"`
					} `json:"entries"`
				} `json:"stack"`
				Files struct {
					Nodes []struct {
						Path string `json:"path"`
					} `json:"nodes"`
				} `json:"files"`
				ReviewRequests struct {
					Nodes []struct {
						RequestedReviewer *login `json:"requestedReviewer"`
					} `json:"nodes"`
				} `json:"reviewRequests"`
				Reviews struct {
					Nodes []struct {
						Author      *login    `json:"author"`
						State       string    `json:"state"`
						Body        string    `json:"body"`
						SubmittedAt time.Time `json:"submittedAt"`
					} `json:"nodes"`
				} `json:"reviews"`
				ReviewThreads struct {
					Nodes []struct {
						IsResolved   bool   `json:"isResolved"`
						Path         string `json:"path"`
						Line         int    `json:"line"`
						OriginalLine int    `json:"originalLine"`
						Comments     struct {
							Nodes []commentNode `json:"nodes"`
						} `json:"comments"`
					} `json:"nodes"`
				} `json:"reviewThreads"`
				Comments struct {
					Nodes []commentNode `json:"nodes"`
				} `json:"comments"`
				Commits struct {
					Nodes []struct {
						Commit struct {
							AbbreviatedOid    string    `json:"abbreviatedOid"`
							MessageHeadline   string    `json:"messageHeadline"`
							CommittedDate     time.Time `json:"committedDate"`
							StatusCheckRollup *struct {
								Contexts struct {
									Nodes []struct {
										Typename   string `json:"__typename"`
										Name       string `json:"name"`
										Status     string `json:"status"`
										Conclusion string `json:"conclusion"`
										Context    string `json:"context"`
										State      string `json:"state"`
									} `json:"nodes"`
								} `json:"contexts"`
							} `json:"statusCheckRollup"`
						} `json:"commit"`
					} `json:"nodes"`
				} `json:"commits"`
			} `json:"pullRequest"`
		} `json:"repository"`
	}
	vars := map[string]interface{}{"owner": owner, "name": nm, "number": number}
	if err := c.DoWithContext(ctx, detailQuery, vars, &resp); err != nil {
		return Detail{}, wrap(err)
	}
	pr := resp.Repository.PullRequest
	d := Detail{
		Body: strings.TrimSpace(pr.Body), Base: pr.BaseRefName, HeadSHA: pr.HeadRefOid,
		Additions: pr.Additions, Deletions: pr.Deletions, ChangedFiles: pr.ChangedFiles,
	}
	if st := pr.Stack; st != nil {
		d.Stack = &StackInfo{Number: st.Number, Base: st.BaseRefName}
		for _, e := range st.Entries.Nodes {
			q := e.PullRequest
			d.Stack.Entries = append(d.Stack.Entries, StackEntry{e.Position, q.Number, q.Title, q.State, q.IsDraft, q.ReviewDecision})
		}
		sort.Slice(d.Stack.Entries, func(i, j int) bool { return d.Stack.Entries[i].Pos < d.Stack.Entries[j].Pos })
	}
	for _, f := range pr.Files.Nodes {
		d.Files = append(d.Files, f.Path)
	}
	for _, r := range pr.ReviewRequests.Nodes {
		if l := name(r.RequestedReviewer); l != "" {
			d.Pending = append(d.Pending, l)
		}
	}
	for _, r := range pr.Reviews.Nodes {
		d.Reviews = append(d.Reviews, ReviewSummary{Author: name(r.Author), State: r.State, Body: strings.TrimSpace(r.Body), At: r.SubmittedAt})
	}
	for _, t := range pr.ReviewThreads.Nodes {
		th := Thread{Path: t.Path, Line: t.Line, Resolved: t.IsResolved}
		if th.Line == 0 {
			th.Line = t.OriginalLine
		}
		for _, c := range t.Comments.Nodes {
			th.Comments = append(th.Comments, c.comment())
		}
		d.Threads = append(d.Threads, th)
	}
	for _, c := range pr.Comments.Nodes {
		d.Comments = append(d.Comments, c.comment())
	}
	for i, n := range pr.Commits.Nodes {
		d.Commits = append(d.Commits, Commit{SHA: n.Commit.AbbreviatedOid, Headline: n.Commit.MessageHeadline, At: n.Commit.CommittedDate})
		if i == len(pr.Commits.Nodes)-1 && n.Commit.StatusCheckRollup != nil {
			for _, x := range n.Commit.StatusCheckRollup.Contexts.Nodes {
				d.Checks = append(d.Checks, checkOf(x.Typename, x.Name, x.Status, x.Conclusion, x.Context, x.State))
			}
		}
	}
	return d, nil
}

func checkOf(typename, name, status, conclusion, context, state string) Check {
	if typename == "StatusContext" {
		s := map[string]string{"SUCCESS": "pass", "FAILURE": "fail", "ERROR": "fail"}[state]
		if s == "" {
			s = "pending"
		}
		return Check{Name: context, State: s}
	}
	if status != "COMPLETED" {
		return Check{Name: name, State: "pending"}
	}
	switch conclusion {
	case "SUCCESS", "NEUTRAL", "SKIPPED":
		return Check{Name: name, State: "pass"}
	}
	return Check{Name: name, State: "fail"}
}

// FetchDiff gets the PR's diff, cut to at most limit bytes.
func FetchDiff(ctx context.Context, repo string, number, limit int) (string, error) {
	c, err := api.NewRESTClient(api.ClientOptions{Transport: transport, Headers: map[string]string{"Accept": "application/vnd.github.v3.diff"}})
	if err != nil {
		return "", ErrAuth
	}
	resp, err := c.RequestWithContext(ctx, "GET", fmt.Sprintf("repos/%s/pulls/%d", repo, number), nil)
	if err != nil {
		return "", wrap(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)))
	return string(b), err
}
