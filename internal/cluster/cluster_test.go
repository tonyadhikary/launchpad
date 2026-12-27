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

// cluster describes the launchpad cluster the way k3d lists it.
func listed(server, web bool) string {
	return fmt.Sprintf(`[{"name":"other","nodes":[{"role":"server","State":{"Running":false}}]},
		{"name":"launchpad","nodes":[{"role":"loadbalancer","State":{"Running":%v}},{"role":"server","State":{"Running":%v}}]}]`, web, server)
}

const listMissing = `[{"name":"other","nodes":[{"role":"server","State":{"Running":true}}]}]`

func line(c run.Cmd) string { return strings.Join(append([]string{c.Name}, c.Args...), " ") }

func lines(f *run.Fake) []string {
	var out []string
	for _, c := range f.Calls {
		out = append(out, line(c))
	}
	return out
}

// fakeCluster answers like k3d and kubectl. Keys of fail are parts of a command
// line that must not work.
func fakeCluster(list string, finished bool, fail ...string) *run.Fake {
	return &run.Fake{Reply: func(c run.Cmd) (string, error) {
		for _, part := range fail {
			if strings.Contains(line(c), part) {
				return "", errors.New("it broke")
			}
		}
		switch {
		case strings.HasPrefix(line(c), "k3d cluster list"):
			return list, nil
		case strings.HasPrefix(line(c), "kubectl config get-contexts") && finished:
			return "minikube\nk3d-launchpad\n", nil
		case strings.HasPrefix(line(c), "kubectl config get-contexts"):
			return "minikube\n", nil
		}
		return "", nil
	}}
}

// changes lists the calls that change the cluster or the kubeconfig.
func changes(f *run.Fake) []string {
	var out []string
	for _, l := range lines(f) {
		if strings.HasPrefix(l, "k3d ") && !strings.HasPrefix(l, "k3d cluster list") {
			out = append(out, l)
		}
	}
	return out
}

func quick(t *testing.T) {
	t.Helper()
	oldLimit, oldEvery := apiLimit, apiEvery
	apiLimit, apiEvery = 30*time.Millisecond, time.Millisecond
	t.Cleanup(func() { apiLimit, apiEvery = oldLimit, oldEvery })
}

// takePort holds webPort, as another program or the cluster itself would.
func takePort(t *testing.T) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	usePort(t, l.Addr().(*net.TCPAddr).Port)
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
	f := &run.Fake{Missing: []string{"k3d", "helm"}}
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

// A stuck engine hangs every program that asks it something, k3d included, and
// the person must hear about it within 10 seconds.
func TestCheckToolsDockerStuck(t *testing.T) {
	var waited time.Duration
	f := &run.Fake{Reply: func(c run.Cmd) (string, error) {
		if c.Name == "k3d" || line(c) == "docker version --format {{.Server.Version}}" {
			waited += c.Timeout
			return "", fmt.Errorf("%s: %w", c.Name, run.ErrTimeout)
		}
		return "", nil
	}}
	err := CheckTools(context.Background(), f)
	if err == nil || !strings.Contains(err.Error(), "Docker is open but its engine is not responding") {
		t.Errorf("got %v", err)
	}
	if waited == 0 || waited >= 10*time.Second {
		t.Errorf("waited %v", waited)
	}
}

func TestCheckToolsDockerClosed(t *testing.T) {
	f := &run.Fake{Reply: func(c run.Cmd) (string, error) {
		if line(c) == "docker version --format {{.Server.Version}}" {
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
	f := fakeCluster(listMissing, false)
	if err := Ensure(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	// An attempt that stopped very early leaves only a network. k3d does not list
	// that as a cluster, but refuses to create one until it is deleted.
	if want := []string{"k3d cluster delete launchpad", "k3d cluster create --config -"}; !slices.Equal(changes(f), want) {
		t.Fatalf("got %q, want %q", changes(f), want)
	}
	for _, c := range f.Calls {
		if c.Stdin == "" {
			continue
		}
		// Only this computer may reach the cluster, so both addresses matter.
		for _, want := range []string{"rancher/k3s:v1.37.4-k3s1", "127.0.0.1:8080:80", `hostIP: "127.0.0.1"`, "switchCurrentContext: false"} {
			if !strings.Contains(c.Stdin, want) {
				t.Errorf("cluster settings lack %q", want)
			}
		}
	}
	if last := lines(f)[len(f.Calls)-1]; !strings.Contains(last, "/readyz") {
		t.Errorf("did not wait for Kubernetes, last call was %q", last)
	}
}

func TestEnsurePortTaken(t *testing.T) {
	for name, list := range map[string]string{
		"missing":                  listMissing,
		"stopped":                  listed(false, false),
		"load balancer is stopped": listed(true, false),
	} {
		t.Run(name, func(t *testing.T) {
			takePort(t)
			f := fakeCluster(list, true)
			err := Ensure(context.Background(), f)
			if err == nil || !strings.Contains(err.Error(), "already used by another program") {
				t.Errorf("got %v", err)
			}
			if got := changes(f); len(got) > 0 {
				t.Errorf("ran %q although the port is taken", got)
			}
		})
	}
}

func TestEnsureStopped(t *testing.T) {
	for name, list := range map[string]string{
		"everything":         listed(false, false),
		"only load balancer": listed(true, false),
	} {
		t.Run(name, func(t *testing.T) {
			usePort(t, freePort(t))
			f := fakeCluster(list, true)
			if err := Ensure(context.Background(), f); err != nil {
				t.Fatal(err)
			}
			if want := []string{"k3d cluster start launchpad"}; !slices.Equal(changes(f), want) {
				t.Errorf("got %q, want %q", changes(f), want)
			}
		})
	}
}

func TestEnsureOnlyServerStopped(t *testing.T) {
	takePort(t) // by the cluster's own load balancer
	f := fakeCluster(listed(false, true), true)
	if err := Ensure(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	if want := []string{"k3d cluster start launchpad"}; !slices.Equal(changes(f), want) {
		t.Errorf("got %q, want %q", changes(f), want)
	}
}

func TestEnsureRunning(t *testing.T) {
	takePort(t) // by the cluster itself
	f := fakeCluster(listed(true, true), true)
	if err := Ensure(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	if got := changes(f); len(got) > 0 {
		t.Errorf("changed a running cluster: %q", got)
	}
}

// k3d adds the kubeconfig entry last, so a cluster without one may be half
// made. Such a cluster cannot be started, only made again.
func TestEnsureReplacesHalfMadeCluster(t *testing.T) {
	usePort(t, freePort(t))
	f := fakeCluster(listed(true, false), false, "cluster start")
	if err := Ensure(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	want := []string{"k3d cluster start launchpad", "k3d cluster delete launchpad", "k3d cluster create --config -"}
	if !slices.Equal(changes(f), want) {
		t.Errorf("got %q, want %q", changes(f), want)
	}
}

func TestEnsureRestoresLostKubeconfig(t *testing.T) {
	takePort(t)
	f := fakeCluster(listed(true, true), false)
	if err := Ensure(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	want := []string{"k3d cluster start launchpad", "k3d kubeconfig merge launchpad --kubeconfig-merge-default --kubeconfig-switch-context=false"}
	if !slices.Equal(changes(f), want) {
		t.Errorf("got %q, want %q", changes(f), want)
	}
}

func TestEnsureNeverDeletesFinishedCluster(t *testing.T) {
	quick(t)
	for _, broken := range []string{"cluster start", "/readyz", "config get-contexts"} {
		t.Run(broken, func(t *testing.T) {
			usePort(t, freePort(t))
			f := fakeCluster(listed(false, false), true, broken)
			if err := Ensure(context.Background(), f); err == nil {
				t.Error("expected an error")
			}
			if strings.Contains(strings.Join(lines(f), "\n"), "delete") {
				t.Error("deleted a finished cluster")
			}
		})
	}
}

func TestEnsureKeepsClusterThatStarts(t *testing.T) {
	takePort(t)
	f := fakeCluster(listed(true, true), false, "kubeconfig merge")
	if err := Ensure(context.Background(), f); err == nil {
		t.Error("expected an error")
	}
	if strings.Contains(strings.Join(lines(f), "\n"), "delete") {
		t.Error("deleted a cluster that works")
	}
}

func TestEnsureInterruptedDeletesNothing(t *testing.T) {
	usePort(t, freePort(t))
	ctx, cancel := context.WithCancel(context.Background())
	f := fakeCluster(listed(false, false), false)
	reply := f.Reply
	f.Reply = func(c run.Cmd) (string, error) {
		if strings.Contains(line(c), "cluster start") {
			cancel()
			return "", ctx.Err()
		}
		return reply(c)
	}
	if err := Ensure(ctx, f); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if strings.Contains(strings.Join(lines(f), "\n"), "delete") {
		t.Error("deleted the cluster after Ctrl+C")
	}
}

func TestEnsureSaysWhenKubernetesDoesNotAnswer(t *testing.T) {
	quick(t)
	f := fakeCluster(listed(true, true), true, "/readyz")
	err := Ensure(context.Background(), f)
	if err == nil || !strings.Contains(err.Error(), "launchpad down") {
		t.Errorf("got %v", err)
	}
}
