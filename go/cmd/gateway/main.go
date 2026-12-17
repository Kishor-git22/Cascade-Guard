// Command gateway is the CascadeGuard public HTTP API: rate limit, daily USD cap,
// LLM client and dashboard. It calls the Rust core over gRPC.
package main

import (
	"fmt"
	"os"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "gateway: %v\n", err)
		os.Exit(1)
	}
}

// run holds the command's logic so it can be tested; it is a placeholder for now.
func run() error {
	return nil
}
