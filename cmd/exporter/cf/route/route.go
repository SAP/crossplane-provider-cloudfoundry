// Package route exports Cloud Foundry routes as Crossplane Route resources.
package route

import (
	"context"
	"fmt"
	"time"

	"github.com/SAP/xp-clifford/cli/configparam"
	"github.com/SAP/xp-clifford/cli/export"
	"github.com/SAP/xp-clifford/erratt"
	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	"github.com/cloudfoundry/go-cfclient/v3/resource"

	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/space"
)

const KindName = "route"

var (
	routeCache resources.ResourceCache[*res]
	param      = configparam.StringSlice(KindName, "Cloud Foundry route GUID or regex expression for URL or host.").
			WithFlagName(KindName)
)

func init() {
	resources.RegisterKind(route{})
}

// Reset clears the memoized route cache. Intended for tests.
func Reset() {
	routeCache = nil
}

type res struct {
	*resource.Route
	*yaml.ResourceWithComment
}

var _ resources.CfResource = &res{}

func (r *res) GetID() string { return r.GUID }

func (r *res) GetDisplayName() string {
	if r.URL != "" {
		return r.URL
	}
	return r.Host
}

func (r *res) GetExternalName() string { return r.GUID }

// GenerateK8sResourceName retains the GUID to distinguish sanitized URLs.
func (r *res) GenerateK8sResourceName() string {
	name := r.GetDisplayName()
	if name == "" {
		name = "route"
	}
	k8sName, err := resources.GenerateK8sResourceName(r.GUID, name)
	if err != nil {
		r.AddComment(fmt.Sprintf("error sanitizing name: %s", name))
	}
	return k8sName
}

type route struct{}

var _ resources.Kind = route{}

func (route) Param() configparam.ConfigParam { return param }

func (route) KindName() string { return param.GetName() }

func (route) Export(ctx context.Context, cfClient *client.Client, evHandler export.EventHandler, options resources.Options) error {
	routes, err := Get(ctx, cfClient, options)
	if err != nil {
		return err
	}
	if routes.Len() == 0 {
		evHandler.Warn(erratt.New("no routes found", "routes", param.Value()))
		return nil
	}
	for _, r := range routes.All() {
		evHandler.Resource(convertRoute(ctx, cfClient, r, evHandler, options.ResolveReferences))
	}
	return nil
}

// Get returns the selected routes in the selected spaces, caching the result.
func Get(ctx context.Context, cfClient *client.Client, options resources.Options) (resources.ResourceCache[*res], error) {
	if routeCache != nil {
		return routeCache, nil
	}
	spaces, err := space.Get(ctx, cfClient, options)
	if err != nil {
		return nil, err
	}
	cache := resources.NewResourceCache[*res]()
	// Never list unscoped routes when no spaces have been selected.
	if spaces.Len() > 0 {
		listCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		listOptions := client.NewRouteListOptions()
		listOptions.SpaceGUIDs.Values = spaces.AllIDs()
		routes, err := cfClient.Routes.ListAll(listCtx, listOptions)
		if err != nil {
			return nil, erratt.Errorf("cannot get routes: %w", err)
		}
		for _, r := range routes {
			cache.Set(&res{Route: r, ResourceWithComment: yaml.NewResourceWithComment(nil)})
		}
	}
	if err := resources.SelectCache(ctx, selectionCache{cache}, param, options); err != nil {
		return nil, err
	}
	routeCache = cache
	return routeCache, nil
}
