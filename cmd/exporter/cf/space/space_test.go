package space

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
)

func setup(t *testing.T, orgs, spaces []string) context.Context {
	t.Helper()
	viper.Reset()
	org.Reset()
	Reset()
	t.Cleanup(func() {
		viper.Reset()
		org.Reset()
		Reset()
	})
	viper.Set(org.KindName, orgs)
	viper.Set(param.GetName(), spaces)
	return context.Background()
}

func TestGet_SelectsSpaces(t *testing.T) {
	tests := []struct {
		name    string
		orgs    []string
		spaces  []string
		wantIDs []string
	}{
		{
			name:    "display value of a name changed by sanitization",
			orgs:    []string{".*"},
			spaces:  []string{"My Space_dev - [space-1]"},
			wantIDs: []string{"space-1"},
		},
		{name: "regex on CF name", orgs: []string{".*"}, spaces: []string{"prod"}, wantIDs: []string{"space-2"}},
		{name: "org typo exports no spaces", orgs: []string{"does-not-exist"}, spaces: []string{".*"}, wantIDs: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := setup(t, tt.orgs, tt.spaces)
			cfClient, srv := cftest.NewClient(t)
			srv.Handle("/v3/organizations", func(*http.Request) any {
				return []*resource.Organization{{Name: "my-org", Resource: resource.Resource{GUID: "org-1"}}}
			})
			srv.Handle("/v3/spaces", func(r *http.Request) any {
				require.True(t, cftest.HasFilter(r, "organization_guids", "org-1"), "spaces must be filtered by the selected orgs: %s", r.URL.RawQuery)
				return []*resource.Space{
					{Name: "My Space_dev", Resource: resource.Resource{GUID: "space-1"}},
					{Name: "prod", Resource: resource.Resource{GUID: "space-2"}},
				}
			})

			spaces, err := Get(ctx, cfClient, resources.Options{})

			require.NoError(t, err)
			require.ElementsMatch(t, tt.wantIDs, spaces.AllIDs())
			if len(tt.wantIDs) == 0 {
				require.Empty(t, srv.Requests("/v3/spaces"), "no spaces must be listed without selected orgs")
			}
		})
	}
}

func TestGet_SelectAllKeepsEverySpaceOfTheOrg(t *testing.T) {
	ctx := setup(t, []string{".*"}, nil)
	cfClient, srv := cftest.NewClient(t)
	srv.Handle("/v3/organizations", func(*http.Request) any {
		return []*resource.Organization{{Name: "my-org", Resource: resource.Resource{GUID: "org-1"}}}
	})
	srv.Handle("/v3/spaces", func(*http.Request) any {
		return []*resource.Space{
			{Name: "a", Resource: resource.Resource{GUID: "space-1"}},
			{Name: "b", Resource: resource.Resource{GUID: "space-2"}},
		}
	})

	spaces, err := Get(ctx, cfClient, resources.Options{SelectAll: true})

	require.NoError(t, err)
	require.Equal(t, []string{"space-1", "space-2"}, spaces.AllIDs())
}
