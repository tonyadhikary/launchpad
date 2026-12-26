package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/tonyadhikary/launchpad/internal/cli"
	"github.com/tonyadhikary/launchpad/internal/run"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := cli.NewRoot(run.Exec{}, os.Stdin, os.Stdout).ExecuteContext(ctx)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}
