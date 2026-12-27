// Package cli defines the launchpad commands and what they print.
package cli

import (
	"io"

	"github.com/spf13/cobra"

	"github.com/tonyadhikary/launchpad/internal/run"
)

const Version = "0.3.1"

// NewRoot builds the launchpad command. Tests pass a fake runner.
func NewRoot(r run.Runner, in io.Reader, out io.Writer) *cobra.Command {
	root := &cobra.Command{
		Use:           "launchpad",
		Short:         "Create and run services on a local Kubernetes cluster",
		Version:       Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetIn(in)
	root.SetOut(out)
	root.AddCommand(newUp(r), newDown(r), newNew(r), newStatus(r), newRollback(r), newDelete(r))
	return root
}
