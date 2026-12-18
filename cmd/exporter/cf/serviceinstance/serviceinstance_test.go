package serviceinstance

import (
	"context"
	"net/http"
	"testing"

	"github.com/cloudfoundry/go-cfclient/v3/resource"
	cpresource "github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/cftest"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/space"
)

func TestGet_SelectsServiceInstances(t *testing.T) {
	tests := []struct {
		name      string
		spaces    []string
		instances []string
		wantIDs   []string
	}{
		{name: "display value", spaces: []string{".*"}, instances: []string{"My DB - [si-1]"}, wantIDs: []string{"si-1"}},
		{name: "regex on CF name", spaces: []string{".*"}, instances: []string{"cache-.*"}, wantIDs: []string{"si-2"}},
		{name: "space typo exports no service instances", spaces: []string{"does-not-exist"}, instances: []string{".*"}, wantIDs: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			org.Reset()
			space.Reset()
			Reset()
			t.Cleanup(func() {
				viper.Reset()
				org.Reset()
				space.Reset()
				Reset()
			})
			viper.Set(org.KindName, []string{".*"})
			viper.Set(space.KindName, tt.spaces)
			viper.Set(param.GetName(), tt.instances)

			cfClient, srv := cftest.NewClient(t)
			srv.Handle("/v3/organizations", func(*http.Request) any {
				return []*resource.Organization{{Name: "my-org", Resource: resource.Resource{GUID: "org-1"}}}
			})
			srv.Handle("/v3/spaces", func(*http.Request) any {
				return []*resource.Space{{Name: "my-space", Resource: resource.Resource{GUID: "space-1"}}}
			})
			srv.Handle("/v3/service_instances", func(r *http.Request) any {
				require.True(t, cftest.HasFilter(r, "space_guids", "space-1"), "service instances must be filtered by the selected spaces: %s", r.URL.RawQuery)
				return []*resource.ServiceInstance{
					{Name: "My DB", Resource: resource.Resource{GUID: "si-1"}},
					{Name: "cache-redis", Resource: resource.Resource{GUID: "si-2"}},
				}
			})

			instances, err := Get(context.Background(), cfClient, resources.Options{})

			require.NoError(t, err)
			require.ElementsMatch(t, tt.wantIDs, instances.AllIDs())
			if len(tt.wantIDs) == 0 {
				require.Empty(t, srv.Requests("/v3/service_instances"), "no service instances must be listed without selected spaces")
			}
		})
	}
}

type recordingEventHandler struct {
	resources []cpresource.Object
}

func (*recordingEventHandler) Warn(error) {}

func (h *recordingEventHandler) Resource(r cpresource.Object) {
	h.resources = append(h.resources, r)
}

func (*recordingEventHandler) Stop() {}

// exportTwoDBInstances exports two user-provided service instances named
// db from the spaces dev and prod, and returns the names of the exported
// ServiceInstance resources.
func exportTwoDBInstances(t *testing.T, options resources.Options) []string {
	t.Helper()
	viper.Reset()
	org.Reset()
	space.Reset()
	Reset()
	t.Cleanup(func() {
		viper.Reset()
		org.Reset()
		space.Reset()
		Reset()
	})
	viper.Set(org.KindName, []string{".*"})
	if !options.SelectAll {
		viper.Set(space.KindName, []string{".*"})
		viper.Set(param.GetName(), []string{"db"})
	}

	const (
		devGUID  = "11111111-1111-1111-1111-111111111111"
		prodGUID = "22222222-2222-2222-2222-222222222222"
	)
	cfClient, srv := cftest.NewClient(t)
	srv.Handle("/v3/organizations", func(*http.Request) any {
		return []*resource.Organization{{Name: "my-org", Resource: resource.Resource{GUID: "org-1"}}}
	})
	srv.Handle("/v3/spaces", func(*http.Request) any {
		return []*resource.Space{
			{Name: "dev", Resource: resource.Resource{GUID: "space-dev"}},
			{Name: "prod", Resource: resource.Resource{GUID: "space-prod"}},
		}
	})
	srv.Handle("/v3/service_instances", func(*http.Request) any {
		newInstance := func(guid, spaceGUID string) *resource.ServiceInstance {
			return &resource.ServiceInstance{
				Name:     "db",
				Type:     "user-provided",
				Resource: resource.Resource{GUID: guid},
				Metadata: &resource.Metadata{},
				Relationships: resource.ServiceInstanceRelationships{
					Space: &resource.ToOneRelationship{Data: &resource.Relationship{GUID: spaceGUID}},
				},
			}
		}
		return []*resource.ServiceInstance{
			newInstance(devGUID, "space-dev"),
			newInstance(prodGUID, "space-prod"),
		}
	})
	srv.HandleRaw("/v3/service_instances/"+devGUID+"/credentials", "{}")
	srv.HandleRaw("/v3/service_instances/"+prodGUID+"/credentials", "{}")

	evHandler := &recordingEventHandler{}
	require.NoError(t, serviceinstance{}.Export(context.Background(), cfClient, evHandler, options))

	names := make([]string, len(evHandler.resources))
	for i, r := range evHandler.resources {
		names[i] = r.GetName()
	}
	return names
}

func TestSameNamedServiceInstancesInDifferentSpacesGetUniqueNames(t *testing.T) {
	want := []string{
		"db.x11111111-1111-1111-1111-111111111111",
		"db.x22222222-2222-2222-2222-222222222222",
	}

	t.Run("export all", func(t *testing.T) {
		require.Equal(t, want, exportTwoDBInstances(t, resources.Options{SelectAll: true}))
	})
	t.Run("selective export", func(t *testing.T) {
		require.Equal(t, want, exportTwoDBInstances(t, resources.Options{}))
	})
}

func TestResolveReference(t *testing.T) {
	viper.Reset()
	org.Reset()
	space.Reset()
	Reset()
	t.Cleanup(func() {
		viper.Reset()
		org.Reset()
		space.Reset()
		Reset()
	})
	viper.Set(org.KindName, []string{".*"})
	viper.Set(space.KindName, []string{".*"})

	const siGUID = "11111111-1111-1111-1111-111111111111"
	cfClient, srv := cftest.NewClient(t)
	srv.Handle("/v3/organizations", func(*http.Request) any {
		return []*resource.Organization{{Name: "my-org", Resource: resource.Resource{GUID: "org-1"}}}
	})
	srv.Handle("/v3/spaces", func(*http.Request) any {
		return []*resource.Space{{Name: "my-space", Resource: resource.Resource{GUID: "space-1"}}}
	})
	srv.Handle("/v3/service_instances", func(*http.Request) any {
		return []*resource.ServiceInstance{{Name: "my-db", Resource: resource.Resource{GUID: siGUID}}}
	})

	ref := v1alpha1.ServiceInstanceReference{ServiceInstance: siGUID}
	require.NoError(t, ResolveReference(context.Background(), cfClient, &ref))
	require.Empty(t, ref.ServiceInstance)
	require.NotNil(t, ref.ServiceInstanceRef)
	require.Equal(t, "my-db.x"+siGUID, ref.ServiceInstanceRef.Name)

	missing := v1alpha1.ServiceInstanceReference{ServiceInstance: "missing-si"}
	require.ErrorContains(t, ResolveReference(context.Background(), cfClient, &missing), "service instance reference not found")
	require.Equal(t, "missing-si", missing.ServiceInstance)
	require.Nil(t, missing.ServiceInstanceRef)
}
