package cli

import (
	"github.com/spf13/cobra"

	"github.com/tonyadhikary/launchpad/internal/run"
)

func newStatus(r run.Runner) *cobra.Command {
	return &cobra.Command{
		Use:   "status [NAME]",
		Short: "Show what runs, and why a new version does not",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			m, err := manager(cmd, r, false)
			if err != nil {
				return err
			}
			name := ""
			if len(args) > 0 {
				name = args[0]
			}
			all, err := m.Status(cmd.Context(), name)
			if err != nil {
				return err
			}
			if len(all) == 0 {
				cmd.Println("There are no services yet. Create one with launchpad new NAME.")
				return nil
			}
			width := 0
			for _, s := range all {
				width = max(width, len(s.Name))
			}
			for _, s := range all {
				if s.Running == "" {
					cmd.Printf("%-*s   not running\n", width, s.Name)
				} else {
					cmd.Printf("%-*s   running %s   healthy\n", width, s.Name, short(s.Running))
				}
				release := short(s.Wanted)
				if s.Settings {
					release = "the new settings"
				}
				if s.Rejected != "" {
					cmd.Printf("%*s   rejected %s: %s\n", width, "", release, s.Reason)
				}
				switch {
				case s.Healthy:
				case s.Releasing:
					cmd.Printf("%*s   releasing %s: %s\n", width, "", release, s.Problem)
				case s.Wanted == "" || s.Wanted == s.Running || s.Rejected != "":
					cmd.Printf("%*s   %s\n", width, "", s.Problem)
				default:
					cmd.Printf("%*s   waiting for %s: %s\n", width, "", short(s.Wanted), s.Problem)
				}
			}
			return nil
		},
	}
}

func short(version string) string { return version[:min(7, len(version))] }
