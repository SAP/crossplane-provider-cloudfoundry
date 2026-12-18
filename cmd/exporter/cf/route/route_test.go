package route

import (
	"net/http"
	"testing"

	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/cftest"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/space"
)

func TestGetSelectsRoutes(t *testing.T) {
	for _, tt := range []struct {
		name      string
		selectors []string
		want      []string
	}{
		{"URL regex", []string{`my-app\.apps\.example\.com/api`}, []string{routeGUID}},
		{"host regex", []string{`my-.*`}, []string{routeGUID}},
		{"exact host", []string{"my-app"}, []string{routeGUID}},
		{"GUID", []string{routeGUID}, []string{routeGUID}},
		{"display value", []string{"my-app.apps.example.com/api - [" + routeGUID + "]"}, []string{routeGUID}},
		{"multiple", []string{"my-app", "other"}, []string{routeGUID, "other-route"}},
		{"no match", []string{"missing"}, nil},
		{"invalid regex", []string{"["}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := setup(t, tt.selectors)
			cfClient, srv := cftest.NewClient(t)
			handleScope(srv)
			srv.Handle("/v3/routes", func(r *http.Request) any {
				require.True(t, cftest.HasFilter(r, "space_guids", "space-1"))
				return []*resource.Route{newRoute().Route, {
					Host: "other", URL: "other.apps.example.com", Resource: resource.Resource{GUID: "other-route"},
				}}
			})
			got, err := Get(ctx, cfClient, resources.Options{})
			require.NoError(t, err)
			require.ElementsMatch(t, tt.want, got.AllIDs())
			cached, err := Get(ctx, cfClient, resources.Options{})
			require.NoError(t, err)
			require.Equal(t, got.AllIDs(), cached.AllIDs())
			require.Len(t, srv.Requests("/v3/routes"), 1)
		})
	}
}

func TestExportSelectAllResolvesReferences(t *testing.T) {
	ctx := setup(t, nil)
	viper.Set(space.KindName, nil)
	cfClient, srv := cftest.NewClient(t)
	handleScope(srv)
	srv.Handle("/v3/routes", func(*http.Request) any { return []*resource.Route{newRoute().Route} })
	handler := &recordingEventHandler{}

	require.NoError(t, route{}.Export(ctx, cfClient, handler, resources.Options{SelectAll: true, ResolveReferences: true}))
	require.Empty(t, handler.warnings)
	require.Len(t, handler.resources, 1)
	managed := handler.resources[0].(*yaml.ResourceWithComment).Resource().(*v1alpha1.Route)
	require.NotNil(t, managed.Spec.ForProvider.DomainRef)
	require.NotNil(t, managed.Spec.ForProvider.SpaceRef)
	validateRoute(t, managed)
}

func TestExportWithoutSelectedSpaces(t *testing.T) {
	ctx := setup(t, []string{".*"})
	viper.Set(space.KindName, []string{"missing"})
	cfClient, srv := cftest.NewClient(t)
	handleScope(srv)
	handler := &recordingEventHandler{}

	require.NoError(t, route{}.Export(ctx, cfClient, handler, resources.Options{}))
	require.Empty(t, srv.Requests("/v3/routes"))
	require.Empty(t, handler.resources)
	require.Len(t, handler.warnings, 1)
	require.ErrorContains(t, handler.warnings[0], "no routes found")
}

func TestGetRoutesAPIError(t *testing.T) {
	ctx := setup(t, []string{".*"})
	cfClient, srv := cftest.NewClient(t)
	handleScope(srv)
	// The unregistered routes endpoint returns an API error.
	_, err := Get(ctx, cfClient, resources.Options{})
	require.ErrorContains(t, err, "cannot get routes")
}

func TestKindRegistered(t *testing.T) {
	require.Contains(t, resources.KindNames(), KindName)
	require.NotNil(t, resources.ExportFn(KindName))
	require.Equal(t, KindName, param.FlagName)
}

func TestResolveReference(t *testing.T) {
	ctx := setup(t, nil)
	cfClient, srv := cftest.NewClient(t)
	handleScope(srv)
	srv.Handle("/v3/routes", func(*http.Request) any {
		return []*resource.Route{newRoute().Route}
	})

	ref := v1alpha1.RouteReference{Route: routeGUID}
	require.NoError(t, ResolveReference(ctx, cfClient, &ref))
	require.Empty(t, ref.Route)
	require.NotNil(t, ref.RouteRef)
	require.Equal(t, newRoute().GenerateK8sResourceName(), ref.RouteRef.Name)

	missing := v1alpha1.RouteReference{Route: "missing-route"}
	require.ErrorContains(t, ResolveReference(ctx, cfClient, &missing), "route reference not found")
	require.Equal(t, "missing-route", missing.Route)
	require.Nil(t, missing.RouteRef)
}
