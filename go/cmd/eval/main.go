// Command eval runs every system on the frozen test sets through the gateway and
// writes the results table with bootstrap confidence intervals.
package main

import (
	"fmt"
	"os"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "eval: %v\n", err)
		os.Exit(1)
	}
}

// run holds the command's logic so it can be tested; it is a placeholder for now.
func run() error {
	return nil
}
