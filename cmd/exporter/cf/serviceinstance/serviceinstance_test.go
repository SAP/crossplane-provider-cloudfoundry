package serviceinstance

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
