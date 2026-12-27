package cli

import (
	"github.com/spf13/cobra"

	"github.com/tonyadhikary/launchpad/internal/run"
)

func newDelete(r run.Runner) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete NAME",
		Short: "Stop a service and archive its repository",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			m, err := managerWithoutDocker(cmd, r, yes)
			if err != nil {
				return err
			}
			return declined(cmd, m.Delete(cmd.Context(), args[0]))
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask first")
	return cmd
}
