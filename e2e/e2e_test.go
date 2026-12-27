//go:build e2e

// Package e2e checks a real cluster. Run launchpad up first, then:
//
//	go test -tags e2e ./e2e
//
// TestReleases makes a cluster of its own instead:
//
//	go test -tags e2e -timeout 25m -run TestReleases ./e2e -releases
package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

// get connects to this computer directly and names the site in the Host
// header, because Windows may not resolve .localhost outside a browser.
func get(t *testing.T, site, path string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:8080"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = site + ".localhost"
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

func owner(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("gh", "api", "user", "--jq", ".login").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func TestDemoShopResponds(t *testing.T) {
	out, err := exec.Command("gh", "api", "repos/"+owner(t)+"/demo-shop/contents/deploy/values.yaml",
		"-H", "Accept: application/vnd.github.raw+json").Output()
	if err != nil {
		t.Fatal(err)
	}
	var values struct{ Image struct{ Tag string } }
	if err := yaml.Unmarshal(out, &values); err != nil || values.Image.Tag == "" {
		t.Fatalf("no version in Git: %v", err)
	}
	var status int
	var body string
	for end := time.Now().Add(4 * time.Minute); time.Now().Before(end); time.Sleep(3 * time.Second) {
		status, body = get(t, "demo-shop", "/")
		var home struct{ Version string }
		if status == http.StatusOK && json.Unmarshal([]byte(body), &home) == nil && home.Version == values.Image.Tag {
			return
		}
	}
	t.Errorf("Git says %s, but the shop answers %d: %s", values.Image.Tag, status, body)
}

// counted asks Prometheus how many /products requests each copy has answered.
// Added up, the number would fall when a release replaces the copies.
func counted(t *testing.T) map[string]float64 {
	t.Helper()
	query := url.QueryEscape(`sum by (pod) (http_requests_total{service="demo-shop",path="/products"})`)
	out, err := exec.CommandContext(context.Background(), "kubectl", "--context", "k3d-launchpad", "get", "--raw",
		"/api/v1/namespaces/monitoring/services/monitoring-kube-prometheus-prometheus:9090/proxy/api/v1/query?query="+query).Output()
	if err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Data struct {
			Result []struct {
				Metric struct{ Pod string }
				Value  [2]any
			}
		}
	}
	if err := json.Unmarshal(out, &reply); err != nil {
		t.Fatalf("unexpected answer: %s", out)
	}
	counts := map[string]float64{}
	for _, r := range reply.Data.Result {
		n, err := strconv.ParseFloat(fmt.Sprint(r.Value[1]), 64)
		if err != nil {
			t.Fatal(err)
		}
		counts[r.Metric.Pod] = n
	}
	return counts
}

func TestTrafficReachesPrometheus(t *testing.T) {
	const sent = 50
	before := counted(t)
	for range sent {
		if status, body := get(t, "demo-shop", "/products"); status != http.StatusOK {
			t.Fatalf("got %d: %s", status, body)
		}
	}
	var rose float64
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(3 * time.Second) {
		rose = 0
		for pod, n := range counted(t) {
			rose += n - before[pod]
		}
		if rose >= sent {
			return
		}
	}
	t.Errorf("sent %d requests, but the count rose by %v", sent, rose)
}

func TestDashboardExists(t *testing.T) {
	status, body := get(t, "grafana", "/api/dashboards/uid/launchpad-services")
	if status != http.StatusOK || !strings.Contains(body, "Requests per second") {
		t.Errorf("got %d: %.200s", status, body)
	}
}
