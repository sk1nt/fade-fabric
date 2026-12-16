// Package exitcode owns fab's exit ladder: the four codes the CLI contract
// promises, and the two idioms every verb repeats — print a rejection to
// stderr and exit, or fold a per-target code into a worst-so-far accumulator.
package exitcode

import (
	"fmt"
	"os"
)

// The ladder, in ascending severity. A run exits with the worst code any
// step produced.
const (
	OK         = 0
	Incomplete = 1
	Rejected   = 2
	Error      = 3
)

// Reject prints "fab <verb>: <err>" to stderr and exits Rejected. It is the
// parse-failure and usage path every verb shares.
func Reject(verb string, err error) {
	fmt.Fprintf(os.Stderr, "fab %s: %v\n", verb, err)
	os.Exit(Rejected)
}

// Accumulate folds code into *worst, keeping the highest severity seen.
func Accumulate(worst *int, code int) {
	if code > *worst {
		*worst = code
	}
}
