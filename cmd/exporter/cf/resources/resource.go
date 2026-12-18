package resources

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/SAP/xp-clifford/parsan"
	"k8s.io/utils/ptr"
)

const UndefinedName = "UNDEFINED-NAME"

// Warnings added as comments to exported resources that need a review
// before they are applied.
const (
	WarnMissingServiceCredentialBindingName = "WARNING: service credential binding name is missing"
	WarnUnsupportedServiceCredentialBinding = "WARNING: unsupported service credential binding type: %s"
	WarnServiceCredentialBindingNotUsable   = "WARNING: service credential binding is not in a usable state, last operation: %s %s"
	WarnServiceCredentialBindingSecrets     = "WARNING: service credential binding credentials and parameters are NOT exported. " +
		"To use the credentials from the cluster, set spec.writeConnectionSecretToRef (name and namespace) before applying this resource. " +
		"The provider then publishes the credentials of the observed binding to that secret"
)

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

	prefix, ok := sanitize(name)
	if !ok {
		return UndefinedName, fmt.Errorf("cannot sanitize name: %s", name)
	}
	if guid == "" {
		return prefix, nil
	}

	// Resource name is a DNS subdomain name: subdomain := label("." label)*
	// RFC 1123 label names must start with an alphabetic character
	// See also https://kubernetes.io/docs/concepts/overview/working-with-objects/names/
	suffix := guid
	if unicode.IsDigit(rune(guid[0])) {
		suffix = "x" + guid
	}
	suffix, ok = sanitize(suffix)
	if !ok {
		return UndefinedName, fmt.Errorf("cannot sanitize guid: %s", guid)
	}

	// Shorten the prefix instead of the suffix, so that the full GUID is
	// kept and the name stays unique.
	if maxPrefixLen := maxK8sNameLength - len(suffix) - 1; len(prefix) > maxPrefixLen {
		prefix = strings.TrimRight(prefix[:max(maxPrefixLen, 0)], "-.")
	}
	if prefix == "" {
		return suffix, nil
	}

	candidate, ok := sanitize(prefix + "." + suffix)
	if !ok || !strings.HasSuffix(candidate, "."+suffix) {
		return UndefinedName, fmt.Errorf("cannot sanitize name: %s", name)
	}
	return candidate, nil
}

// maxK8sNameLength is the maximum length of a DNS subdomain name.
const maxK8sNameLength = 253

func sanitize(s string) (string, bool) {
	names := parsan.ParseAndSanitize(s, parsan.RFC1035LowerSubdomain)
	if len(names) == 0 {
		return "", false
	}
	return names[0], true
}

// IntToFloat converts an optional CF quota limit to the float
// representation used by the quota CRDs. A nil value means unlimited and
// is kept as nil.
func IntToFloat(v *int) *float64 {
	if v == nil {
		return nil
	}
	return ptr.To(float64(*v))
}
