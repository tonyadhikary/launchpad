package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/tonyadhikary/launchpad/internal/cluster"
	"github.com/tonyadhikary/launchpad/internal/github"
	"github.com/tonyadhikary/launchpad/internal/platform"
	"github.com/tonyadhikary/launchpad/internal/run"
	"github.com/tonyadhikary/launchpad/internal/service"
)

func newNew(r run.Runner) *cobra.Command {
	var yes bool
	var template string
	cmd := &cobra.Command{
		Use:   "new NAME",
		Short: "Create a service and run it, or finish an earlier attempt",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if template != "python" {
				return fmt.Errorf("there is no template %q. The only one is python", template)
			}
			if err := service.CheckName(args[0]); err != nil {
				return err
			}
			m, err := manager(cmd, r, yes)
			if err != nil {
				return err
			}
			return declined(cmd, m.New(cmd.Context(), args[0]))
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask first")
	cmd.Flags().StringVar(&template, "template", "python", "the kind of service")
	return cmd
}

// manager prepares what the commands that need the cluster have in common.
func manager(cmd *cobra.Command, r run.Runner, yes bool) (service.Manager, error) {
	if err := cluster.CheckTools(cmd.Context(), r); err != nil {
		return service.Manager{}, err
	}
	return managerWithoutDocker(cmd, r, yes)
}

func managerWithoutDocker(cmd *cobra.Command, r run.Runner, yes bool) (service.Manager, error) {
	ctx := cmd.Context()
	if err := cluster.CheckInstalled(r); err != nil {
		return service.Manager{}, err
	}
	owner, err := github.Login(ctx, r)
	if err != nil {
		return service.Manager{}, err
	}
	p := platform.Platform{Run: r, Owner: owner}
	return service.Manager{
		GitHub:     github.Client{Run: r, Owner: owner},
		Platform:   p,
		Release:    "v" + Version,
		CheckToken: func(ctx context.Context) error { return checkStoredToken(ctx, cmd, p) },
		Get:        service.Get,
		Confirm:    func(question string) bool { return yes || confirm(cmd, question) },
		Say:        func(line string) { cmd.Println(line) },
	}, nil
}

func checkStoredToken(ctx context.Context, cmd *cobra.Command, p platform.Platform) error {
	token, err := p.StoredToken(ctx)
	if err != nil {
		return err
	}
	if token == "" {
		return errors.New("the cluster has no GitHub token. Run launchpad up first")
	}
	_, err = checkToken(ctx, p, token)
	if errors.Is(err, github.ErrCannotCheck) {
		cmd.Println("  GitHub could not check the stored token, so it may have expired. Continuing with it")
		return nil
	}
	if err != nil {
		return fmt.Errorf("the stored GitHub token no longer works (%w). Replace it with launchpad up --new-token", err)
	}
	return nil
}

// declined makes a no from the person a normal end.
func declined(cmd *cobra.Command, err error) error {
	if errors.Is(err, service.ErrDeclined) {
		cmd.Println("Nothing was changed.")
		return nil
	}
	return err
}
