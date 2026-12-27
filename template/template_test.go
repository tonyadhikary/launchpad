package template

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func render(t *testing.T) map[string]string {
	t.Helper()
	files, err := Render("python", Values{Name: "payments-api", Owner: "SomeOne", WorkflowRef: strings.Repeat("a", 40)})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestRender(t *testing.T) {
	files := render(t)
	for path, text := range files {
		for _, left := range []string{"my-service", "my-owner", "my-ref", "demo-shop", "tonyadhikary", "\r"} {
			if strings.Contains(path+text, left) {
				t.Errorf("%s still contains %q", path, left)
			}
		}
	}
	for path, want := range map[string]string{
		".gitignore": ".venv", ".dockerignore": ".git", ".gitattributes": "eol=lf", ".github/dependabot.yml": "monthly",
		".github/workflows/deploy.yml": "SomeOne/launchpad/.github/workflows/service.yml@" + strings.Repeat("a", 40) + " # v",
		// Image names must be lowercase. GitHub names may not be.
		"deploy/values.yaml": "ghcr.io/someone/payments-api",
		"app/main.py":        `"service": "payments-api"`, "app/__init__.py": "", "Dockerfile": "@sha256:", "tests/test_app.py": "payments-api",
	} {
		if text, ok := files[path]; !ok || !strings.Contains(text, want) {
			t.Errorf("%s: present %v, lacks %q", path, ok, want)
		}
	}
}

// The tests run on the Python named in the workflow, so a new one in the
// Dockerfile alone would turn green without being tested.
func TestDependabotKeepsPythonVersion(t *testing.T) {
	text := render(t)[".github/dependabot.yml"]
	for _, want := range []string{"dependency-name: python", "version-update:semver-major", "version-update:semver-minor"} {
		if !strings.Contains(text, want) {
			t.Errorf("lacks %q", want)
		}
	}
}

func TestEveryPackageIsPinned(t *testing.T) {
	files := render(t)
	for _, line := range strings.Split(files["requirements.txt"]+files["requirements-dev.txt"], "\n") {
		if line = strings.TrimSpace(line); line != "" && line[0] != '#' && !strings.HasPrefix(line, "-r ") && !strings.Contains(line, "==") {
			t.Errorf("not pinned: %s", line)
		}
	}
}

func TestRenderedValuesFitChart(t *testing.T) {
	values := filepath.Join(t.TempDir(), "values.yaml")
	text := strings.Replace(render(t)["deploy/values.yaml"], `tag: ""`, `tag: "abc"`, 1)
	if err := os.WriteFile(values, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("helm", "template", "x", "../chart", "--values", values).CombinedOutput(); err != nil {
		t.Errorf("%v: %s", err, out)
	}
}

func TestRenderUnknownKind(t *testing.T) {
	if _, err := Render("ruby", Values{}); err == nil || !strings.Contains(err.Error(), "python") {
		t.Errorf("got %v", err)
	}
}
