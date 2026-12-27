// Package template holds the code that a new service starts with. The python
// folder is a complete service called my-service, so it can be run and tested.
package template

import (
	"embed"
	"fmt"
	"io/fs"
	"strings"
)

// Without "all:", files that start with a dot would be left out.
//
//go:embed all:python
var kinds embed.FS

type Values struct {
	Name        string
	Owner       string
	WorkflowRef string // the commit of the shared workflow
}

// Render returns the files of a new service, by path.
func Render(kind string, v Values) (map[string]string, error) {
	if kind != "python" {
		return nil, fmt.Errorf("there is no template %q. The only one is python", kind)
	}
	fill := strings.NewReplacer(
		// Image names must be lowercase. GitHub names may not be.
		"ghcr.io/my-owner", "ghcr.io/"+strings.ToLower(v.Owner),
		"my-owner", v.Owner,
		"my-service", v.Name,
		"my-ref", v.WorkflowRef,
	)
	files := map[string]string{}
	err := fs.WalkDir(kinds, kind, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		text, err := kinds.ReadFile(path)
		if err != nil {
			return err
		}
		files[strings.TrimPrefix(path, kind+"/")] = fill.Replace(string(text))
		return nil
	})
	return files, err
}
