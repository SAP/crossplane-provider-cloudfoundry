package route

import (
	"fmt"
	"regexp"

	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
)

// selectionCache adds host matching to the standard URL, GUID, and display
// value selection without changing the shared cache or interactive widget.
type selectionCache struct {
	resources.ResourceCache[*res]
}

func (c selectionCache) KeepSelectedOnly(selectedValues []string) {
	// Exact GUIDs and interactive display values take precedence over regexes,
	// just as they do in the shared cache.
	exactValues := make(map[string]bool)
	for _, r := range c.All() {
		exactValues[r.GetID()] = true
		exactValues[fmt.Sprintf("%s - [%s]", r.GetDisplayName(), r.GetID())] = true
	}
	expanded := append([]string(nil), selectedValues...)
	for _, value := range selectedValues {
		if exactValues[value] {
			continue
		}
		rx, err := regexp.Compile("^(?:" + value + ")$")
		if err != nil {
			// The shared cache reports invalid selectors.
			continue
		}
		for _, r := range c.All() {
			if rx.MatchString(r.Host) {
				expanded = append(expanded, r.GetID())
			}
		}
	}
	c.ResourceCache.KeepSelectedOnly(expanded)
}
