package platform

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tonyadhikary/launchpad/internal/run"
)

const token = "ghp_notARealToken"

func TestStoreUsesStdin(t *testing.T) {
	f := &run.Fake{}
	if err := (Platform{Run: f, Owner: "someone"}).StorePackageToken(context.Background(), "someone", token); err != nil {
		t.Fatal(err)
	}
	if len(f.Calls) != 1 {
		t.Fatalf("made %d calls, want 1", len(f.Calls))
	}
	c := f.Calls[0]
	args := strings.Join(c.Args, " ")
	if c.Name != "kubectl" || args != "--context k3d-launchpad apply --server-side -f -" {
		t.Errorf("ran %s %s", c.Name, args)
	}

	var list struct {
		Items []struct {
			Kind, Type string
			Metadata   struct{ Name, Namespace string }
			StringData map[string]string
		}
	}
	if err := json.Unmarshal([]byte(c.Stdin), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 2 || list.Items[0].Kind != "Namespace" || list.Items[0].Metadata.Name != "services" {
		t.Fatalf("the namespace must come first: %+v", list.Items)
	}
	s := list.Items[1]
	if s.Kind != "Secret" || s.Type != "kubernetes.io/dockerconfigjson" || s.Metadata.Name != "ghcr" || s.Metadata.Namespace != "services" {
		t.Errorf("wrong secret: %+v", s.Metadata)
	}
	var docker struct {
		Auths map[string]struct{ Username, Password string }
	}
	if err := json.Unmarshal([]byte(s.StringData[".dockerconfigjson"]), &docker); err != nil {
		t.Fatal(err)
	}
	if got := docker.Auths["ghcr.io"]; got.Username != "someone" || got.Password != token {
		t.Error("the login for ghcr.io is wrong")
	}
}

func TestHasPackageToken(t *testing.T) {
	cases := []struct {
		name, out string
		err       error
		want      bool
	}{
		{"stored", "secret/ghcr\n", nil, true},
		{"not stored", "", nil, false},
		{"cluster unreachable", "", errors.New("connection refused"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &run.Fake{Reply: func(run.Cmd) (string, error) { return tc.out, tc.err }}
			got, err := (Platform{Run: f}).HasPackageToken(context.Background())
			if got != tc.want || (err != nil) != (tc.err != nil) {
				t.Errorf("got %v, %v", got, err)
			}
		})
	}
}
