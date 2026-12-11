package app

import (
	"context"
	"net/http"
	"testing"

	"github.com/cloudfoundry/go-cfclient/v3/resource"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/cftest"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/space"
)

func TestGet_SelectsApps(t *testing.T) {
	tests := []struct {
		name    string
		spaces  []string
		apps    []string
		wantIDs []string
	}{
		{name: "display value", spaces: []string{".*"}, apps: []string{"My App - [app-1]"}, wantIDs: []string{"app-1"}},
		{name: "regex on CF name", spaces: []string{".*"}, apps: []string{"worker"}, wantIDs: []string{"app-2"}},
		{name: "space typo exports no apps", spaces: []string{"does-not-exist"}, apps: []string{".*"}, wantIDs: []string{}},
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
			viper.Set(param.GetName(), tt.apps)

			cfClient, srv := cftest.NewClient(t)
			srv.Handle("/v3/organizations", func(*http.Request) any {
				return []*resource.Organization{{Name: "my-org", Resource: resource.Resource{GUID: "org-1"}}}
			})
			srv.Handle("/v3/spaces", func(*http.Request) any {
				return []*resource.Space{{Name: "my-space", Resource: resource.Resource{GUID: "space-1"}}}
			})
			srv.Handle("/v3/apps", func(r *http.Request) any {
				require.True(t, cftest.HasFilter(r, "space_guids", "space-1"), "apps must be filtered by the selected spaces: %s", r.URL.RawQuery)
				return []*resource.App{
					{Name: "My App", Resource: resource.Resource{GUID: "app-1"}},
					{Name: "worker", Resource: resource.Resource{GUID: "app-2"}},
				}
			})

			apps, err := Get(context.Background(), cfClient, resources.Options{})

			require.NoError(t, err)
			require.ElementsMatch(t, tt.wantIDs, apps.AllIDs())
			if len(tt.wantIDs) == 0 {
				require.Empty(t, srv.Requests("/v3/apps"), "no apps must be listed without selected spaces")
			}
		})
	}
}

// exportTwoWorkerApps exports two apps named worker from the spaces dev
// and prod, and returns the names of the exported App resources.
func exportTwoWorkerApps(t *testing.T, options resources.Options, apps []string) []string {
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
		viper.Set(param.GetName(), apps)
	}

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
	srv.Handle("/v3/apps", func(*http.Request) any {
		newApp := func(guid, spaceGUID string) *resource.App {
			return &resource.App{
				Name:      "worker",
				Resource:  resource.Resource{GUID: guid},
				Lifecycle: resource.Lifecycle{Type: lifecycleDocker, Data: &resource.DockerLifecycle{}},
				Metadata:  &resource.Metadata{},
				Relationships: resource.AppRelationships{
					Space: resource.ToOneRelationship{Data: &resource.Relationship{GUID: spaceGUID}},
				},
			}
		}
		return []*resource.App{
			newApp("11111111-1111-1111-1111-111111111111", "space-dev"),
			newApp("22222222-2222-2222-2222-222222222222", "space-prod"),
		}
	})
	srv.HandleRaw("/v3/apps/11111111-1111-1111-1111-111111111111/manifest", workerManifest)
	srv.HandleRaw("/v3/apps/22222222-2222-2222-2222-222222222222/manifest", workerManifest)

	evHandler := &mockEventHandler{}
	require.NoError(t, app{}.Export(context.Background(), cfClient, evHandler, options))

	names := make([]string, len(evHandler.resources))
	for i, r := range evHandler.resources {
		names[i] = r.GetName()
	}
	return names
}

const workerManifest = "applications:\n- name: worker\n  docker:\n    image: worker:1.0\n"

func TestSameNamedAppsInDifferentSpacesGetUniqueNames(t *testing.T) {
	want := []string{
		"worker.x11111111-1111-1111-1111-111111111111",
		"worker.x22222222-2222-2222-2222-222222222222",
	}

	t.Run("export all", func(t *testing.T) {
		require.Equal(t, want, exportTwoWorkerApps(t, resources.Options{SelectAll: true}, nil))
	})
	t.Run("selective export", func(t *testing.T) {
		require.Equal(t, want, exportTwoWorkerApps(t, resources.Options{}, []string{"worker"}))
	})
}

func TestAppNamesAreStable(t *testing.T) {
	first := &res{App: &resource.App{Name: "worker", Resource: resource.Resource{GUID: "a1111111-1111-1111-1111-111111111111"}}}
	// Another app with the same name in another space must not change
	// the name of the first one, so re-exports keep matching it.
	second := &res{App: &resource.App{Name: "worker", Resource: resource.Resource{GUID: "b2222222-2222-2222-2222-222222222222"}}}

	require.Equal(t, "worker.a1111111-1111-1111-1111-111111111111", first.GenerateK8sResourceName())
	require.Equal(t, "worker.b2222222-2222-2222-2222-222222222222", second.GenerateK8sResourceName())
}
