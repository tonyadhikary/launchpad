package github

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const token = "ghp_notARealToken"

// server answers like GitHub. A nil scopes means the header is absent.
func server(t *testing.T, status int, scopes *string) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Errorf("unexpected request: %s", r.URL.Path)
		}
		if scopes != nil {
			w.Header().Set("X-OAuth-Scopes", *scopes)
		}
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = w.Write([]byte(`{"login":"someone"}`))
		}
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func ptr(s string) *string { return &s }

func TestCheckAcceptsReadPackages(t *testing.T) {
	login, err := Check(context.Background(), server(t, 200, ptr("read:packages")), token)
	if err != nil || login != "someone" {
		t.Errorf("got %q, %v", login, err)
	}
}

func TestCheckRefuses(t *testing.T) {
	cases := []struct {
		name   string
		status int
		scopes *string
		want   []string
	}{
		{"ExtraScopes", 200, ptr("read:packages, repo"), []string{"repo", "can do more than read packages"}},
		{"MissingHeader", 200, nil, []string{"classic", "read:packages"}},
		{"NoScopes", 200, ptr(""), []string{"classic", "read:packages"}},
		{"OnlyWrongScope", 200, ptr("gist"), []string{"gist", "can do more than read packages"}},
		{"Expired", 401, nil, []string{"wrong or expired"}},
		{"GitHubDown", 503, nil, []string{"503"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Check(context.Background(), server(t, tc.status, tc.scopes), token)
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error lacks %q: %v", want, err)
				}
			}
			if strings.Contains(err.Error(), token) {
				t.Errorf("error leaks the token: %v", err)
			}
		})
	}
}

func TestCheckTellsBadTokenFromBadConnection(t *testing.T) {
	_, expired := Check(context.Background(), server(t, 401, nil), token)
	_, down := Check(context.Background(), server(t, 503, nil), token)
	_, offline := Check(context.Background(), "http://127.0.0.1:1", token)
	if !errors.Is(expired, ErrBadToken) || !errors.Is(down, ErrCannotCheck) || !errors.Is(offline, ErrCannotCheck) {
		t.Errorf("%v / %v / %v", expired, down, offline)
	}
}

func TestCheckRefusesUnsendableTokenWithoutLeaking(t *testing.T) {
	// A pasted line break makes the header invalid.
	bad := token + "\nrest"
	_, err := Check(context.Background(), "http://127.0.0.1:1", bad)
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), token) {
		t.Errorf("error leaks the token: %v", err)
	}
}
