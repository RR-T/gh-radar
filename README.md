# pr-radar

A terminal screen that shows the PRs waiting on you and where your own PRs stand. It doesn't
rely on GitHub notifications, because it asks GitHub directly. It also runs as a quiet
background check for the do-things menu bar app.

## Install

pr-radar is a `gh` extension, so it uses your own `gh` login. You need:

- the GitHub CLI, signed in (`gh auth login`)
- Claude Code, signed in, for the summaries (everything else works without it)

```sh
gh extension install RR-T/gh-radar
gh extension upgrade radar   # get the latest version
```

To type `pr-radar` instead of `gh radar`, add an alias to your shell:

```sh
alias pr-radar='gh radar'
```

To build it from source instead, you need Go: `make install` builds into `~/.local/bin`.

## Use

```sh
gh radar         # open the screen
gh radar check   # one quiet check, for do-things
gh radar demo    # the screen with made-up PRs and stacks, to try things safely
```

The screen has two tabs:

- **To review**: PRs where you personally were asked to review, from the repos you've picked.
  Team requests are left out. A PR comes back if the author asks you to review it again
  (marked ◆).
- **My PRs**: your open PRs in the repos you watch, grouped as changes requested, approved, awaiting
  review, or no reviewer. Two more groups cover a changes request you've moved on from: "new
  reviewer" when you've since asked someone else, and "dismiss old" when someone else has since
  approved and the old review needs dismissing before you can merge. Drafts show unless you turn them off in settings.

Each row shows CI status and how long it has been waiting. Press `c` to copy the selected PR's branch name. Things that happened since you last
opened pr-radar are marked ●. Press `?` for the full key list and what each symbol means.

The first time you open it, settings open so you can pick repos. You can come back to them with
`s`. Every change saves straight away.

## do-things

`pr-radar check` prints lines that do-things reads:

```
::count 3 to review          a count shown next to the item
::badge 4                    the menu bar number: PRs to review plus yours with changes requested or a review to dismiss
::notify <title> | <body> | <url>
```

It only sends a notification for something new since its last check, and the very first check
sends none. Which events notify is set in pr-radar's settings.

Example thing for `~/.config/do-things/things.json`:

```json
{
  "id": "pr-radar",
  "name": "PRs",
  "command": "open -na Ghostty.app --args -e $SHELL -lc pr-radar",
  "background": { "command": "pr-radar check", "everyMinutes": 10 }
}
```

## Files

- Settings: `~/.config/pr-radar/config.json`
- Saved results: `~/.cache/pr-radar/state.json`

The screen shows saved results straight away, then refreshes. Only the background check decides
what to notify about, so having the screen open never swallows a notification.

## Develop

```sh
make test
```

To release a new version, push a tag. GitHub builds it for each platform and anyone with the
extension gets it on `gh extension upgrade`.

```sh
git tag v0.2.0 && git push origin v0.2.0
```

The rules for grouping PRs and spotting changes are in `internal/radar`, and they have tests.
