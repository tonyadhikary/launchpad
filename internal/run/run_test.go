package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// TestMain lets the test binary act as the program being run, so the tests
// work the same on Windows and Linux.
func TestMain(m *testing.M) {
	switch os.Getenv("RUN_TEST_CHILD") {
	case "print":
		fmt.Print("hello from the child")
		os.Exit(0)
	case "fail":
		_, _ = io.ReadAll(os.Stdin)
		fmt.Fprint(os.Stderr, "disk is full")
		os.Exit(3)
	case "sleep":
		time.Sleep(10 * time.Second)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func child(t *testing.T, mode string) Cmd {
	t.Helper()
	t.Setenv("RUN_TEST_CHILD", mode)
	return Cmd{Name: os.Args[0]}
}

func TestExecReturnsStdout(t *testing.T) {
	out, err := Exec{}.Run(context.Background(), child(t, "print"))
	if err != nil {
		t.Fatal(err)
	}
	if out != "hello from the child" {
		t.Errorf("got %q", out)
	}
}

func TestExecErrorIncludesStderrNotStdin(t *testing.T) {
	c := child(t, "fail")
	c.Stdin = "s3cret"
	_, err := Exec{}.Run(context.Background(), c)
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "disk is full") {
		t.Errorf("error does not explain the failure: %v", err)
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Errorf("error leaks standard input: %v", err)
	}
}

func TestExecTimeout(t *testing.T) {
	c := child(t, "sleep")
	c.Timeout = 200 * time.Millisecond
	start := time.Now()
	_, err := Exec{}.Run(context.Background(), c)
	if !errors.Is(err, ErrTimeout) {
		t.Errorf("got %v, want ErrTimeout", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("took %v", took)
	}
}

func TestExecMissingProgram(t *testing.T) {
	_, err := Exec{}.Run(context.Background(), Cmd{Name: "launchpad-no-such-program"})
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v, want ErrNotFound", err)
	}
}

func TestExecHas(t *testing.T) {
	if !(Exec{}).Has("go") {
		t.Error("did not find go, which runs this test")
	}
	if (Exec{}).Has("launchpad-no-such-program") {
		t.Error("found a program that does not exist")
	}
}
