package route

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
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/domain"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/space"
)

const routeGUID = "11111111-2222-3333-4444-555555555555"

type recordingEventHandler struct {
	warnings  []error
	resources []cpresource.Object
}

func (h *recordingEventHandler) Warn(err error)               { h.warnings = append(h.warnings, err) }
func (h *recordingEventHandler) Resource(r cpresource.Object) { h.resources = append(h.resources, r) }
func (*recordingEventHandler) Stop()                          {}

func newRoute() *res {
	return &res{
		Route: &resource.Route{
			Resource: resource.Resource{GUID: routeGUID},
			Host:     "my-app", Path: "/api", URL: "my-app.apps.example.com/api", Protocol: "http",
			Relationships: resource.RouteRelationships{
				Domain: resource.ToOneRelationship{Data: &resource.Relationship{GUID: "domain-1"}},
				Space:  resource.ToOneRelationship{Data: &resource.Relationship{GUID: "space-1"}},
			},
		},
		ResourceWithComment: yaml.NewResourceWithComment(nil),
	}
}

func validateRoute(t *testing.T, managed *v1alpha1.Route) {
	t.Helper()
	cftest.ValidateAgainstCRD(t, managed, v1alpha1.RouteGroupVersionKind, "cloudfoundry.crossplane.io_routes.yaml")
}

func TestConvertRoute(t *testing.T) {
	r := newRoute()
	r.Port = ptr.To(61000)
	r.Options = &resource.RouteOptions{LoadBalancing: "least-connections"}
	r.Metadata = &resource.Metadata{
		Labels:      map[string]*string{"team": ptr.To("cf"), cpresource.ExternalResourceTagKeyName: ptr.To("source")},
		Annotations: map[string]*string{"note": ptr.To("keep"), cpresource.ExternalResourceTagKeyProvider: ptr.To("provider")},
	}
	r.Destinations = []resource.RouteDestination{
		{
			GUID: ptr.To("destination-1"), Port: ptr.To(8080), Protocol: ptr.To("http1"),
			App: resource.RouteDestinationApp{GUID: ptr.To("app-1"), Process: &resource.RouteDestinationAppProcess{Type: "web"}},
		},
		{GUID: ptr.To("destination-2"), App: resource.RouteDestinationApp{GUID: ptr.To("app-2")}},
	}
	r.AddComment("source comment")
	handler := &recordingEventHandler{}

	got := convertRoute(context.Background(), nil, r, handler, false)
	managed := got.Resource().(*v1alpha1.Route)
	require.Equal(t, v1alpha1.RouteKind, managed.Kind)
	require.Equal(t, v1alpha1.CRDGroupVersion.String(), managed.APIVersion)
	require.Equal(t, "my-app.apps.example.com-api.x"+routeGUID, managed.Name)
	require.Equal(t, routeGUID, managed.Annotations["crossplane.io/external-name"])
	require.Equal(t, xpv2.ManagementPolicies{xpv2.ManagementActionObserve}, managed.Spec.ManagementPolicies)
	require.Equal(t, v1alpha1.RouteParameters{
		Host: ptr.To(r.Host), Path: ptr.To(r.Path), Port: ptr.To(61000),
		DomainReference: v1alpha1.DomainReference{Domain: ptr.To("domain-1")},
		SpaceReference:  v1alpha1.SpaceReference{Space: ptr.To("space-1")},
		Options:         &v1alpha1.RouteOptions{LoadBalancing: "least-connections"},
		ResourceMetadata: v1alpha1.ResourceMetadata{
			Labels:      map[string]*string{"team": ptr.To("cf")},
			Annotations: map[string]*string{"note": ptr.To("keep")},
		},
	}, managed.Spec.ForProvider)
	require.Equal(t, v1alpha1.RouteStatus{}, managed.Status, "controller-owned fields must not be exported")
	manifest, err := yaml.Marshal(got)
	require.NoError(t, err)
	for _, field := range []string{"url:", "destinations:", "protocol:", "guid:"} {
		require.NotContains(t, manifest, field)
	}
	require.Empty(t, handler.warnings)
	comment, ok := got.Comment()
	require.True(t, ok)
	require.Contains(t, comment, "source comment")
	validateRoute(t, managed)
}

func TestConvertRouteWithoutOptionalFields(t *testing.T) {
	r := newRoute()
	r.Host, r.Path = "", ""
	r.Relationships = resource.RouteRelationships{}
	handler := &recordingEventHandler{}

	managed := convertRoute(context.Background(), nil, r, handler, true).Resource().(*v1alpha1.Route)
	require.Nil(t, managed.Spec.ForProvider.Port)
	require.Nil(t, managed.Spec.ForProvider.Options)
	require.Nil(t, managed.Spec.ForProvider.Domain)
	require.Nil(t, managed.Spec.ForProvider.Space)
	require.Equal(t, ptr.To(""), managed.Spec.ForProvider.Host)
	require.Equal(t, ptr.To(""), managed.Spec.ForProvider.Path)
	require.Equal(t, v1alpha1.RouteStatus{}, managed.Status)
	require.Empty(t, handler.warnings)
	validateRoute(t, managed)
}

func setup(t *testing.T, selectors []string) context.Context {
	t.Helper()
	reset := func() {
		viper.Reset()
		org.Reset()
		space.Reset()
		domain.Reset()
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
	srv.Handle("/v3/domains", func(*http.Request) any {
		return []*resource.Domain{{Name: "Apps.Example.com", Resource: resource.Resource{GUID: "domain-1"}}}
	})
}

func TestConvertRouteResolvesReferences(t *testing.T) {
	ctx := setup(t, nil)
	cfClient, srv := cftest.NewClient(t)
	handleScope(srv)
	handler := &recordingEventHandler{}

	managed := convertRoute(ctx, cfClient, newRoute(), handler, true).Resource().(*v1alpha1.Route)
	require.Empty(t, handler.warnings)
	require.Nil(t, managed.Spec.ForProvider.Domain)
	require.Nil(t, managed.Spec.ForProvider.Space)
	domainName, err := domain.GetK8sResourceNameByID(ctx, cfClient, "domain-1")
	require.NoError(t, err)
	spaceName, err := space.GetK8sResourceNameByID(ctx, cfClient, "space-1")
	require.NoError(t, err)
	require.Equal(t, &xpv2.Reference{Name: domainName}, managed.Spec.ForProvider.DomainRef)
	require.Equal(t, &xpv2.Reference{Name: spaceName}, managed.Spec.ForProvider.SpaceRef)
	validateRoute(t, managed)
}

func TestConvertRouteKeepsUnresolvedGUIDs(t *testing.T) {
	ctx := setup(t, nil)
	cfClient, srv := cftest.NewClient(t)
	handleScope(srv)
	r := newRoute()
	r.Relationships.Domain.Data.GUID = "missing-domain"
	r.Relationships.Space.Data.GUID = "missing-space"
	handler := &recordingEventHandler{}

	managed := convertRoute(ctx, cfClient, r, handler, true).Resource().(*v1alpha1.Route)
	require.Len(t, handler.warnings, 2)
	require.ErrorContains(t, handler.warnings[0], "cannot resolve domain reference")
	require.ErrorContains(t, handler.warnings[1], "cannot resolve space reference")
	require.Equal(t, ptr.To("missing-domain"), managed.Spec.ForProvider.Domain)
	require.Equal(t, ptr.To("missing-space"), managed.Spec.ForProvider.Space)
	require.Nil(t, managed.Spec.ForProvider.DomainRef)
	require.Nil(t, managed.Spec.ForProvider.SpaceRef)
	validateRoute(t, managed)
}
