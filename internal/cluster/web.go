package cluster

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// WaitForWeb waits until the cluster answers on its web port. That takes a
// while after a start, and any answer will do.
func WaitForWeb(ctx context.Context) error {
	return waitForWeb(ctx, fmt.Sprintf("http://127.0.0.1:%d/", webPort), 2*time.Minute, 2*time.Second)
}

func waitForWeb(ctx context.Context, url string, limit, every time.Duration) error {
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	client := &http.Client{Timeout: 3 * time.Second}
	for {
		req, err := http.NewRequestWithContext(limited, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		if resp, err := client.Do(req); err == nil {
			resp.Body.Close()
			return nil
		}
		select {
		case <-limited.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.New("the cluster runs, but nothing answers at " + url)
		case <-time.After(every):
		}
	}
}
