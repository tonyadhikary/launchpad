package cluster

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestWaitForWebWaitsForAnAnswer(t *testing.T) {
	port := freePort(t)
	go func() {
		time.Sleep(100 * time.Millisecond)
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			return
		}
		// Traefik answers 404 while nothing is deployed.
		_ = http.Serve(l, http.NotFoundHandler())
	}()
	if err := waitForWeb(context.Background(), fmt.Sprintf("http://127.0.0.1:%d/", port), 10*time.Second, 20*time.Millisecond); err != nil {
		t.Error(err)
	}
}

func TestWaitForWebGivesUp(t *testing.T) {
	url := fmt.Sprintf("http://127.0.0.1:%d/", freePort(t))
	if err := waitForWeb(context.Background(), url, 100*time.Millisecond, 20*time.Millisecond); err == nil {
		t.Error("expected an error")
	}
}
