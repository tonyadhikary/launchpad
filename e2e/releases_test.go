//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/tonyadhikary/launchpad/internal/cluster"
	"github.com/tonyadhikary/launchpad/internal/platform"
	"github.com/tonyadhikary/launchpad/internal/run"
)

var releases = flag.Bool("releases", false, "also try good and bad releases in a cluster of their own, which takes about ten minutes")

const (
	testCluster = "launchpad-test"
	image       = "launchpad-testapp"
	prometheus  = "prometheus-monitoring-kube-prometheus-prometheus"
	operator    = "monitoring-kube-prometheus-operator"
)

// elsewhere sends Launchpad's own commands to the test cluster.
type elsewhere struct{ run.Exec }

func (e elsewhere) Run(ctx context.Context, c run.Cmd) (string, error) {
	args := make([]string, len(c.Args))
	for i, a := range c.Args {
		args[i] = a
		if a == cluster.Context {
			args[i] = "k3d-" + testCluster
		}
	}
	c.Args = args
	return e.Exec.Run(ctx, c)
}

func do(t *testing.T, stdin, name string, args ...string) string {
	t.Helper()
	out, err := run.Exec{}.Run(context.Background(), run.Cmd{Name: name, Args: args, Stdin: stdin, Timeout: 8 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func kubectl(t *testing.T, args ...string) string {
	t.Helper()
	return do(t, "", "kubectl", append([]string{"--context", "k3d-" + testCluster}, args...)...)
}

// eventually asks again until the answer is yes. The question also says what it saw.
func eventually(t *testing.T, limit time.Duration, what string, ask func() (bool, string)) {
	t.Helper()
	var ok bool
	var saw string
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(3 * time.Second) {
		if ok, saw = ask(); ok {
			return
		}
	}
	t.Fatalf("%s: not after %s. Last seen: %s", what, limit, saw)
}

func startTestCluster(t *testing.T) {
	remove := func() { _ = exec.Command("k3d", "cluster", "delete", testCluster).Run() }
	remove()
	t.Cleanup(remove)

	// With a kubeconfig of its own, nothing here can reach the real cluster.
	config := filepath.Join(t.TempDir(), "kubeconfig")
	t.Setenv("KUBECONFIG", config)
	raw, err := os.ReadFile("../internal/cluster/k3d.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var k3d struct{ Image string }
	if err := yaml.Unmarshal(raw, &k3d); err != nil {
		t.Fatal(err)
	}
	do(t, "", "k3d", "cluster", "create", testCluster, "--image", k3d.Image, "--no-lb", "--api-port", "127.0.0.1:6552",
		"--servers-memory", "3g", "--kubeconfig-update-default=false", "--timeout", "4m")
	if err := os.WriteFile(config, []byte(do(t, "", "k3d", "kubeconfig", "get", testCluster)), 0o600); err != nil {
		t.Fatal(err)
	}

	first := image + ":good-1"
	do(t, "", "docker", "build", "-q", "-t", first, "testapp")
	images := []string{first}
	for _, v := range []string{"good-2", "good-3", "errors-1", "slow-1", "crash-1", "crash-2", "hangs-1"} {
		do(t, "", "docker", "tag", first, image+":"+v)
		images = append(images, image+":"+v)
	}
	t.Cleanup(func() { _ = exec.Command("docker", append([]string{"rmi"}, images...)...).Run() })
	do(t, "", "k3d", append([]string{"image", "import", "-c", testCluster}, images...)...)
}

func installTools(t *testing.T) {
	p := platform.Platform{Run: elsewhere{}, Owner: "nobody"}
	ctx := context.Background()
	if err := p.StoreAlertSettings(ctx, ""); err != nil {
		t.Fatal(err)
	}
	// Launchpad's own settings for monitoring, which Argo CD would use.
	raw, err := os.ReadFile("../internal/platform/manifests/monitoring.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var app struct {
		Spec struct {
			Source struct {
				RepoURL, Chart, TargetRevision string
				Helm                           struct{ ValuesObject map[string]any }
			}
		}
	}
	if err := yaml.Unmarshal(raw, &app); err != nil {
		t.Fatal(err)
	}
	values, err := json.Marshal(app.Spec.Source.Helm.ValuesObject)
	if err != nil {
		t.Fatal(err)
	}
	do(t, string(values), "helm", "--kube-context", "k3d-"+testCluster, "install", "monitoring", app.Spec.Source.Chart,
		"--repo", app.Spec.Source.RepoURL, "--version", app.Spec.Source.TargetRevision, "--namespace", "monitoring",
		"--values", "-", "--set", "grafana.enabled=false,nodeExporter.enabled=false", "--wait", "--timeout", "7m")
	if err := p.InstallRollouts(ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, 2*time.Minute, "Traefik is ready", func() (bool, string) {
		out, err := exec.Command("kubectl", "get", "crd", "traefikservices.traefik.io", "ingressroutes.traefik.io").CombinedOutput()
		return err == nil, string(out)
	})
	kubectl(t, "create", "namespace", "services")
}

// deploy does what Argo CD does with the chart.
func deploy(t *testing.T, name, version string, settings ...string) {
	t.Helper()
	chart := do(t, "", "helm", "template", name, "../chart", "--namespace", "services",
		"--set-string", "name="+name+",image.repository="+image+",image.tag="+version, "--set", strings.Join(append([]string{"replicas=1"}, settings...), ","))
	do(t, chart, "kubectl", "--context", "k3d-"+testCluster, "apply", "-n", "services", "-f", "-")
}

type rollout struct {
	Metadata struct{ Generation int64 }
	Status   struct {
		ObservedGeneration       string
		Abort                    bool
		CurrentPodHash, StableRS string
		Canary                   struct {
			Weights struct{ Canary struct{ Weight int } }
		}
	}
}

func look(t *testing.T, name string) (r rollout) {
	t.Helper()
	if err := json.Unmarshal([]byte(kubectl(t, "get", "rollout", name, "-n", "services", "-o", "json")), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r rollout) seen() bool { return r.Status.ObservedGeneration == fmt.Sprint(r.Metadata.Generation) }

func completes(t *testing.T, name string, limit time.Duration) {
	t.Helper()
	eventually(t, limit, name+" completes", func() (bool, string) {
		r := look(t, name)
		if r.Status.Abort && r.seen() {
			t.Fatalf("%s was undone", name)
		}
		return r.seen() && r.Status.CurrentPodHash != "" && r.Status.CurrentPodHash == r.Status.StableRS, fmt.Sprintf("%+v", r)
	})
}

// undone waits until the release was undone and Alertmanager knows why.
func undone(t *testing.T, name, version, why string) {
	t.Helper()
	before := look(t, name).Status.StableRS
	eventually(t, 4*time.Minute, name+" is undone", func() (bool, string) {
		r := look(t, name)
		return r.seen() && r.Status.Abort, fmt.Sprintf("%+v", r)
	})
	if after := look(t, name).Status.StableRS; after != before {
		t.Errorf("%s: the old version was replaced", name)
	}
	eventually(t, time.Minute, "the message about "+version, func() (bool, string) {
		out := kubectl(t, "get", "--raw", "/api/v1/namespaces/monitoring/services/monitoring-kube-prometheus-alertmanager:9093/proxy/api/v2/alerts")
		var alerts []struct{ Annotations map[string]string }
		if err := json.Unmarshal([]byte(out), &alerts); err != nil {
			t.Fatal(err)
		}
		for _, a := range alerts {
			text := a.Annotations["summary"]
			if strings.HasPrefix(text, name+": release "+version[:min(7, len(version))]+" was undone. ") && strings.Contains(text, "keeps running.") && strings.Contains(text, why) {
				return true, ""
			}
		}
		return false, out
	})
}

func TestReleases(t *testing.T) {
	if !*releases {
		t.Skip("run with -releases")
	}
	startTestCluster(t)
	installTools(t)

	names := []string{"healthy", "failing", "slow", "crashing", "hanging", "large", "unmeasured"}
	for _, name := range names {
		deploy(t, name, "good-1")
	}
	for _, name := range names {
		completes(t, name, 3*time.Minute)
	}

	// Prometheus needs about a minute to notice new services. Real ones run much
	// longer than that before their next release.
	eventually(t, 4*time.Minute, "all are measured", func() (bool, string) {
		out := kubectl(t, "get", "--raw", "/api/v1/namespaces/monitoring/services/monitoring-kube-prometheus-prometheus:9090/proxy/api/v1/query?query=app_info")
		for _, name := range names {
			if !strings.Contains(out, `"service":"`+name+`"`) {
				return false, name + " is missing"
			}
		}
		return true, ""
	})

	// Nobody visits these services, so this also tries the requests that the checks send.
	t.Run("measured", func(t *testing.T) {
		t.Run("healthy", func(t *testing.T) {
			t.Parallel()
			deploy(t, "healthy", "good-2")
			completes(t, "healthy", 5*time.Minute)

			// Going back to a version that passed is quick, because launchpad rollback asks for it.
			deploy(t, "healthy", "good-1")
			eventually(t, time.Minute, "the return begins", func() (bool, string) {
				r := look(t, "healthy")
				return r.seen() && r.Status.CurrentPodHash != r.Status.StableRS, fmt.Sprintf("%+v", r)
			})
			p := platform.Platform{Run: elsewhere{}}
			if err := p.Promote(context.Background(), "healthy", look(t, "healthy").Status.CurrentPodHash); err != nil {
				t.Fatal(err)
			}
			completes(t, "healthy", time.Minute)
		})
		t.Run("failing", func(t *testing.T) {
			t.Parallel()
			deploy(t, "failing", "errors-1")
			undone(t, "failing", "errors-1", "of requests failed while it had 10% of the traffic. The limit is 5%.")

			// Someone sets the undone version again, after a good one. It is checked again.
			deploy(t, "failing", "good-2")
			completes(t, "failing", 5*time.Minute)
			deploy(t, "failing", "errors-1")
			undone(t, "failing", "errors-1", "of requests failed while it had 10% of the traffic. The limit is 5%.")
		})
		t.Run("slow", func(t *testing.T) {
			t.Parallel()
			deploy(t, "slow", "slow-1")
			undone(t, "slow", "slow-1", "More than 5% of requests took longer than 0.5 seconds while it had 10% of the traffic.")
		})
		t.Run("hanging", func(t *testing.T) {
			t.Parallel()
			deploy(t, "hanging", "hangs-1")
			undone(t, "hanging", "hangs-1", "It reported no finished request for a minute.")
		})
		t.Run("without room in the cluster", func(t *testing.T) {
			t.Parallel()
			deploy(t, "large", "good-2", "resources.requests.memory=900Gi,resources.limits.memory=900Gi")
			undone(t, "large", "good-2", "It did not start, or it stopped.")
		})
		t.Run("crashing twice in a row, then healthy", func(t *testing.T) {
			t.Parallel()
			for _, v := range []string{"crash-1", "crash-2"} {
				deploy(t, "crashing", v)
				undone(t, "crashing", v, "It did not start, or it stopped.")
			}
			deploy(t, "crashing", "good-3")
			completes(t, "crashing", 5*time.Minute)
		})
	})

	t.Run("without measurements", func(t *testing.T) {
		// The operator would start Prometheus again.
		kubectl(t, "scale", "deployment", operator, "-n", "monitoring", "--replicas=0")
		kubectl(t, "scale", "statefulset", prometheus, "-n", "monitoring", "--replicas=0")
		kubectl(t, "delete", "pod", prometheus+"-0", "-n", "monitoring", "--grace-period=1", "--ignore-not-found")
		if left := kubectl(t, "get", "pod", prometheus+"-0", "-n", "monitoring", "--ignore-not-found"); left != "" {
			t.Fatal("Prometheus still runs, so this would prove nothing")
		}
		deploy(t, "unmeasured", "good-2")
		eventually(t, 2*time.Minute, "the first step", func() (bool, string) {
			r := look(t, "unmeasured")
			return r.seen() && r.Status.Canary.Weights.Canary.Weight == 10, fmt.Sprintf("%+v", r)
		})
		// The step takes one minute when there are measurements.
		for end := time.Now().Add(90 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Second) {
			if r := look(t, "unmeasured"); r.Status.Abort || r.Status.Canary.Weights.Canary.Weight != 10 {
				t.Fatalf("it did not wait: %+v", r)
			}
		}
		kubectl(t, "scale", "deployment", operator, "-n", "monitoring", "--replicas=1")
		kubectl(t, "scale", "statefulset", prometheus, "-n", "monitoring", "--replicas=1")
		completes(t, "unmeasured", 5*time.Minute)
	})
}
