package cli

import (
	"bufio"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tonyadhikary/launchpad/internal/cluster"
	"github.com/tonyadhikary/launchpad/internal/run"
)

func newDown(r run.Runner) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "down",
		Short: "Delete the local cluster",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := cluster.CheckDocker(cmd.Context(), r); err != nil {
				return err
			}
			exists, err := cluster.Exists(cmd.Context(), r)
			if err != nil {
				return err
			}
			if !exists {
				cmd.Println("Nothing to delete: there is no launchpad cluster.")
				return nil
			}
			if !yes && !confirm(cmd, "Delete the local cluster and everything running in it? Your Git repositories are not touched.") {
				cmd.Println("Nothing was deleted.")
				return nil
			}
			if err := cluster.Delete(cmd.Context(), r); err != nil {
				return err
			}
			cmd.Println("Cluster deleted. Run launchpad up to create it again.")
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask first")
	return cmd
}

// confirm treats anything except a clear yes as no.
func confirm(cmd *cobra.Command, question string) bool {
	fmt.Fprint(cmd.OutOrStdout(), question+" [y/N] ")
	answer, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true
	}
	return false
}
