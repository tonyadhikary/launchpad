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

const attempts = 3

var errNoTerminal = errors.New("this needs an answer. Run the command in a terminal, where you can type it")

// upDeps holds what tests replace.
var upDeps = struct {
	apiURL     string
	readSecret func() (string, error)
	waitForWeb func(context.Context) error
	// checkWebhook asks Discord.
	checkWebhook func(context.Context, string) error
}{github.APIURL, readFromTerminal, cluster.WaitForWeb, github.CheckWebhook}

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
	var newToken, newWebhook bool
	cmd := &cobra.Command{
		Use:   "up",
		Short: "Create the local cluster and everything in it, or finish an earlier attempt",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return up(cmd, r, newToken, newWebhook)
		},
	}
	cmd.Flags().BoolVar(&newToken, "new-token", false, "replace the stored GitHub token")
	cmd.Flags().BoolVar(&newWebhook, "new-webhook", false, "set or replace the Discord webhook for alerts")
	return cmd
}

func up(cmd *cobra.Command, r run.Runner, newToken, newWebhook bool) error {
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
			owner, err := github.Login(ctx, r)
			if err != nil {
				return err
			}
			p.Owner = owner
			return p.CheckRepositories(ctx)
		}},
		{"Starting the cluster", "Cluster is running", func() error { return cluster.Ensure(ctx, r) }},
		{"Checking the GitHub token", "GitHub token stored", func() error { return ensureToken(cmd, p, newToken) }},
		{"Checking the alert settings", "Alert settings stored", func() error { return ensureWebhook(cmd, p, newWebhook) }},
		{"Installing Argo CD", "Argo CD is ready", func() error { return p.InstallArgoCD(ctx) }},
		{"Installing monitoring (the first time takes several minutes)", "Prometheus and Grafana are ready", func() error { return p.InstallMonitoring(ctx) }},
		{"Installing Argo Rollouts", "Argo Rollouts is ready", func() error { return p.InstallRollouts(ctx) }},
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
// one that works is stored already.
func ensureToken(cmd *cobra.Command, p platform.Platform, replace bool) error {
	ctx := cmd.Context()
	if !replace {
		stored, err := p.StoredToken(ctx)
		if err != nil {
			return err
		}
		if stored != "" {
			_, err := checkToken(ctx, p, stored)
			if errors.Is(err, github.ErrCannotCheck) {
				cmd.Println("  GitHub could not check the stored token, so it may have expired. Continuing with it")
				return nil
			}
			if err == nil {
				return nil
			}
			cmd.Println("  The stored token no longer works: " + err.Error())
		}
	}
	cmd.Print(`
  The cluster needs a GitHub token to download your images. Create a classic token
  with only read:packages here:
  https://github.com/settings/tokens/new?scopes=read:packages&description=launchpad
`)
	return ask(cmd, "Paste the token (it stays hidden): ", func(token string) error {
		if token == "" {
			return errors.New("nothing was typed")
		}
		login, err := checkToken(ctx, p, token)
		if err != nil {
			return err
		}
		return p.StorePackageToken(ctx, login, token)
	})
}

// checkToken also refuses a token of another account, which cannot read the
// owner's private images.
func checkToken(ctx context.Context, p platform.Platform, token string) (string, error) {
	login, err := github.Check(ctx, upDeps.apiURL, token)
	if err == nil && !strings.EqualFold(login, p.Owner) {
		return "", fmt.Errorf("this token belongs to %s, but the GitHub CLI is signed in as %s", login, p.Owner)
	}
	return login, err
}

// ensureWebhook asks once where to send alerts. Discord is optional, so no
// answer is an answer too.
func ensureWebhook(cmd *cobra.Command, p platform.Platform, replace bool) error {
	ctx := cmd.Context()
	if !replace {
		address, stored, err := p.StoredWebhook(ctx)
		if err != nil {
			return err
		}
		if stored {
			// This version of Launchpad may send other alerts than the last one.
			return p.StoreAlertSettings(ctx, address)
		}
	}
	cmd.Print(`
  Launchpad can send alerts to a Discord channel. In Discord, open the channel's
  settings, then Integrations, Webhooks, New Webhook, Copy Webhook URL.
`)
	without := func() error {
		cmd.Println("  Continuing without Discord. To add it later, run launchpad up --new-webhook")
		return p.StoreAlertSettings(ctx, "")
	}
	err := ask(cmd, "Paste the webhook (it stays hidden), or press Enter to skip: ", func(address string) error {
		if address == "" {
			return without()
		}
		if err := upDeps.checkWebhook(ctx, address); err != nil {
			return err
		}
		return p.StoreAlertSettings(ctx, address)
	})
	if errors.Is(err, errNoTerminal) && !replace {
		return without()
	}
	return err
}

// ask reads a secret and hands it to use, up to three times.
func ask(cmd *cobra.Command, question string, use func(string) error) error {
	var refused error
	for range attempts {
		cmd.Print("  " + question)
		secret, err := upDeps.readSecret()
		cmd.Println()
		if err != nil {
			return err
		}
		if refused = use(strings.TrimSpace(secret)); refused == nil || cmd.Context().Err() != nil {
			return refused
		}
		cmd.Println("  That did not work: " + refused.Error())
	}
	return refused
}
