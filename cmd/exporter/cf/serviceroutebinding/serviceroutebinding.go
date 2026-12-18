// Package serviceroutebinding exports Cloud Foundry service route bindings as Crossplane ServiceRouteBinding resources.
package serviceroutebinding

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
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

const KindName = "serviceroutebinding"

var (
	bindingCache resources.ResourceCache[*res]
	param        = configparam.StringSlice(KindName, "Cloud Foundry service route binding GUID or regex expression for display name.").
			WithFlagName(KindName)
)

func init() {
	resources.RegisterKind(serviceRouteBinding{})
}

// Reset clears the memoized service route binding cache. Intended for tests.
func Reset() {
	bindingCache = nil
}

type res struct {
	*resource.ServiceRouteBinding
	Route           *resource.Route
	ServiceInstance *resource.ServiceInstance
	*yaml.ResourceWithComment
}

var _ resources.CfResource = &res{}

func (r *res) GetID() string { return r.GUID }

func (r *res) GetDisplayName() string {
	siName := ""
	if r.ServiceInstance != nil {
		siName = r.ServiceInstance.Name
	}
	routeName := ""
	if r.Route != nil {
		routeName = r.Route.URL
		if routeName == "" {
			routeName = r.Route.Host
		}
	}
	switch {
	case siName != "" && routeName != "":
		return fmt.Sprintf("%s.%s", siName, routeName)
	case siName != "":
		return siName
	default:
		return routeName
	}
}

func (r *res) GetExternalName() string { return r.GUID }

// GenerateK8sResourceName retains the GUID because service route bindings
// have no unique name of their own in Cloud Foundry.
func (r *res) GenerateK8sResourceName() string {
	name := r.GetDisplayName()
	if name == "" {
		name = KindName
	}
	k8sName, err := resources.GenerateK8sResourceName(r.GUID, name)
	if err != nil {
		r.AddComment(fmt.Sprintf("error sanitizing name: %s", name))
	}
	return k8sName
}

type serviceRouteBinding struct{}

var _ resources.Kind = serviceRouteBinding{}

func (serviceRouteBinding) Param() configparam.ConfigParam { return param }

func (serviceRouteBinding) KindName() string { return param.GetName() }

func (serviceRouteBinding) Export(ctx context.Context, cfClient *client.Client, evHandler export.EventHandler, options resources.Options) error {
	bindings, err := Get(ctx, cfClient, options)
	if err != nil {
		return err
	}
	if bindings.Len() == 0 {
		evHandler.Warn(erratt.New("no service route bindings found", "serviceroutebindings", param.Value()))
		return nil
	}
	for _, b := range bindings.All() {
		slog.Debug("exporting serviceroutebinding", "guid", b.GUID)
		evHandler.Resource(convertServiceRouteBinding(ctx, cfClient, b, evHandler, options.ResolveReferences))
	}
	return nil
}

// Get returns the selected service route bindings for routes in the selected
// spaces, caching the result.
func Get(ctx context.Context, cfClient *client.Client, options resources.Options) (resources.ResourceCache[*res], error) {
	if bindingCache != nil {
		return bindingCache, nil
	}
	spaces, err := space.Get(ctx, cfClient, options)
	if err != nil {
		return nil, err
	}
	cache := resources.NewResourceCache[*res]()
	// Never list unscoped service route bindings when no spaces have been selected.
	if spaces.Len() > 0 {
		if err := loadBindings(ctx, cfClient, spaces.AllIDs(), cache); err != nil {
			return nil, err
		}
	}
	if err := resources.SelectCache(ctx, cache, param, options); err != nil {
		return nil, err
	}
	slog.Debug("service route bindings selected", "serviceroutebindings", cache.AllIDs())
	bindingCache = cache
	return bindingCache, nil
}

func loadBindings(ctx context.Context, cfClient *client.Client, spaceGUIDs []string, cache resources.ResourceCache[*res]) error {
	listCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	routeOpts := client.NewRouteListOptions()
	routeOpts.SpaceGUIDs.Values = spaceGUIDs
	routes, err := cfClient.Routes.ListAll(listCtx, routeOpts)
	if err != nil {
		return erratt.Errorf("cannot get routes for service route bindings: %w", err)
	}
	if len(routes) == 0 {
		return nil
	}

	routesByGUID := make(map[string]*resource.Route, len(routes))
	routeGUIDs := make([]string, 0, len(routes))
	for _, r := range routes {
		routesByGUID[r.GUID] = r
		routeGUIDs = append(routeGUIDs, r.GUID)
	}
	slices.Sort(routeGUIDs)

	bindingOpts := client.NewServiceRouteBindingListOptions()
	bindingOpts.RouteGUIDs.Values = routeGUIDs
	bindings, err := cfClient.ServiceRouteBindings.ListAll(listCtx, bindingOpts)
	if err != nil {
		return erratt.Errorf("cannot get service route bindings: %w", err)
	}
	if len(bindings) == 0 {
		return nil
	}

	siByGUID, err := listServiceInstances(listCtx, cfClient, bindings)
	if err != nil {
		return err
	}

	for _, b := range bindings {
		r := &res{
			ServiceRouteBinding: b,
			ResourceWithComment: yaml.NewResourceWithComment(nil),
		}
		if rel := b.Relationships.Route.Data; rel != nil {
			r.Route = routesByGUID[rel.GUID]
		}
		if rel := b.Relationships.ServiceInstance.Data; rel != nil {
			r.ServiceInstance = siByGUID[rel.GUID]
		}
		cache.Set(r)
	}
	return nil
}

func listServiceInstances(ctx context.Context, cfClient *client.Client, bindings []*resource.ServiceRouteBinding) (map[string]*resource.ServiceInstance, error) {
	guidsSet := make(map[string]struct{}, len(bindings))
	for _, b := range bindings {
		if rel := b.Relationships.ServiceInstance.Data; rel != nil && rel.GUID != "" {
			guidsSet[rel.GUID] = struct{}{}
		}
	}
	if len(guidsSet) == 0 {
		return nil, nil
	}

	siOpts := client.NewServiceInstanceListOptions()
	siOpts.GUIDs.Values = slices.Sorted(maps.Keys(guidsSet))
	instances, err := cfClient.ServiceInstances.ListAll(ctx, siOpts)
	if err != nil {
		return nil, erratt.Errorf("cannot get service instances for service route bindings: %w", err)
	}

	siByGUID := make(map[string]*resource.ServiceInstance, len(instances))
	for _, si := range instances {
		siByGUID[si.GUID] = si
	}
	return siByGUID, nil
}
