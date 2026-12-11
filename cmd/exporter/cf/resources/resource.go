package resources

import (
	"fmt"
	"unicode"

	"github.com/SAP/xp-clifford/parsan"
)

const UndefinedName = "UNDEFINED-NAME"

// CfResource is implemented by every Cloud Foundry resource handled by
// the exporter.
type CfResource interface {
	// GetID returns the GUID of the resource in Cloud Foundry.
	GetID() string
	// GetDisplayName returns the name of the resource in Cloud
	// Foundry. It is shown to the user for selection and matched
	// by the name regexes of the selectors.
	GetDisplayName() string
	// GetExternalName returns the value of the
	// crossplane.io/external-name annotation of the exported resource.
	GetExternalName() string
	// GenerateK8sResourceName returns the name of the exported
	// Kubernetes resource.
	GenerateK8sResourceName() string
}

// GenerateK8sResourceName returns a valid Kubernetes resource name built
// from name. If guid is set, it is appended to make the name unique, for
// resources whose names are not unique in Cloud Foundry.
func GenerateK8sResourceName(guid, name string) (string, error) {
	if name == "" {
		return UndefinedName, nil
	}

	candidate := name
	if guid != "" {
		// Resource name is a DNS subdomain name: subdomain := label("." label)*
		// RFC 1123 label names must start with an alphabetic character
		// See also https://kubernetes.io/docs/concepts/overview/working-with-objects/names/
		candidate += "."
		if unicode.IsDigit(rune(guid[0])) {
			candidate += "x"
		}
		candidate += guid
	}

	names := parsan.ParseAndSanitize(candidate, parsan.RFC1035LowerSubdomain)
	if len(names) == 0 {
		return UndefinedName, fmt.Errorf("cannot sanitize name: %s", name)
	}

	return names[0], nil
}
