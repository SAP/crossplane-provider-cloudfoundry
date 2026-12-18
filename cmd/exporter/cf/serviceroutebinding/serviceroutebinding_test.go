package serviceroutebinding

import (
	"net/http"
	"testing"

	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/cftest"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/space"
)

func TestGetSelectsServiceRouteBindings(t *testing.T) {
	const (
		otherBindingGUID = "44444444-5555-6666-7777-888888888888"
		otherRouteGUID   = "55555555-6666-7777-8888-999999999999"
		otherSIGUID      = "66666666-7777-8888-9999-000000000000"
	)

	for _, tt := range []struct {
		name      string
		selectors []string
		want      []string
	}{
		{"display name regex", []string{`my-route-service\.my-app\.apps\.example\.com/api`}, []string{bindingGUID}},
		{"service instance prefix regex", []string{`my-route-service\..*`}, []string{bindingGUID}},
		{"GUID", []string{bindingGUID}, []string{bindingGUID}},
		{"display value", []string{"my-route-service.my-app.apps.example.com/api - [" + bindingGUID + "]"}, []string{bindingGUID}},
		{"multiple", []string{`my-route-service\..*`, `other-service\..*`}, []string{bindingGUID, otherBindingGUID}},
		{"no match", []string{"missing"}, nil},
		{"invalid regex", []string{"["}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := setup(t, tt.selectors)
			cfClient, srv := cftest.NewClient(t)
			handleScope(srv)
			srv.Handle("/v3/routes", func(r *http.Request) any {
				require.True(t, cftest.HasFilter(r, "space_guids", "space-1"))
				return []*resource.Route{
					newBinding().Route,
					{Host: "other", URL: "other.apps.example.com", Resource: resource.Resource{GUID: otherRouteGUID}},
				}
			})
			srv.Handle("/v3/service_route_bindings", func(r *http.Request) any {
				require.True(t, cftest.HasFilter(r, "route_guids", routeGUID, otherRouteGUID))
				return []*resource.ServiceRouteBinding{
					newBinding().ServiceRouteBinding,
					{
						Resource: resource.Resource{GUID: otherBindingGUID},
						Relationships: resource.ServiceRouteBindingRelationships{
							Route:           resource.ToOneRelationship{Data: &resource.Relationship{GUID: otherRouteGUID}},
							ServiceInstance: resource.ToOneRelationship{Data: &resource.Relationship{GUID: otherSIGUID}},
						},
					},
				}
			})
			srv.Handle("/v3/service_instances", func(r *http.Request) any {
				require.True(t, cftest.HasFilter(r, "guids", siGUID, otherSIGUID))
				return []*resource.ServiceInstance{
					newBinding().ServiceInstance,
					{Name: "other-service", Type: "user-provided", Resource: resource.Resource{GUID: otherSIGUID}},
				}
			})

			got, err := Get(ctx, cfClient, resources.Options{})
			require.NoError(t, err)
			require.ElementsMatch(t, tt.want, got.AllIDs())

			cached, err := Get(ctx, cfClient, resources.Options{})
			require.NoError(t, err)
			require.Equal(t, got.AllIDs(), cached.AllIDs())
			require.Len(t, srv.Requests("/v3/service_route_bindings"), 1)
		})
	}
}

func TestExportSelectAllResolvesReferences(t *testing.T) {
	ctx := setup(t, nil)
	viper.Set(space.KindName, nil)
	cfClient, srv := cftest.NewClient(t)
	handleScope(srv)
	srv.Handle("/v3/service_route_bindings", func(*http.Request) any {
		return []*resource.ServiceRouteBinding{newBinding().ServiceRouteBinding}
	})
	handler := &recordingEventHandler{}

	require.NoError(t, serviceRouteBinding{}.Export(ctx, cfClient, handler, resources.Options{SelectAll: true, ResolveReferences: true}))
	require.Empty(t, handler.warnings)
	require.Len(t, handler.resources, 1)
	managed := handler.resources[0].(*yaml.ResourceWithComment).Resource().(*exportedServiceRouteBinding)
	require.NotNil(t, managed.Spec.ForProvider.RouteRef)
	require.NotNil(t, managed.Spec.ForProvider.ServiceInstanceRef)
	validateServiceRouteBinding(t, managed)
}

func TestExportWithoutSelectedSpaces(t *testing.T) {
	ctx := setup(t, []string{".*"})
	viper.Set(space.KindName, []string{"missing"})
	cfClient, srv := cftest.NewClient(t)
	handleScope(srv)
	handler := &recordingEventHandler{}

	require.NoError(t, serviceRouteBinding{}.Export(ctx, cfClient, handler, resources.Options{}))
	require.Empty(t, srv.Requests("/v3/routes"))
	require.Empty(t, srv.Requests("/v3/service_route_bindings"))
	require.Empty(t, handler.resources)
	require.Len(t, handler.warnings, 1)
	require.ErrorContains(t, handler.warnings[0], "no service route bindings found")
}

func TestExportWithoutRoutesInSelectedSpaces(t *testing.T) {
	ctx := setup(t, []string{".*"})
	cfClient, srv := cftest.NewClient(t)
	handleScope(srv)
	srv.Handle("/v3/routes", func(*http.Request) any { return []*resource.Route{} })
	handler := &recordingEventHandler{}

	require.NoError(t, serviceRouteBinding{}.Export(ctx, cfClient, handler, resources.Options{}))
	require.Empty(t, srv.Requests("/v3/service_route_bindings"))
	require.Empty(t, handler.resources)
	require.Len(t, handler.warnings, 1)
	require.ErrorContains(t, handler.warnings[0], "no service route bindings found")
}

func TestGetServiceRouteBindingsAPIError(t *testing.T) {
	ctx := setup(t, []string{".*"})
	cfClient, srv := cftest.NewClient(t)
	handleScope(srv)
	// The unregistered service_route_bindings endpoint returns an API error.
	_, err := Get(ctx, cfClient, resources.Options{})
	require.ErrorContains(t, err, "cannot get service route bindings")
}

func TestKindRegistered(t *testing.T) {
	require.Contains(t, resources.KindNames(), KindName)
	require.NotNil(t, resources.ExportFn(KindName))
	require.Equal(t, KindName, param.FlagName)
}
