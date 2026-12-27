package platform

import (
	"context"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/tonyadhikary/launchpad/internal/run"
)

func TestServicesManifestUsesOwner(t *testing.T) {
	f := inCluster(map[string]string{"contents/services": "[]"})
	if err := (Platform{Run: f, Owner: "someone"}).InstallServices(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, c := find(f, "apply")
	var set struct {
		Kind string
		Spec struct {
			Generators []struct {
				Git struct {
					RepoURL             string
					RequeueAfterSeconds int
				}
			}
			Template struct {
				Spec struct {
					Destination struct{ Namespace string }
					Sources     []struct {
						RepoURL, TargetRevision, Path, Ref string
						Helm                               struct{ ValueFiles []string }
					}
				}
			}
		}
	}
	if err := yaml.Unmarshal([]byte(c.Stdin), &set); err != nil {
		t.Fatal(err)
	}
	if set.Kind != "ApplicationSet" || len(set.Spec.Generators) != 1 {
		t.Fatalf("not a service list: %s", c.Stdin)
	}
	git := set.Spec.Generators[0].Git
	if git.RepoURL != "https://github.com/someone/launchpad-state.git" || git.RequeueAfterSeconds != 30 {
		t.Errorf("list comes from %+v", git)
	}
	app := set.Spec.Template.Spec
	if app.Destination.Namespace != "services" || len(app.Sources) != 2 {
		t.Fatalf("wrong application: %+v", app)
	}
	chart, values := app.Sources[0], app.Sources[1]
	if chart.RepoURL != "https://github.com/someone/launchpad.git" || chart.TargetRevision != "v0.3.0" || chart.Path != "chart" {
		t.Errorf("chart comes from %+v", chart)
	}
	if len(chart.Helm.ValueFiles) != 1 || chart.Helm.ValueFiles[0] != "$values/deploy/values.yaml" || values.Ref != "values" {
		t.Errorf("settings come from %+v and %+v", chart.Helm, values)
	}
	if strings.Contains(c.Stdin, "OWNER") || strings.Contains(c.Stdin, "tonyadhikary") {
		t.Error("the owner is not filled in everywhere")
	}
}

func TestInstallServicesExplainsFailure(t *testing.T) {
	f := inCluster(map[string]string{
		"contents/services":   `[{"name":"shop.yaml"}]`,
		"get applications ":   `{"items":[]}`,
		"get applicationset ": "True repository not found",
	})
	quick(t)
	err := (Platform{Run: f, Owner: "someone"}).InstallServices(context.Background())
	if err == nil || !strings.Contains(err.Error(), "repository not found") {
		t.Errorf("got %v", err)
	}
}

func TestInstallServicesWaitsForEveryService(t *testing.T) {
	quick(t)
	lists := []string{`{"items":[]}`, `{"items":[{"metadata":{"name":"shop"}}]}`, `{"items":[{"metadata":{"name":"shop"}},{"metadata":{"name":"blog"}}]}`}
	asked := 0
	f := &run.Fake{}
	f.Reply = func(c run.Cmd) (string, error) {
		switch {
		case strings.Contains(line(c), "contents/services"):
			return `[{"name":"shop.yaml"},{"name":"blog.yaml"}]`, nil
		case strings.Contains(line(c), "get applications "):
			asked++
			return lists[min(asked, len(lists))-1], nil
		case strings.Contains(line(c), "get applicationset "):
			return "False All applications have been generated successfully", nil
		}
		return "", nil
	}
	p := Platform{Run: f, Owner: "someone"}
	if err := p.InstallServices(context.Background()); err != nil || asked != 3 {
		t.Errorf("asked %d times, %v", asked, err)
	}
	if i, _ := find(f, "annotate applicationset services -n argocd argocd.argoproj.io/application-set-refresh=true --overwrite"); i < 0 {
		t.Error("did not ask Argo CD to read the list again")
	}

	asked, lists = 0, lists[:2]
	err := p.InstallServices(context.Background())
	if err == nil || !strings.Contains(err.Error(), "blog") || strings.Contains(err.Error(), "shop") || strings.Contains(err.Error(), "successfully") {
		t.Errorf("must name only the missing service: %v", err)
	}
}

func TestInstallServicesRefusesStrangeOwner(t *testing.T) {
	f := inCluster(nil)
	if err := (Platform{Run: f, Owner: "a/b\nkind: Secret"}).InstallServices(context.Background()); err == nil {
		t.Error("expected an error")
	}
	if len(f.Calls) != 0 {
		t.Error("changed the cluster")
	}
}
