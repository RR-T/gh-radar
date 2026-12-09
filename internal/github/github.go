// Package github fetches PRs and repos using the same login as the gh command.
package github

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/RR-T/gh-pr-radar/internal/radar"
	"github.com/cli/go-gh/v2/pkg/api"
)

// ErrAuth means there is no working gh login.
var ErrAuth = errors.New("not signed in to GitHub")

const (
	reviewQuery = "is:pr is:open archived:false user-review-requested:@me"
	mineQuery   = "is:pr is:open archived:false author:@me"
)

const prFields = `
fragment pr on PullRequest {
  number title url isDraft createdAt headRefName
  repository { nameWithOwner }
  author { login }
  reviewRequests(first: 30) { nodes { requestedReviewer { ... on User { login } } } }
  reviews(last: 50) { nodes { author { login } state submittedAt } }
  timelineItems(itemTypes: [REVIEW_REQUESTED_EVENT], last: 30) {
    nodes { ... on ReviewRequestedEvent { createdAt requestedReviewer { ... on User { login } } } }
  }
  commits(last: 1) { nodes { commit { statusCheckRollup { state } } } }
  stack { number size }
  stackEntry { position }
}`

const prsQuery = `query($review: String!, $mine: String!) {
  viewer { login }
  review: search(query: $review, type: ISSUE, first: 100) { nodes { ...pr } }
  mine: search(query: $mine, type: ISSUE, first: 100) { nodes { ...pr } }
}` + prFields

type login struct {
	Login string `json:"login"`
}

type prNode struct {
	Stack *struct {
		Number int `json:"number"`
		Size   int `json:"size"`
	} `json:"stack"`
	StackEntry *struct {
		Position int `json:"position"`
	} `json:"stackEntry"`
	Number      int       `json:"number"`
	Title       string    `json:"title"`
	URL         string    `json:"url"`
	IsDraft     bool      `json:"isDraft"`
	HeadRefName string    `json:"headRefName"`
	CreatedAt   time.Time `json:"createdAt"`
	Repository  struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"repository"`
	Author         *login `json:"author"`
	ReviewRequests struct {
		Nodes []struct {
			RequestedReviewer *login `json:"requestedReviewer"`
		} `json:"nodes"`
	} `json:"reviewRequests"`
	Reviews struct {
		Nodes []struct {
			Author      *login    `json:"author"`
			State       string    `json:"state"`
			SubmittedAt time.Time `json:"submittedAt"`
		} `json:"nodes"`
	} `json:"reviews"`
	TimelineItems struct {
		Nodes []struct {
			CreatedAt         time.Time `json:"createdAt"`
			RequestedReviewer *login    `json:"requestedReviewer"`
		} `json:"nodes"`
	} `json:"timelineItems"`
	Commits struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct {
					State string `json:"state"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
}

func name(l *login) string {
	if l == nil {
		return ""
	}
	return l.Login
}

func (n prNode) raw() radar.Raw {
	r := radar.Raw{
		Repo: n.Repository.NameWithOwner, Number: n.Number, Title: n.Title, URL: n.URL,
		Author: name(n.Author), Draft: n.IsDraft, CreatedAt: n.CreatedAt, Branch: n.HeadRefName,
	}
	for _, q := range n.ReviewRequests.Nodes {
		if l := name(q.RequestedReviewer); l != "" {
			r.Pending = append(r.Pending, l)
		}
	}
	for _, e := range n.TimelineItems.Nodes {
		if l := name(e.RequestedReviewer); l != "" {
			r.Requests = append(r.Requests, radar.Request{Login: l, At: e.CreatedAt})
		}
	}
	for _, v := range n.Reviews.Nodes {
		r.Reviews = append(r.Reviews, radar.Review{Login: name(v.Author), State: v.State, At: v.SubmittedAt})
	}
	if n.Stack != nil && n.StackEntry != nil {
		r.Stack = radar.Stack{Number: n.Stack.Number, Pos: n.StackEntry.Position, Size: n.Stack.Size}
	}
	if c := n.Commits.Nodes; len(c) > 0 && c[0].Commit.StatusCheckRollup != nil {
		r.CIState = c[0].Commit.StatusCheckRollup.State
	}
	return r
}

// transport is shared by every request, so a connection to GitHub is reused
// between checks. It pings a reused connection that has gone quiet, so one
// left dead by a network change (such as a VPN connecting) is dropped rather
// than waited on.
var transport = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.HTTP2 = &http.HTTP2Config{SendPingTimeout: 15 * time.Second, PingTimeout: 10 * time.Second}
	return t
}()

func client() (*api.GraphQLClient, error) {
	c, err := api.NewGraphQLClient(api.ClientOptions{Transport: transport})
	if err != nil {
		if strings.Contains(err.Error(), "token") || strings.Contains(err.Error(), "auth") {
			return nil, ErrAuth
		}
		return nil, err
	}
	return c, nil
}

func wrap(err error) error {
	var he *api.HTTPError
	if errors.As(err, &he) && he.StatusCode == 401 {
		return ErrAuth
	}
	var ge *api.GraphQLError
	if !errors.As(err, &he) && !errors.As(err, &ge) {
		// No answer from GitHub at all, so the network may have changed.
		// Drop saved connections so the retry opens a fresh one.
		transport.CloseIdleConnections()
	}
	return err
}

// FetchPRs runs one check and returns everything it found.
func FetchPRs(ctx context.Context) (radar.Snapshot, error) {
	c, err := client()
	if err != nil {
		return radar.Snapshot{}, err
	}
	var resp struct {
		Viewer login `json:"viewer"`
		Review struct {
			Nodes []prNode `json:"nodes"`
		} `json:"review"`
		Mine struct {
			Nodes []prNode `json:"nodes"`
		} `json:"mine"`
	}
	vars := map[string]interface{}{"review": reviewQuery, "mine": mineQuery}
	if err := c.DoWithContext(ctx, prsQuery, vars, &resp); err != nil {
		return radar.Snapshot{}, wrap(err)
	}
	s := radar.Snapshot{At: time.Now(), Me: resp.Viewer.Login}
	for _, n := range resp.Review.Nodes {
		if n.Number == 0 { // search can return non-PR nodes as empty objects
			continue
		}
		s.Review = append(s.Review, radar.ClassifyReview(n.raw(), s.Me))
	}
	for _, n := range resp.Mine.Nodes {
		if n.Number == 0 {
			continue
		}
		s.Mine = append(s.Mine, radar.ClassifyMine(n.raw()))
	}
	return s, nil
}

// Repo is one repo for the settings picker.
type Repo struct {
	Owner    string
	Name     string
	OpenPRs  int
	PushedAt time.Time
}

// FullName is owner/name.
func (r Repo) FullName() string { return r.Owner + "/" + r.Name }

const reposQuery = `query($after: String) {
  viewer {
    login
    organizations(first: 50) { nodes { login } }
    repositories(first: 100, after: $after, ownerAffiliations: [OWNER], isArchived: false, orderBy: {field: PUSHED_AT, direction: DESC}) {
      pageInfo { hasNextPage endCursor }
      nodes { name pushedAt owner { login } pullRequests(states: OPEN) { totalCount } }
    }
  }
}`

const orgReposQuery = `query($org: String!, $after: String) {
  organization(login: $org) {
    repositories(first: 100, after: $after, isArchived: false, orderBy: {field: PUSHED_AT, direction: DESC}) {
      pageInfo { hasNextPage endCursor }
      nodes { name pushedAt owner { login } pullRequests(states: OPEN) { totalCount } }
    }
  }
}`

type repoPage struct {
	PageInfo struct {
		HasNextPage bool   `json:"hasNextPage"`
		EndCursor   string `json:"endCursor"`
	} `json:"pageInfo"`
	Nodes []struct {
		Name         string    `json:"name"`
		PushedAt     time.Time `json:"pushedAt"`
		Owner        login     `json:"owner"`
		PullRequests struct {
			TotalCount int `json:"totalCount"`
		} `json:"pullRequests"`
	} `json:"nodes"`
}

func (p repoPage) repos() []Repo {
	var out []Repo
	for _, n := range p.Nodes {
		out = append(out, Repo{Owner: n.Owner.Login, Name: n.Name, OpenPRs: n.PullRequests.TotalCount, PushedAt: n.PushedAt})
	}
	return out
}

func cursor(after string) interface{} {
	if after == "" {
		return nil
	}
	return after
}

// FetchRepos lists every repo in my orgs, plus my own, most recently active
// first within each owner. Orgs come first, then my own repos.
func FetchRepos(ctx context.Context) ([]Repo, error) {
	c, err := client()
	if err != nil {
		return nil, err
	}
	var own []Repo
	var orgs []string
	after := ""
	for {
		var resp struct {
			Viewer struct {
				Organizations struct {
					Nodes []login `json:"nodes"`
				} `json:"organizations"`
				Repositories repoPage `json:"repositories"`
			} `json:"viewer"`
		}
		if err := c.DoWithContext(ctx, reposQuery, map[string]interface{}{"after": cursor(after)}, &resp); err != nil {
			return nil, wrap(err)
		}
		if orgs == nil {
			for _, o := range resp.Viewer.Organizations.Nodes {
				orgs = append(orgs, o.Login)
			}
		}
		own = append(own, resp.Viewer.Repositories.repos()...)
		pi := resp.Viewer.Repositories.PageInfo
		if !pi.HasNextPage {
			break
		}
		after = pi.EndCursor
	}

	var out []Repo
	for _, org := range orgs {
		after := ""
		for {
			var resp struct {
				Organization struct {
					Repositories repoPage `json:"repositories"`
				} `json:"organization"`
			}
			vars := map[string]interface{}{"org": org, "after": cursor(after)}
			if err := c.DoWithContext(ctx, orgReposQuery, vars, &resp); err != nil {
				return nil, wrap(err)
			}
			out = append(out, resp.Organization.Repositories.repos()...)
			pi := resp.Organization.Repositories.PageInfo
			if !pi.HasNextPage {
				break
			}
			after = pi.EndCursor
		}
	}
	return append(out, own...), nil
}
