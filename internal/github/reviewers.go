package github

import (
	"context"
	"fmt"
	"strings"
)

// Person is someone who could review a PR.
type Person struct {
	ID    string
	Login string
	Name  string
}

// PRReview is what's needed to ask for reviews on one PR.
type PRReview struct {
	ID        string
	Suggested []Person // GitHub's suggestions, usually from who last changed these files
	Skip      []string // you and the PR's author, who can't be asked
	Requested []Person // people already asked who haven't answered yet
	Teams     []string // teams already asked, kept when the people change
	AddOnly   bool     // someone's already asked who can't be listed here, so only add people
}

type personNode struct {
	ID    string `json:"id"`
	Login string `json:"login"`
	Name  string `json:"name"`
}

func (n personNode) person() Person { return Person{n.ID, n.Login, n.Name} }

const peopleQuery = `query($owner: String!, $name: String!, $after: String) {
  repository(owner: $owner, name: $name) {
    assignableUsers(first: 100, after: $after) {
      nodes { id login name }
      pageInfo { hasNextPage endCursor }
    }
  }
}`

// FetchPeople lists everyone who can be asked to review in a repo.
func FetchPeople(ctx context.Context, repo string) ([]Person, error) {
	owner, nm, ok := strings.Cut(repo, "/")
	if !ok {
		return nil, fmt.Errorf("bad repo name %q", repo)
	}
	c, err := client()
	if err != nil {
		return nil, err
	}
	var out []Person
	var after interface{}
	for page := 0; page < 10; page++ {
		var resp struct {
			Repository struct {
				AssignableUsers struct {
					Nodes    []personNode `json:"nodes"`
					PageInfo struct {
						HasNextPage bool   `json:"hasNextPage"`
						EndCursor   string `json:"endCursor"`
					} `json:"pageInfo"`
				} `json:"assignableUsers"`
			} `json:"repository"`
		}
		vars := map[string]interface{}{"owner": owner, "name": nm, "after": after}
		if err := c.DoWithContext(ctx, peopleQuery, vars, &resp); err != nil {
			return nil, wrap(err)
		}
		for _, n := range resp.Repository.AssignableUsers.Nodes {
			out = append(out, n.person())
		}
		pi := resp.Repository.AssignableUsers.PageInfo
		if !pi.HasNextPage {
			break
		}
		after = pi.EndCursor
	}
	return out, nil
}

const prReviewQuery = `query($owner: String!, $name: String!, $number: Int!) {
  viewer { login }
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      id
      author { login }
      suggestedReviewers { reviewer { id login name } }
      reviewRequests(first: 100) {
        nodes { requestedReviewer { __typename ... on User { id login name } ... on Team { id } } }
      }
    }
  }
}`

// FetchPRReview gets a PR's ID and GitHub's suggested reviewers for it.
func FetchPRReview(ctx context.Context, repo string, number int) (PRReview, error) {
	owner, nm, ok := strings.Cut(repo, "/")
	if !ok {
		return PRReview{}, fmt.Errorf("bad repo name %q", repo)
	}
	c, err := client()
	if err != nil {
		return PRReview{}, err
	}
	var resp struct {
		Viewer     login `json:"viewer"`
		Repository struct {
			PullRequest struct {
				ID                 string `json:"id"`
				Author             *login `json:"author"`
				SuggestedReviewers []struct {
					Reviewer personNode `json:"reviewer"`
				} `json:"suggestedReviewers"`
				ReviewRequests struct {
					Nodes []struct {
						Reviewer *struct {
							Type string `json:"__typename"`
							personNode
						} `json:"requestedReviewer"`
					} `json:"nodes"`
				} `json:"reviewRequests"`
			} `json:"pullRequest"`
		} `json:"repository"`
	}
	vars := map[string]interface{}{"owner": owner, "name": nm, "number": number}
	if err := c.DoWithContext(ctx, prReviewQuery, vars, &resp); err != nil {
		return PRReview{}, wrap(err)
	}
	pr := resp.Repository.PullRequest
	out := PRReview{ID: pr.ID, Skip: []string{resp.Viewer.Login, name(pr.Author)}}
	for _, s := range pr.SuggestedReviewers {
		out.Suggested = append(out.Suggested, s.Reviewer.person())
	}
	for _, n := range pr.ReviewRequests.Nodes {
		switch r := n.Reviewer; {
		case r != nil && r.Type == "User":
			out.Requested = append(out.Requested, r.person())
		case r != nil && r.Type == "Team" && r.ID != "":
			out.Teams = append(out.Teams, r.ID)
		default:
			out.AddOnly = true // a bot, or a team this login can't see
		}
	}
	return out, nil
}

const requestReviewsMutation = `mutation($id: ID!, $users: [ID!], $teams: [ID!], $union: Boolean) {
  requestReviews(input: {pullRequestId: $id, userIds: $users, teamIds: $teams, union: $union}) { clientMutationId }
}`

// RequestReviews makes the people asked to review a PR exactly userIDs:
// new people are asked, anyone left out is no longer asked, and teams already
// asked stay. Picking someone who already reviewed asks them again. When the
// PR has a request that can't be listed, it only adds people.
func RequestReviews(ctx context.Context, pr PRReview, userIDs []string) error {
	c, err := client()
	if err != nil {
		return err
	}
	var out struct{}
	vars := map[string]interface{}{"id": pr.ID, "users": userIDs, "teams": pr.Teams, "union": pr.AddOnly}
	if err := c.DoWithContext(ctx, requestReviewsMutation, vars, &out); err != nil {
		return wrap(err)
	}
	return nil
}
