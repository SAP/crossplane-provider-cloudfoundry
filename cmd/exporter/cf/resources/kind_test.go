package resources_test

import (
	"testing"

	"github.com/SAP/xp-clifford/cli/configparam"
	"github.com/stretchr/testify/require"

	_ "github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/app"
	_ "github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/domain"
	_ "github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	_ "github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/orgquota"
	_ "github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/orgrole"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
	_ "github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/route"
	_ "github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/servicecredentialbinding"
	_ "github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/serviceinstance"
	_ "github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/serviceroutebinding"
	_ "github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/space"
	_ "github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/spacequota"
	_ "github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/spacerole"
)

func TestKindNamesAreSortedAndIncludeEverySupportedKind(t *testing.T) {
	require.Equal(t, []string{
		"app",
		"domain",
		"organization",
		"orgquota",
		"orgrole",
		"route",
		"servicecredentialbinding",
		"serviceinstance",
		"serviceroutebinding",
		"space",
		"spacequota",
		"spacerole",
	}, resources.KindNames())
}

func TestConfigParamsIncludesEveryKindSelector(t *testing.T) {
	params := resources.ConfigParams()
	paramNames := make([]string, 0, len(params))

	for _, param := range params {
		_, isStringSlice := param.(*configparam.StringSliceParam)
		require.Truef(t, isStringSlice, "kind selector %q must be a string-slice parameter", param.GetName())
		paramNames = append(paramNames, param.GetName())
	}

	// orgrole and spacerole have no selector of their own: they export
	// the roles of the selected orgs and spaces.
	require.Equal(t, []string{
		"app",
		"domain",
		"organization",
		"orgquota",
		"route",
		"servicecredentialbinding",
		"serviceinstance",
		"serviceroutebinding",
		"space",
		"spacequota",
	}, paramNames)
}
