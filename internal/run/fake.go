package run

import (
	"context"
	"slices"
)

// Fake records calls instead of running programs. Tests use it.
type Fake struct {
	Calls   []Cmd
	Missing []string                  // programs that are not installed
	Reply   func(Cmd) (string, error) // nil means every call succeeds with no output
}

func (f *Fake) Has(name string) bool { return !slices.Contains(f.Missing, name) }

func (f *Fake) Run(_ context.Context, c Cmd) (string, error) {
	f.Calls = append(f.Calls, c)
	if f.Reply == nil {
		return "", nil
	}
	return f.Reply(c)
}
