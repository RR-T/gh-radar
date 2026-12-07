package github

import (
	"context"
	"fmt"
	"strings"
)

const mergeInfoQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    viewerDefaultMergeMethod
    pullRequest(number: $number) { id }
  }
}`

const mergeMutation = `mutation($id: ID!, $method: PullRequestMergeMethod!) {
  mergePullRequest(input: {pullRequestId: $id, mergeMethod: $method}) { pullRequest { merged } }
}`

// Merge merges a PR the way you last merged in that repo (GitHub remembers
// it), and returns that way in plain words, such as "squash".
func Merge(ctx context.Context, repo string, number int) (string, error) {
	owner, nm, ok := strings.Cut(repo, "/")
	if !ok {
		return "", fmt.Errorf("bad repo name %q", repo)
	}
	c, err := client()
	if err != nil {
		return "", err
	}
	var info struct {
		Repository struct {
			Method      string `json:"viewerDefaultMergeMethod"`
			PullRequest struct {
				ID string `json:"id"`
			} `json:"pullRequest"`
		} `json:"repository"`
	}
	vars := map[string]interface{}{"owner": owner, "name": nm, "number": number}
	if err := c.DoWithContext(ctx, mergeInfoQuery, vars, &info); err != nil {
		return "", wrap(err)
	}
	method := info.Repository.Method
	if method == "" {
		method = "MERGE"
	}
	var out struct{}
	vars = map[string]interface{}{"id": info.Repository.PullRequest.ID, "method": method}
	if err := c.DoWithContext(ctx, mergeMutation, vars, &out); err != nil {
		return "", wrap(err)
	}
	return map[string]string{"MERGE": "merge commit", "SQUASH": "squash", "REBASE": "rebase"}[method], nil
}

const readyMutation = `mutation($id: ID!) {
  markPullRequestReadyForReview(input: {pullRequestId: $id}) { pullRequest { isDraft } }
}`

// MarkReady takes a PR out of draft.
func MarkReady(ctx context.Context, repo string, number int) error {
	owner, nm, ok := strings.Cut(repo, "/")
	if !ok {
		return fmt.Errorf("bad repo name %q", repo)
	}
	c, err := client()
	if err != nil {
		return err
	}
	var info struct {
		Repository struct {
			PullRequest struct {
				ID string `json:"id"`
			} `json:"pullRequest"`
		} `json:"repository"`
	}
	vars := map[string]interface{}{"owner": owner, "name": nm, "number": number}
	if err := c.DoWithContext(ctx, mergeInfoQuery, vars, &info); err != nil {
		return wrap(err)
	}
	var out struct{}
	if err := c.DoWithContext(ctx, readyMutation, map[string]interface{}{"id": info.Repository.PullRequest.ID}, &out); err != nil {
		return wrap(err)
	}
	return nil
}
