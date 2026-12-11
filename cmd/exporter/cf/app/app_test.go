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
