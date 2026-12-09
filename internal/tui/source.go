package tui

import (
	"context"

	"github.com/RR-T/gh-pr-radar/internal/github"
	"github.com/RR-T/gh-pr-radar/internal/radar"
	"github.com/RR-T/gh-pr-radar/internal/summary"
)

// source is everything the screen asks of GitHub and Claude. The demo swaps
// it for made-up answers.
type source struct {
	fetchPRs       func(ctx context.Context) (radar.Snapshot, error)
	fetchDetail    func(ctx context.Context, repo string, number int) (github.Detail, error)
	cachedSummary  func(key string) (string, bool)
	writeSummary   func(ctx context.Context, repo string, number int, title string, d github.Detail, changes bool) (string, error)
	merge          func(ctx context.Context, repo string, number int) (string, error)
	mergeStack     func(ctx context.Context, pr radar.PR) error
	fetchPeople    func(ctx context.Context, repo string) ([]github.Person, error)
	fetchPRReview  func(ctx context.Context, repo string, number int) (github.PRReview, error)
	requestReviews func(ctx context.Context, pr github.PRReview, userIDs []string) error
	markReady      func(ctx context.Context, repo string, number int) error
}

var src = source{github.FetchPRs, github.FetchDetail, summary.Cached, summary.Write, github.Merge, mergeStack, github.FetchPeople, github.FetchPRReview, github.RequestReviews, github.MarkReady}

// demo is true while running on made-up PRs: nothing is saved and settings
// stay closed.
var demo bool
