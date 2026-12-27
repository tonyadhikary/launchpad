package github

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

const webhook = "https://discord.com/api/webhooks/123456/very-Secret_part"

type answer func(*http.Request) (*http.Response, error)

func (a answer) RoundTrip(r *http.Request) (*http.Response, error) { return a(r) }

func discordAnswers(t *testing.T, status int, err error) *int {
	t.Helper()
	asked := 0
	old := webhookClient
	t.Cleanup(func() { webhookClient = old })
	webhookClient = &http.Client{Transport: answer(func(r *http.Request) (*http.Response, error) {
		asked++
		if r.Method != http.MethodGet || r.URL.String() != webhook {
			t.Errorf("%s %s", r.Method, r.URL)
		}
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: status, Body: http.NoBody, Request: r}, nil
	})}
	return &asked
}

func TestCheckWebhook(t *testing.T) {
	asked := discordAnswers(t, 200, nil)
	if err := CheckWebhook(ctx, webhook); err != nil || *asked != 1 {
		t.Errorf("asked %d times, %v", *asked, err)
	}
	for _, bad := range []string{
		"", "hello", "http://discord.com/api/webhooks/1/a", "https://evil.example/api/webhooks/1/a",
		"https://discord.com.evil.example/api/webhooks/1/a", "https://discord.com/api/webhooks/1", webhook + "\nx", webhook + "?a=b",
	} {
		if err := CheckWebhook(ctx, bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if *asked != 1 {
		t.Error("sent a request to a wrong address")
	}
}

func TestWebhookNeverLeaks(t *testing.T) {
	check := func(address string) {
		t.Helper()
		err := CheckWebhook(ctx, address)
		if err == nil {
			t.Fatal("expected an error")
		}
		for e := err; e != nil; e = errors.Unwrap(e) {
			if strings.Contains(e.Error(), "Secret") || strings.Contains(e.Error(), "123456") {
				t.Errorf("leaks the webhook: %v", e)
			}
		}
	}
	discordAnswers(t, 404, nil)
	check(webhook)
	discordAnswers(t, 0, errors.New("connection closed"))
	check(webhook)
	check("https://discord.com/api/webhooks/123456/very Secret")
}
