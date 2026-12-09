// pr-radar shows PRs waiting on you and the state of your own PRs.
//
//	pr-radar          open the screen
//	pr-radar check    run one quiet check and print lines for do-things
//	pr-radar demo     open the screen on made-up PRs, to try things safely
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/RR-T/gh-pr-radar/internal/check"
	"github.com/RR-T/gh-pr-radar/internal/tui"
)

func main() {
	args := os.Args[1:]
	switch {
	case len(args) == 0:
		if err := tui.Run(); err != nil {
			fmt.Fprintln(os.Stderr, "pr-radar:", err)
			os.Exit(1)
		}
	case args[0] == "check":
		if err := check.Run(context.Background(), os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "pr-radar:", err)
			os.Exit(1)
		}
	case args[0] == "demo":
		if err := tui.RunDemo(); err != nil {
			fmt.Fprintln(os.Stderr, "pr-radar:", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: pr-radar [check | demo]")
		os.Exit(2)
	}
}
