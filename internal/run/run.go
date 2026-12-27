// Package run starts other programs, such as kubectl and k3d.
package run

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const defaultTimeout = 2 * time.Minute

var (
	ErrTimeout  = errors.New("took too long")
	ErrNotFound = errors.New("program not found")
)

// Cmd describes one program to run. Secrets go in Stdin and never in Args,
// because arguments appear in error messages and in the system's process list.
type Cmd struct {
	Name    string
	Args    []string
	Stdin   string
	Timeout time.Duration // 0 means 2 minutes
}

type Runner interface {
	// Has reports whether a program is installed, without starting it.
	Has(name string) bool
	Run(ctx context.Context, c Cmd) (stdout string, err error)
}

// Exec runs programs for real.
type Exec struct{}

func (Exec) Has(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func (Exec) Run(ctx context.Context, c Cmd) (string, error) {
	timeout := c.Timeout
	if timeout == 0 {
		timeout = defaultTimeout
	}
	limited, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(limited, c.Name, c.Args...)
	cmd.Stdin = strings.NewReader(c.Stdin)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// A grandchild can keep the output open after the program is killed.
	cmd.WaitDelay = time.Second

	err := cmd.Run()
	label := strings.Join(append([]string{c.Name}, c.Args...), " ")
	switch {
	case err == nil:
		return stdout.String(), nil
	case ctx.Err() != nil:
		return stdout.String(), fmt.Errorf("%s: %w", label, ctx.Err())
	case limited.Err() != nil:
		return stdout.String(), fmt.Errorf("%s: %w (limit %s)", label, ErrTimeout, timeout)
	case errors.Is(err, exec.ErrNotFound):
		return "", fmt.Errorf("%s: %w", c.Name, ErrNotFound)
	}
	if detail := strings.TrimSpace(stderr.String()); detail != "" {
		return stdout.String(), fmt.Errorf("%s: %w: %s", label, err, detail)
	}
	return stdout.String(), fmt.Errorf("%s: %w", label, err)
}
