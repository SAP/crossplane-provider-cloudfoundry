// Package app implements Cloud Foundry App resource export functionality.
// It fetches CF applications from the API, converts them to Crossplane App resources,
// and handles filtering by organization and space.
package app

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/space"

	"github.com/SAP/xp-clifford/cli/configparam"
	"github.com/SAP/xp-clifford/cli/export"
	"github.com/SAP/xp-clifford/erratt"
	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
)

const KindName = "app"

var (
	appCache resources.ResourceCache[*res]
	param    = configparam.StringSlice(KindName, "Cloud Foundry app GUID or regex expression for name.").
			WithFlagName(KindName)
)

func init() {
	resources.RegisterKind(app{})
}

// Reset clears the memoized app cache. Intended for tests.
func Reset() {
	appCache = nil
}

// res wraps a Cloud Foundry App with comment metadata for YAML export.
type res struct {
	*resource.App
	*yaml.ResourceWithComment
}

var _ resources.CfResource = &res{}

// GetID returns the Cloud Foundry GUID of the application.
func (r *res) GetID() string {
	return r.GUID
}

// GetDisplayName returns the Cloud Foundry name of the application.
func (r *res) GetDisplayName() string {
	return r.Name
}

// GetExternalName returns the external name of the exported App resource.
func (r *res) GetExternalName() string {
	return r.GUID
}

// GenerateK8sResourceName returns the name of the exported App resource in
// the format <name>.<GUID>. App names are only unique within a space, so
// the GUID keeps the names of the cluster-scoped resources unique.
// If sanitization fails, a warning comment is added to the resource.
func (r *res) GenerateK8sResourceName() string {
	name, err := resources.GenerateK8sResourceName(r.GUID, r.Name)
	if err != nil {
		r.AddComment(fmt.Sprintf("error sanitizing name: %s", r.Name))
	}
	return name
}

// app implements the resources.Kind interface for CF App export.
type app struct{}

var _ resources.Kind = app{}

// Param returns the configuration parameter for filtering apps during export.
func (a app) Param() configparam.ConfigParam {
	return param
}

// KindName returns the name of this resource kind ("app").
func (a app) KindName() string {
	return param.GetName()
}

// Export fetches CF applications, converts them to Crossplane resources, and emits them via the event handler.
// It filters apps by organization/space and processes each matching application.
func (a app) Export(ctx context.Context, cfClient *client.Client, evHandler export.EventHandler, options resources.Options) error {
	apps, err := Get(ctx, cfClient, options)
	if err != nil {
		return err
	}
	if apps.Len() == 0 {
		evHandler.Warn(erratt.New("no apps found", "apps", param.Value()))
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	for _, app := range apps.All() {
		slog.Debug("exporting app", "name", app.Name)
		if converted := convertAppResource(ctx, cfClient, app, evHandler, options.ResolveReferences); converted != nil {
			evHandler.Resource(converted)
		}
	}

	return nil
}

// Get returns the CF applications in the selected spaces that are selected by the user.
// Results are cached for subsequent calls. It prompts for app selection if none are specified.
func Get(ctx context.Context, cfClient *client.Client, options resources.Options) (resources.ResourceCache[*res], error) {
	if appCache != nil {
		return appCache, nil
	}
	spaces, err := space.Get(ctx, cfClient, options)
	if err != nil {
		return nil, err
	}

	cache := resources.NewResourceCache[*res]()
	// Without selected spaces there are no apps to select. Listing
	// without a space filter would return every app visible to the user.
	if spaces.Len() > 0 {
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		listOptions := client.NewAppListOptions()
		listOptions.SpaceGUIDs.Values = spaces.AllIDs()
		apps, err := cfClient.Applications.ListAll(ctx, listOptions)
		if err != nil {
			return nil, erratt.Errorf("cannot get apps: %w", err)
		}
		for _, a := range apps {
			cache.Set(&res{
				App:                 a,
				ResourceWithComment: yaml.NewResourceWithComment(nil),
			})
		}
	}

	if err := resources.SelectCache(ctx, cache, param, options); err != nil {
		return nil, err
	}
	slog.Debug("apps selected", "apps", cache.AllIDs())
	appCache = cache
	return appCache, nil
}
