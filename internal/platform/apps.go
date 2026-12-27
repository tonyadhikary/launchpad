package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tonyadhikary/launchpad/internal/cluster"
)

const refreshAnnotation = "argocd.argoproj.io/refresh"

// pollEvery and listLimit are variables so that tests do not have to wait.
var (
	pollEvery = 3 * time.Second
	listLimit = 90 * time.Second
)

type application struct {
	Metadata struct {
		Name        string
		Annotations map[string]string
	}
	Status struct {
		Sync   struct{ Status string }
		Health struct{ Status, Message string }
		// The result of the last attempt to change the cluster.
		OperationState struct{ Phase, Message string }
		Conditions     []struct{ Type, Message string }
	}
}

// Ready reports whether launchpad up has finished in a cluster that answers.
func (p Platform) Ready(ctx context.Context) error {
	if !cluster.Answers(ctx, p.Run) {
		return errors.New("the cluster is not running. Run launchpad up first")
	}
	if _, err := p.kubectl(ctx, "", "get", "applicationset", "services", "-n", argoNamespace, "-o", "name"); err != nil {
		return fmt.Errorf("the cluster is not complete. Run launchpad up first (%w)", err)
	}
	return nil
}

// RefreshApp makes Argo CD look at Git now. By itself it can take two minutes.
func (p Platform) RefreshApp(ctx context.Context, name string) error {
	_, err := p.kubectl(ctx, "", "annotate", "application", name, "-n", argoNamespace, refreshAnnotation+"=normal", "--overwrite")
	return err
}

// RefreshServiceList makes Argo CD read the launchpad-state repository now.
func (p Platform) RefreshServiceList(ctx context.Context) error {
	_, err := p.kubectl(ctx, "", "annotate", "applicationset", "services", "-n", argoNamespace, "argocd.argoproj.io/application-set-refresh=true", "--overwrite")
	return err
}

// RetryIfFailed starts an update again that Argo CD has given up on.
func (p Platform) RetryIfFailed(ctx context.Context, name string) error {
	app, err := p.application(ctx, name)
	if err != nil {
		return err
	}
	if phase := app.Status.OperationState.Phase; phase != "Failed" && phase != "Error" {
		return nil
	}
	_, err = p.kubectl(ctx, "", "patch", "application", name, "-n", argoNamespace, "--type", "merge", "-p", `{"operation":{"sync":{}}}`)
	return err
}

// Applications lists the names of everything that Argo CD runs.
func (p Platform) Applications(ctx context.Context) ([]string, error) {
	out, err := p.kubectl(ctx, "", "get", "applications", "-n", argoNamespace, "-o", "json")
	if err != nil {
		return nil, err
	}
	var list struct{ Items []application }
	if out != "" {
		if err := json.Unmarshal([]byte(out), &list); err != nil {
			return nil, fmt.Errorf("reading the applications: %w", err)
		}
	}
	var names []string
	for _, app := range list.Items {
		names = append(names, app.Metadata.Name)
	}
	return names, nil
}

// WaitForApp waits until Argo CD reports the application as synced and healthy.
func (p Platform) WaitForApp(ctx context.Context, name string, timeout time.Duration) error {
	last := "no answer yet"
	err := Wait(ctx, timeout, pollEvery, func(ctx context.Context) bool {
		ready, detail := p.appStatus(ctx, name)
		// An answer cut short by the limit says nothing about the application.
		if ctx.Err() == nil {
			last = detail
		}
		return ready
	})
	if errors.Is(err, ErrWaited) {
		return fmt.Errorf("%s was not ready after %s: %s", name, timeout, last)
	}
	return err
}

// ErrWaited means that something did not happen in time.
var ErrWaited = errors.New("it took too long")

// Wait asks again and again until done says yes, or fails with ErrWaited.
func Wait(ctx context.Context, limit, every time.Duration, done func(context.Context) bool) error {
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		if done(limited) {
			return nil
		}
		select {
		case <-limited.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return ErrWaited
		case <-time.After(every):
		}
	}
}

func (p Platform) application(ctx context.Context, name string) (application, error) {
	var app application
	out, err := p.kubectl(ctx, "", "get", "application", name, "-n", argoNamespace, "-o", "json")
	if err != nil {
		return app, err
	}
	if out == "" {
		return app, nil
	}
	if err := json.Unmarshal([]byte(out), &app); err != nil {
		return app, fmt.Errorf("unreadable status of %s: %w", name, err)
	}
	return app, nil
}

// Refusal returns why Argo CD cannot bring the application to what Git asks
// for, for example because of a setting that the chart does not know.
func (p Platform) Refusal(ctx context.Context, name string) string {
	app, err := p.application(ctx, name)
	if err != nil || app.Status.Sync.Status == "Synced" {
		return ""
	}
	var reasons []string
	for _, c := range app.Status.Conditions {
		if strings.HasSuffix(c.Type, "Error") {
			reasons = append(reasons, c.Message)
		}
	}
	if o := app.Status.OperationState; len(reasons) == 0 && (o.Phase == "Failed" || o.Phase == "Error") {
		reasons = append(reasons, o.Message)
	}
	// Helm's own words come last, after the command that was run.
	text := strings.Join(reasons, ". ")
	if i := strings.LastIndex(text, "Error: "); i >= 0 {
		text = text[i+len("Error: "):]
	}
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > 300 {
		text = string(r[:300]) + "..."
	}
	return text
}

func (p Platform) appStatus(ctx context.Context, name string) (ready bool, detail string) {
	app, err := p.application(ctx, name)
	if err != nil {
		return false, err.Error()
	}
	if _, waiting := app.Metadata.Annotations[refreshAnnotation]; waiting {
		return false, "Argo CD has not looked again yet"
	}
	s := app.Status
	if s.Sync.Status == "Synced" && s.Health.Status == "Healthy" {
		return true, ""
	}
	parts := []string{fmt.Sprintf("sync %s, health %s", orUnknown(s.Sync.Status), orUnknown(s.Health.Status))}
	if s.Health.Message != "" {
		parts = append(parts, s.Health.Message)
	}
	if s.OperationState.Phase != "Succeeded" && s.OperationState.Message != "" {
		parts = append(parts, s.OperationState.Message)
	}
	for _, c := range s.Conditions {
		parts = append(parts, c.Message)
	}
	return false, strings.Join(parts, ". ")
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
