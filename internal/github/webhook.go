package github

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"time"
)

var (
	webhookAddress = regexp.MustCompile(`^https://(ptb\.|canary\.)?discord(app)?\.com/api/webhooks/[0-9]+/[A-Za-z0-9_-]+$`)

	// webhookClient is a variable so that tests do not need Discord.
	webhookClient = &http.Client{Timeout: 15 * time.Second}
)

// CheckWebhook asks Discord whether the webhook exists, which posts nothing.
// The address itself is the secret, and Go puts it into its errors, so none of
// those are passed on.
func CheckWebhook(ctx context.Context, address string) error {
	if !webhookAddress.MatchString(address) {
		return errors.New("this is not a Discord webhook. It starts with https://discord.com/api/webhooks/")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return errors.New("this is not a Discord webhook")
	}
	resp, err := webhookClient.Do(req)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return errors.New("Discord cannot be reached. Check your internet connection")
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized, http.StatusNotFound:
		return errors.New("Discord does not know this webhook. Copy it again")
	}
	return errors.New("Discord could not check the webhook: status " + strconv.Itoa(resp.StatusCode))
}
