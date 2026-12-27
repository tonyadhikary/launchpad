// Package service creates, inspects, rolls back and removes services.
package service

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// namePattern is also in chart/values.schema.json.
const namePattern = `^[a-z][a-z0-9-]{1,38}[a-z0-9]$`

var (
	validName = regexp.MustCompile(namePattern)
	lowercase = regexp.MustCompile(`^[a-z0-9-]*$`)

	// These already have an address, an Argo CD application or a repository.
	reserved = []string{"argocd", "grafana", "launchpad", "launchpad-state", "monitoring"}
)

// CheckName says which rule a name breaks.
func CheckName(name string) error {
	why := ""
	switch {
	case len(name) < 3 || len(name) > 40:
		why = "it must have 3 to 40 characters"
	case !lowercase.MatchString(name):
		why = "only lowercase letters, digits and hyphens are allowed"
	case name[0] < 'a' || name[0] > 'z':
		why = "it must start with a letter"
	case !validName.MatchString(name):
		why = "it must end with a letter or a digit"
	// The chart adds these to the name of a service.
	case strings.HasSuffix(name, "-canary"):
		why = "it must not end with -canary, which Launchpad adds to names itself"
	case strings.HasSuffix(name, "-running"):
		why = "it must not end with -running, which Launchpad adds to names itself"
	case slices.Contains(reserved, name):
		why = "it is taken by Launchpad itself"
	default:
		return nil
	}
	return fmt.Errorf("%q cannot be the name of a service: %s", name, why)
}
