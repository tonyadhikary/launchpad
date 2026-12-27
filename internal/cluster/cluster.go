// Package cluster manages the local Kubernetes cluster, which k3d runs in Docker.
package cluster

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tonyadhikary/launchpad/internal/run"
)

const (
	Name    = "launchpad"
	Context = "k3d-launchpad"
	WebPort = 8080
)

//go:embed k3d.yaml
var config string

// webPort is a variable so that tests can use a free port.
var webPort = WebPort

// How long Kubernetes may take to answer after a start, and how often to ask.
var apiLimit, apiEvery = time.Minute, time.Second

var tools = []struct{ name, wingetID string }{
	{"docker", "Docker.DockerDesktop"},
	{"kubectl", "Kubernetes.kubectl"},
	{"k3d", "k3d.k3d"},
	{"helm", "Helm.Helm"},
	{"gh", "GitHub.cli"},
}

// CheckTools also checks that Docker responds.
func CheckTools(ctx context.Context, r run.Runner) error {
	if err := CheckInstalled(r); err != nil {
		return err
	}
	return CheckDocker(ctx, r)
}

// CheckInstalled reports every missing program at once.
func CheckInstalled(r run.Runner) error {
	var missing []string
	for _, t := range tools {
		if !r.Has(t.name) {
			missing = append(missing, fmt.Sprintf("  %s: winget install -e --id %s", t.name, t.wingetID))
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("these programs are missing. Install them, then open a new terminal:\n%s", strings.Join(missing, "\n"))
	}
	return nil
}

// CheckDocker must come before any k3d command, because k3d hangs when
// Docker's engine is stuck.
func CheckDocker(ctx context.Context, r run.Runner) error {
	_, err := r.Run(ctx, run.Cmd{
		Name:    "docker",
		Args:    []string{"version", "--format", "{{.Server.Version}}"},
		Timeout: 8 * time.Second,
	})
	if errors.Is(err, run.ErrTimeout) {
		return errors.New("Docker is open but its engine is not responding. Restart Docker Desktop and try again")
	}
	if err != nil {
		return fmt.Errorf("Docker is not running. Open Docker Desktop, wait until it is ready, and try again (%w)", err)
	}
	return nil
}

// CheckPort reports whether another program already uses the port.
func CheckPort(port int) error {
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	taken := fmt.Errorf("port %d is already used by another program. Close that program and try again", port)
	// Connecting finds programs that listen on every address. Windows would
	// still allow the Listen below in that case.
	if conn, err := net.DialTimeout("tcp", address, time.Second); err == nil {
		conn.Close()
		return taken
	}
	l, err := net.Listen("tcp", address)
	if err != nil {
		return taken
	}
	return l.Close()
}

// status tells which parts of the cluster exist and run. Docker restarts each
// part by itself, so one can run without the other.
type status struct {
	exists, server, web bool
}

func getStatus(ctx context.Context, r run.Runner) (status, error) {
	out, err := r.Run(ctx, run.Cmd{Name: "k3d", Args: []string{"cluster", "list", "-o", "json"}, Timeout: 30 * time.Second})
	if err != nil {
		return status{}, fmt.Errorf("listing clusters: %w", err)
	}
	var clusters []struct {
		Name  string
		Nodes []struct {
			Role  string
			State struct{ Running bool }
		}
	}
	if err := json.Unmarshal([]byte(out), &clusters); err != nil {
		return status{}, fmt.Errorf("reading the cluster list: %w", err)
	}
	var s status
	for _, c := range clusters {
		if c.Name != Name {
			continue
		}
		s.exists = true
		for _, n := range c.Nodes {
			switch n.Role {
			case "server":
				s.server = n.State.Running
			case "loadbalancer":
				s.web = n.State.Running
			}
		}
	}
	return s, nil
}

func Exists(ctx context.Context, r run.Runner) (bool, error) {
	s, err := getStatus(ctx, r)
	return s.exists, err
}

// Ensure leaves the cluster running and answering, whether it is missing,
// stopped, half made or already up.
func Ensure(ctx context.Context, r run.Runner) error {
	s, err := getStatus(ctx, r)
	if err != nil {
		return err
	}
	if s.exists {
		finished, err := hasContext(ctx, r)
		if err != nil {
			return err
		}
		if finished && s.server && s.web {
			return waitForAPI(ctx, r)
		}
		// The cluster's own load balancer holds the port while it runs.
		if !s.web {
			if err := CheckPort(webPort); err != nil {
				return err
			}
		}
		_, err = r.Run(ctx, run.Cmd{Name: "k3d", Args: []string{"cluster", "start", Name}, Timeout: 5 * time.Minute})
		if err == nil {
			if !finished {
				if _, err := r.Run(ctx, run.Cmd{Name: "k3d", Args: []string{"kubeconfig", "merge", Name,
					"--kubeconfig-merge-default", "--kubeconfig-switch-context=false"}}); err != nil {
					return err
				}
			}
			return waitForAPI(ctx, r)
		}
		if finished || ctx.Err() != nil {
			return err
		}
		// An earlier attempt stopped before k3d had written the load balancer's
		// settings. Starting cannot repair that, and nothing is in it yet, so
		// carry on and create it again.
	} else if err := CheckPort(webPort); err != nil {
		return err
	}
	// This also removes what k3d does not list as a cluster: an attempt that
	// stopped very early leaves a network, and k3d then refuses to create.
	if err := Delete(ctx, r); err != nil {
		return fmt.Errorf("removing a half-made cluster: %w", err)
	}
	if _, err := r.Run(ctx, run.Cmd{
		Name:    "k3d",
		Args:    []string{"cluster", "create", "--config", "-"},
		Stdin:   config,
		Timeout: 10 * time.Minute,
	}); err != nil {
		return err
	}
	return waitForAPI(ctx, r)
}

// hasContext reports whether kubectl knows the cluster. k3d adds that entry as
// the last step of creating one.
func hasContext(ctx context.Context, r run.Runner) (bool, error) {
	out, err := r.Run(ctx, run.Cmd{Name: "kubectl", Args: []string{"config", "get-contexts", "-o", "name"}, Timeout: 10 * time.Second})
	if err != nil {
		return false, fmt.Errorf("reading the kubectl settings: %w", err)
	}
	return slices.Contains(strings.Fields(out), Context), nil
}

// Answers reports whether Kubernetes answers now, without waiting for it.
func Answers(ctx context.Context, r run.Runner) bool {
	_, err := r.Run(ctx, readyz)
	return err == nil
}

var readyz = run.Cmd{
	Name:    "kubectl",
	Args:    []string{"--context", Context, "get", "--raw", "/readyz"},
	Timeout: 5 * time.Second,
}

func waitForAPI(ctx context.Context, r run.Runner) error {
	limited, cancel := context.WithTimeout(ctx, apiLimit)
	defer cancel()
	for {
		_, err := r.Run(limited, readyz)
		if err == nil {
			return nil
		}
		select {
		case <-limited.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("the cluster runs, but Kubernetes does not answer. If trying again does not help, run launchpad down first (%w)", err)
		case <-time.After(apiEvery):
		}
	}
}

func Delete(ctx context.Context, r run.Runner) error {
	_, err := r.Run(ctx, run.Cmd{Name: "k3d", Args: []string{"cluster", "delete", Name}})
	return err
}
