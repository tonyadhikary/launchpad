package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/tonyadhikary/launchpad/internal/cluster"
	"github.com/tonyadhikary/launchpad/internal/github"
	"github.com/tonyadhikary/launchpad/internal/platform"
	"github.com/tonyadhikary/launchpad/internal/run"
)

const tokenAttempts = 3

var errNoTerminal = errors.New("a GitHub token is needed. Run this command in a terminal, where you can type it")

// upDeps holds what tests replace.
var upDeps = struct {
	apiURL     string
	readSecret func() (string, error)
	waitForWeb func(context.Context) error
}{github.APIURL, readFromTerminal, cluster.WaitForWeb}

// readFromTerminal reads a line without showing it.
func readFromTerminal() (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errNoTerminal
	}
	secret, err := term.ReadPassword(fd)
	return string(secret), err
}

func newUp(r run.Runner) *cobra.Command {
	var newToken bool
	cmd := &cobra.Command{
		Use:   "up",
		Short: "Create the local cluster and everything in it, or finish an earlier attempt",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return up(cmd, r, newToken)
		},
	}
	cmd.Flags().BoolVar(&newToken, "new-token", false, "replace the stored GitHub token")
	return cmd
}

func up(cmd *cobra.Command, r run.Runner, newToken bool) error {
	ctx := cmd.Context()
	p := platform.Platform{Run: r}
	steps := []struct {
		doing, done string
		do          func() error
	}{
		{"Checking this computer", "Tools, Docker and your repositories are ready", func() error {
			if err := cluster.CheckTools(ctx, r); err != nil {
				return err
			}
			login, err := r.Run(ctx, run.Cmd{Name: "gh", Args: []string{"api", "user", "--jq", ".login"}})
			if err != nil {
				return err
			}
			p.Owner = strings.TrimSpace(login)
			return p.CheckRepositories(ctx)
		}},
		{"Starting the cluster", "Cluster is running", func() error { return cluster.Ensure(ctx, r) }},
		{"Checking the GitHub token", "A GitHub token is stored. If it has expired, run launchpad up --new-token", func() error { return ensureToken(cmd, p, newToken) }},
		{"Installing Argo CD", "Argo CD is ready", func() error { return p.InstallArgoCD(ctx) }},
		{"Installing monitoring (the first time takes several minutes)", "Prometheus and Grafana are ready", func() error { return p.InstallMonitoring(ctx) }},
		{"Adding your services", "Argo CD is watching your services", func() error { return p.InstallServices(ctx) }},
		{"Waiting for the web addresses", "Web addresses answer", func() error { return upDeps.waitForWeb(ctx) }},
	}
	for _, s := range steps {
		cmd.Println("  " + s.doing + "...")
		if err := s.do(); err != nil {
			return fmt.Errorf("%s failed: %w\n\nNothing needs cleaning up. Run launchpad up again to continue", strings.ToLower(s.doing[:1])+s.doing[1:], err)
		}
		cmd.Println("✓ " + s.done)
	}
	cmd.Printf(`
Dashboard  http://grafana.localhost:%[1]d/d/launchpad-services
Argo CD    http://argocd.localhost:%[1]d
Services   http://<name>.localhost:%[1]d, a minute or two after they are added

Argo CD's user is admin. To see its password, run this in PowerShell:
[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String((kubectl --context %[2]s -n argocd get secret argocd-initial-admin-secret -o 'jsonpath={.data.password}')))
`, cluster.WebPort, cluster.Context)
	return nil
}

// ensureToken asks for the token that lets the cluster download images, unless
// one is stored already.
func ensureToken(cmd *cobra.Command, p platform.Platform, replace bool) error {
	ctx := cmd.Context()
	if !replace {
		stored, err := p.HasPackageToken(ctx)
		if err != nil || stored {
			return err
		}
	}
	cmd.Print(`
  The cluster needs a GitHub token to download your images. Create a classic token
  with only read:packages here:
  https://github.com/settings/tokens/new?scopes=read:packages&description=launchpad
`)
	var refused error
	for range tokenAttempts {
		cmd.Print("  Paste the token (it stays hidden): ")
		token, err := upDeps.readSecret()
		cmd.Println()
		if err != nil {
			return err
		}
		token = strings.TrimSpace(token)
		if token == "" {
			refused = errors.New("nothing was typed")
		} else {
			var login string
			if login, refused = github.Check(ctx, upDeps.apiURL, token); refused == nil {
				return p.StorePackageToken(ctx, login, token)
			}
		}
		cmd.Println("  That did not work: " + refused.Error())
	}
	return refused
}
