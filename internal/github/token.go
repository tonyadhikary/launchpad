// Package github checks the token that lets the cluster download images.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	APIURL    = "https://api.github.com"
	wantScope = "read:packages"
)

var (
	// ErrBadToken means that a new token is needed.
	ErrBadToken = errors.New("GitHub says this token is wrong or expired")
	// ErrCannotCheck says nothing about the token itself.
	ErrCannotCheck = errors.New("GitHub could not check the token")
)

// Check returns the owner of a token that can read packages and do nothing
// else. The token is stored in the cluster, so a more powerful one is refused.
func Check(ctx context.Context, baseURL, token string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/user", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrCannotCheck, err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return "", ErrBadToken
	default:
		return "", fmt.Errorf("%w: %s", ErrCannotCheck, resp.Status)
	}

	var extra []string
	found := false
	for _, scope := range strings.Split(resp.Header.Get("X-OAuth-Scopes"), ",") {
		switch scope = strings.TrimSpace(scope); scope {
		case "":
		case wantScope:
			found = true
		default:
			extra = append(extra, scope)
		}
	}
	if len(extra) > 0 {
		return "", fmt.Errorf("this token can do more than read packages (%s). Create a classic token with only %s", strings.Join(extra, ", "), wantScope)
	}
	if !found {
		return "", fmt.Errorf("this token cannot read packages. Create a classic token with only %s", wantScope)
	}

	var user struct {
		Login string `json:"login"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&user); err != nil || user.Login == "" {
		return "", errors.New("GitHub did not say who owns this token")
	}
	return user.Login, nil
}
