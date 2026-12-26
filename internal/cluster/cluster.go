// Package cluster manages the local Kubernetes cluster, which k3d runs in Docker.
package cluster

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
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

type State int

const (
	Missing State = iota
	Stopped
	Running
)

var tools = []struct {
	name, wingetID string
	args           []string
}{
	{"docker", "Docker.DockerDesktop", []string{"--version"}},
	{"kubectl", "Kubernetes.kubectl", []string{"version", "--client"}},
	{"k3d", "k3d.k3d", []string{"version"}},
	{"helm", "Helm.Helm", []string{"version"}},
	{"gh", "GitHub.cli", []string{"--version"}},
}

const checkTimeout = 10 * time.Second

// CheckTools reports every missing program at once, then checks that Docker
// responds and that the GitHub CLI is signed in.
func CheckTools(ctx context.Context, r run.Runner) error {
	var missing []string
	for _, t := range tools {
		_, err := r.Run(ctx, run.Cmd{Name: t.name, Args: t.args, Timeout: checkTimeout})
		if errors.Is(err, run.ErrNotFound) {
			missing = append(missing, fmt.Sprintf("  %s: winget install -e --id %s", t.name, t.wingetID))
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("these programs are missing. Install them, then open a new terminal:\n%s", strings.Join(missing, "\n"))
	}

	_, err := r.Run(ctx, run.Cmd{
		Name:    "docker",
		Args:    []string{"version", "--format", "{{.Server.Version}}"},
		Timeout: checkTimeout,
	})
	if errors.Is(err, run.ErrTimeout) {
		return errors.New("Docker is open but its engine is not responding. Restart Docker Desktop and try again")
	}
	if err != nil {
		return fmt.Errorf("Docker is not running. Open Docker Desktop, wait until it is ready, and try again (%w)", err)
	}

	if _, err := r.Run(ctx, run.Cmd{Name: "gh", Args: []string{"auth", "status"}, Timeout: checkTimeout}); err != nil {
		return fmt.Errorf("the GitHub CLI is not signed in. Run: gh auth login -s workflow (%w)", err)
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

func GetState(ctx context.Context, r run.Runner) (State, error) {
	out, err := r.Run(ctx, run.Cmd{Name: "k3d", Args: []string{"cluster", "list", "-o", "json"}, Timeout: 30 * time.Second})
	if err != nil {
		return Missing, fmt.Errorf("listing clusters: %w", err)
	}
	var clusters []struct {
		Name           string `json:"name"`
		ServersCount   int    `json:"serversCount"`
		ServersRunning int    `json:"serversRunning"`
	}
	if err := json.Unmarshal([]byte(out), &clusters); err != nil {
		return Missing, fmt.Errorf("reading the cluster list: %w", err)
	}
	for _, c := range clusters {
		if c.Name != Name {
			continue
		}
		if c.ServersRunning < c.ServersCount {
			return Stopped, nil
		}
		return Running, nil
	}
	return Missing, nil
}

// Ensure leaves the cluster running, whether it is missing, stopped or
// already up.
func Ensure(ctx context.Context, r run.Runner) error {
	state, err := GetState(ctx, r)
	if err != nil || state == Running {
		return err
	}
	if err := CheckPort(webPort); err != nil {
		return err
	}
	if state == Stopped {
		_, err = r.Run(ctx, run.Cmd{Name: "k3d", Args: []string{"cluster", "start", Name}, Timeout: 5 * time.Minute})
		return err
	}
	_, err = r.Run(ctx, run.Cmd{
		Name:    "k3d",
		Args:    []string{"cluster", "create", "--config", "-"},
		Stdin:   config,
		Timeout: 10 * time.Minute,
	})
	return err
}

func Delete(ctx context.Context, r run.Runner) error {
	_, err := r.Run(ctx, run.Cmd{Name: "k3d", Args: []string{"cluster", "delete", Name}})
	return err
}
