package cluster

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tonyadhikary/launchpad/internal/run"
)

const (
	listRunning = `[{"name":"other","serversCount":1,"serversRunning":0},{"name":"launchpad","serversCount":1,"serversRunning":1}]`
	listStopped = `[{"name":"launchpad","serversCount":1,"serversRunning":0}]`
	listMissing = `[{"name":"other","serversCount":1,"serversRunning":1}]`
)

func line(c run.Cmd) string { return strings.Join(append([]string{c.Name}, c.Args...), " ") }

func lines(f *run.Fake) []string {
	var out []string
	for _, c := range f.Calls {
		out = append(out, line(c))
	}
	return out
}

func listing(json string) *run.Fake {
	return &run.Fake{Reply: func(c run.Cmd) (string, error) {
		if strings.HasPrefix(line(c), "k3d cluster list") {
			return json, nil
		}
		return "", nil
	}}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func usePort(t *testing.T, port int) {
	t.Helper()
	old := webPort
	webPort = port
	t.Cleanup(func() { webPort = old })
}

func TestCheckToolsNamesEveryMissingTool(t *testing.T) {
	f := &run.Fake{Reply: func(c run.Cmd) (string, error) {
		if c.Name == "k3d" || c.Name == "helm" {
			return "", fmt.Errorf("%s: %w", c.Name, run.ErrNotFound)
		}
		return "", nil
	}}
	err := CheckTools(context.Background(), f)
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"winget install -e --id k3d.k3d", "winget install -e --id Helm.Helm"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "GitHub.cli") {
		t.Errorf("error names a tool that is installed: %v", err)
	}
}

func TestCheckToolsDockerStuck(t *testing.T) {
	f := &run.Fake{Reply: func(c run.Cmd) (string, error) {
		if c.Name == "docker" {
			return "", fmt.Errorf("docker: %w", run.ErrTimeout)
		}
		return "", nil
	}}
	err := CheckTools(context.Background(), f)
	if err == nil || !strings.Contains(err.Error(), "Docker is open but its engine is not responding") {
		t.Errorf("got %v", err)
	}
	for _, c := range f.Calls {
		if c.Name == "docker" && c.Timeout != 10*time.Second {
			t.Errorf("docker timeout is %v", c.Timeout)
		}
	}
}

func TestCheckToolsDockerClosed(t *testing.T) {
	f := &run.Fake{Reply: func(c run.Cmd) (string, error) {
		if c.Name == "docker" {
			return "", errors.New("cannot connect")
		}
		return "", nil
	}}
	err := CheckTools(context.Background(), f)
	if err == nil || !strings.Contains(err.Error(), "Open Docker Desktop") {
		t.Errorf("got %v", err)
	}
}

func TestCheckToolsNotSignedIn(t *testing.T) {
	f := &run.Fake{Reply: func(c run.Cmd) (string, error) {
		if line(c) == "gh auth status" {
			return "", errors.New("exit status 1")
		}
		return "", nil
	}}
	err := CheckTools(context.Background(), f)
	if err == nil || !strings.Contains(err.Error(), "gh auth login") {
		t.Errorf("got %v", err)
	}
}

func TestCheckPortTaken(t *testing.T) {
	// Windows lets a program bind 127.0.0.1 while another holds the same port
	// on every address, so both cases need checking.
	for _, host := range []string{"127.0.0.1", "0.0.0.0"} {
		l, err := net.Listen("tcp4", host+":0")
		if err != nil {
			t.Fatal(err)
		}
		port := l.Addr().(*net.TCPAddr).Port
		err = CheckPort(port)
		l.Close()
		if err == nil || !strings.Contains(err.Error(), strconv.Itoa(port)) {
			t.Errorf("%s: got %v", host, err)
		}
	}
}

func TestCheckPortFree(t *testing.T) {
	if err := CheckPort(freePort(t)); err != nil {
		t.Error(err)
	}
}

func TestEnsureMissing(t *testing.T) {
	usePort(t, freePort(t))
	f := listing(listMissing)
	if err := Ensure(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	last := f.Calls[len(f.Calls)-1]
	if line(last) != "k3d cluster create --config -" {
		t.Errorf("last call was %q", line(last))
	}
	for _, want := range []string{"rancher/k3s:v1.37.4-k3s1", "127.0.0.1:8080:80", "switchCurrentContext: false"} {
		if !strings.Contains(last.Stdin, want) {
			t.Errorf("cluster settings lack %q", want)
		}
	}
}

func TestEnsureMissingPortTaken(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	usePort(t, l.Addr().(*net.TCPAddr).Port)
	f := listing(listMissing)
	if err := Ensure(context.Background(), f); err == nil {
		t.Error("expected an error")
	}
	for _, got := range lines(f) {
		if strings.Contains(got, "create") {
			t.Errorf("ran %q although the port is taken", got)
		}
	}
}

func TestEnsureStopped(t *testing.T) {
	usePort(t, freePort(t))
	f := listing(listStopped)
	if err := Ensure(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	if want := []string{"k3d cluster list -o json", "k3d cluster start launchpad"}; !slices.Equal(lines(f), want) {
		t.Errorf("got %q, want %q", lines(f), want)
	}
}

func TestEnsureRunning(t *testing.T) {
	// The cluster itself holds the port while it runs, so checking it would fail.
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	usePort(t, l.Addr().(*net.TCPAddr).Port)
	f := listing(listRunning)
	if err := Ensure(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	if want := []string{"k3d cluster list -o json"}; !slices.Equal(lines(f), want) {
		t.Errorf("got %q, want %q", lines(f), want)
	}
}
