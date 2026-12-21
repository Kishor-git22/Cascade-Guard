// Command eval runs a test set through the gateway end to end and writes the results
// table with 95% bootstrap confidence intervals to results/.
//
// A run of more than 200 tickets refuses to start unless -approve-usd is at least the
// printed estimate. A model priced at 0 (self-hosted) has a $0 estimate and needs none. Use -estimate to see the estimate without calling anything.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	os.Exit(mainCode())
}

func mainCode() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "eval: %v\n", err)
		return 1
	}
	return 0
}
