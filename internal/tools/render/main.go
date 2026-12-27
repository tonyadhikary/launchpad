// Command render writes a new service to a folder, to try the template:
//
//	go run ./internal/tools/render payments-api some-folder
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/tonyadhikary/launchpad/template"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: render <name> <folder>")
		os.Exit(2)
	}
	if err := render(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func render(name, folder string) error {
	files, err := template.Render("python", template.Values{Name: name, Owner: "example", WorkflowRef: "main"})
	if err != nil {
		return err
	}
	for path, text := range files {
		path = filepath.Join(folder, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			return err
		}
	}
	return nil
}
