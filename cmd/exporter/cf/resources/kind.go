package resources

import (
	"context"
	"maps"
	"slices"

	"github.com/SAP/xp-clifford/cli/configparam"
	"github.com/SAP/xp-clifford/cli/export"

	"github.com/cloudfoundry/go-cfclient/v3/client"
)

// Kind interface must be implemented by each CF resource kinds.
type Kind interface {
	KindName() string
	// Param method returns the configuration parameters specific
	// to a resource kind.
	Param() configparam.ConfigParam
	// Export method performs the export operation of a resource
	// kind. The method first identifies the resources that are to
	// be exported using the values of the related configuration
	// parameters. Then it collects the resource definitions
	// through the cfClient. Finally, the resources are exported
	// using the eventHandler.
	Export(ctx context.Context, cfClient *client.Client, evHandler export.EventHandler, options Options) error
}

var kinds = map[string]Kind{}

// RegisterKind function registers a resource kind.
func RegisterKind(kind Kind) {
	kinds[kind.KindName()] = kind
}

// ConfigParams returns the selector configuration parameter for every
// registered resource kind, ordered by kind name.
func ConfigParams() []configparam.ConfigParam {
	result := make([]configparam.ConfigParam, 0, len(kinds))
	for _, name := range KindNames() {
		if p := kinds[name].Param(); p != nil {
			result = append(result, p)
		}
	}
	return result
}

// KindNames function returns the sorted names of the registered kinds.
func KindNames() []string {
	return slices.Sorted(maps.Keys(kinds))
}

// ExportFn returns the export function of a given kind.
func ExportFn(kind string) func(context.Context, *client.Client, export.EventHandler, Options) error {
	resource, ok := kinds[kind]
	if !ok || resource == nil {
		return nil
	}
	return resource.Export
}
