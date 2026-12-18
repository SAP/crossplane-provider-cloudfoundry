package serviceroutebinding

import (
	"context"
	"net/http"
	"testing"

	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	cpresource "github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/cftest"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/route"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/serviceinstance"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/space"
)

const (
	bindingGUID = "11111111-2222-3333-4444-555555555555"
	routeGUID   = "22222222-3333-4444-5555-666666666666"
	siGUID      = "33333333-4444-5555-6666-777777777777"
)

type recordingEventHandler struct {
	warnings  []error
	resources []cpresource.Object
}

func (h *recordingEventHandler) Warn(err error)               { h.warnings = append(h.warnings, err) }
func (h *recordingEventHandler) Resource(r cpresource.Object) { h.resources = append(h.resources, r) }
func (*recordingEventHandler) Stop()                          {}

func newBinding() *res {
	return &res{
		ServiceRouteBinding: &resource.ServiceRouteBinding{
			Resource:        resource.Resource{GUID: bindingGUID},
			RouteServiceURL: "https://route-service.example.com",
			LastOperation:   resource.LastOperation{Type: "create", State: "succeeded"},
			Relationships: resource.ServiceRouteBindingRelationships{
				Route:           resource.ToOneRelationship{Data: &resource.Relationship{GUID: routeGUID}},
				ServiceInstance: resource.ToOneRelationship{Data: &resource.Relationship{GUID: siGUID}},
			},
		},
		Route: &resource.Route{
			Resource: resource.Resource{GUID: routeGUID},
			Host:     "my-app",
			Path:     "/api",
			URL:      "my-app.apps.example.com/api",
		},
		ServiceInstance: &resource.ServiceInstance{
			Resource: resource.Resource{GUID: siGUID},
			Name:     "my-route-service",
			Type:     "user-provided",
		},
		ResourceWithComment: yaml.NewResourceWithComment(nil),
	}
}

func validateServiceRouteBinding(t *testing.T, managed *exportedServiceRouteBinding) {
	t.Helper()
	cftest.ValidateAgainstCRD(t, managed, v1alpha1.ServiceRouteBinding_GroupVersionKind, "cloudfoundry.crossplane.io_serviceroutebindings.yaml")
}

func TestConvertServiceRouteBinding(t *testing.T) {
	b := newBinding()
	b.Metadata = &resource.Metadata{
		Labels:      map[string]*string{"team": ptr.To("cf"), cpresource.ExternalResourceTagKeyName: ptr.To("source")},
		Annotations: map[string]*string{"note": ptr.To("keep"), cpresource.ExternalResourceTagKeyProvider: ptr.To("provider")},
	}
	b.AddComment("source comment")
	handler := &recordingEventHandler{}

	got := convertServiceRouteBinding(context.Background(), nil, b, handler, false)
	managed := got.Resource().(*exportedServiceRouteBinding)
	require.Equal(t, v1alpha1.ServiceRouteBinding_Kind, managed.Kind)
	require.Equal(t, v1alpha1.CRDGroupVersion.String(), managed.APIVersion)
	require.Equal(t, "my-route-service.my-app.apps.example.com-api.x"+bindingGUID, managed.Name)
	require.Equal(t, bindingGUID, managed.Annotations["crossplane.io/external-name"])
	require.Equal(t, xpv2.ManagementPolicies{xpv2.ManagementActionObserve}, managed.Spec.ManagementPolicies)
	require.Equal(t, v1alpha1.ServiceRouteBindingParameters{
		RouteReference:           v1alpha1.RouteReference{Route: routeGUID},
		ServiceInstanceReference: v1alpha1.ServiceInstanceReference{ServiceInstance: siGUID},
		ResourceMetadata: v1alpha1.ResourceMetadata{
			Labels:      map[string]*string{"team": ptr.To("cf")},
			Annotations: map[string]*string{"note": ptr.To("keep")},
		},
	}, managed.Spec.ForProvider)
	require.Equal(t, v1alpha1.ServiceRouteBindingStatus{}, managed.Status, "controller-owned fields must not be exported")
	manifest, err := yaml.Marshal(got)
	require.NoError(t, err)
	for _, field := range []string{"lastOperation:", "links:", "guid:", "parameters:", "status:"} {
		require.NotContains(t, manifest, field)
	}
	require.Empty(t, handler.warnings)
	comment, ok := got.Comment()
	require.True(t, ok)
	require.Contains(t, comment, "source comment")
	validateServiceRouteBinding(t, managed)
}

func TestConvertServiceRouteBindingWithoutOptionalFields(t *testing.T) {
	b := newBinding()
	b.Route = nil
	b.ServiceInstance = nil
	b.Metadata = nil
	b.Relationships = resource.ServiceRouteBindingRelationships{}
	handler := &recordingEventHandler{}

	managed := convertServiceRouteBinding(context.Background(), nil, b, handler, true).Resource().(*exportedServiceRouteBinding)
	require.Equal(t, KindName+".x"+bindingGUID, managed.Name)
	require.Empty(t, managed.Spec.ForProvider.Route)
	require.Empty(t, managed.Spec.ForProvider.ServiceInstance)
	require.Nil(t, managed.Spec.ForProvider.RouteRef)
	require.Nil(t, managed.Spec.ForProvider.ServiceInstanceRef)
	require.Equal(t, v1alpha1.ServiceRouteBindingStatus{}, managed.Status)
	require.Empty(t, handler.warnings)
}

func setup(t *testing.T, selectors []string) context.Context {
	t.Helper()
	reset := func() {
		viper.Reset()
		org.Reset()
		space.Reset()
		route.Reset()
		serviceinstance.Reset()
		Reset()
	}
	reset()
	t.Cleanup(reset)
	viper.Set(org.KindName, []string{"my-org"})
	viper.Set(space.KindName, []string{".*"})
	if selectors != nil {
		viper.Set(KindName, selectors)
	}
	return context.Background()
}

func handleScope(srv *cftest.Server) {
	srv.Handle("/v3/organizations", func(*http.Request) any {
		return []*resource.Organization{{Name: "my-org", Resource: resource.Resource{GUID: "org-1"}}}
	})
	srv.Handle("/v3/spaces", func(*http.Request) any {
		return []*resource.Space{{Name: "My_Space", Resource: resource.Resource{GUID: "space-1"}}}
	})
	srv.Handle("/v3/routes", func(*http.Request) any {
		return []*resource.Route{{
			Host: "my-app", Path: "/api", URL: "my-app.apps.example.com/api",
			Resource: resource.Resource{GUID: routeGUID},
		}}
	})
	srv.Handle("/v3/service_instances", func(*http.Request) any {
		return []*resource.ServiceInstance{{
			Name: "my-route-service", Type: "user-provided",
			Resource: resource.Resource{GUID: siGUID},
		}}
	})
}

func TestConvertServiceRouteBindingResolvesReferences(t *testing.T) {
	ctx := setup(t, nil)
	cfClient, srv := cftest.NewClient(t)
	handleScope(srv)
	handler := &recordingEventHandler{}

	managed := convertServiceRouteBinding(ctx, cfClient, newBinding(), handler, true).Resource().(*exportedServiceRouteBinding)
	require.Empty(t, handler.warnings)
	require.Empty(t, managed.Spec.ForProvider.Route)
	require.Empty(t, managed.Spec.ForProvider.ServiceInstance)
	routeName, err := route.GetK8sResourceNameByID(ctx, cfClient, routeGUID)
	require.NoError(t, err)
	siName, err := serviceinstance.GetK8sResourceNameByID(ctx, cfClient, siGUID)
	require.NoError(t, err)
	require.Equal(t, &xpv2.Reference{Name: routeName}, managed.Spec.ForProvider.RouteRef)
	require.Equal(t, &xpv2.Reference{Name: siName}, managed.Spec.ForProvider.ServiceInstanceRef)
	validateServiceRouteBinding(t, managed)
}

func TestConvertServiceRouteBindingKeepsUnresolvedGUIDs(t *testing.T) {
	ctx := setup(t, nil)
	cfClient, srv := cftest.NewClient(t)
	handleScope(srv)
	b := newBinding()
	b.Relationships.Route.Data.GUID = "missing-route"
	b.Relationships.ServiceInstance.Data.GUID = "missing-si"
	handler := &recordingEventHandler{}

	managed := convertServiceRouteBinding(ctx, cfClient, b, handler, true).Resource().(*exportedServiceRouteBinding)
	require.Len(t, handler.warnings, 2)
	require.ErrorContains(t, handler.warnings[0], "cannot resolve route reference")
	require.ErrorContains(t, handler.warnings[1], "cannot resolve service instance reference")
	require.Equal(t, "missing-route", managed.Spec.ForProvider.Route)
	require.Equal(t, "missing-si", managed.Spec.ForProvider.ServiceInstance)
	require.Nil(t, managed.Spec.ForProvider.RouteRef)
	require.Nil(t, managed.Spec.ForProvider.ServiceInstanceRef)
	validateServiceRouteBinding(t, managed)
}
