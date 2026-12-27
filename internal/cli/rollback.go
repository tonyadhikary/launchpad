package cli

import (
	"github.com/spf13/cobra"

	"github.com/tonyadhikary/launchpad/internal/run"
)

func newRollback(r run.Runner) *cobra.Command {
	return &cobra.Command{
		Use:   "rollback NAME",
		Short: "Go back to the version before this one",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			m, err := manager(cmd, r, false)
			if err != nil {
				return err
			}
			from, to, err := m.Rollback(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if from == to {
				cmd.Printf("✓ %s is back at %s\n", args[0], short(to))
				return nil
			}
			cmd.Printf("✓ %s went from %s back to %s\n", args[0], short(from), short(to))
			return nil
		},
	}
}
