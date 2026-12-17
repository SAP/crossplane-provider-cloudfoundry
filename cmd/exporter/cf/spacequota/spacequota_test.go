package spacequota

import (
	"context"
	"net/http"
	"testing"

	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/cftest"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/space"
)

func setup(t *testing.T, orgs, spaces, spaceQuotas []string) {
	t.Helper()
	reset := func() {
		viper.Reset()
		org.Reset()
		space.Reset()
		Reset()
	}
	reset()
	t.Cleanup(reset)
	viper.Set(org.KindName, orgs)
	if spaces != nil {
		viper.Set(space.KindName, spaces)
	}
	if spaceQuotas != nil {
		viper.Set(param.GetName(), spaceQuotas)
	}
}

func newSpaceQuota(name, guid string, spaceGUIDs ...string) *resource.SpaceQuota {
	return createTestSpaceQuota(name, guid, "org-1", spaceGUIDs...).SpaceQuota
}

// testSpaceQuotas returns an unassigned quota, a quota of the selected
// space and a quota of another space.
func testSpaceQuotas() []*resource.SpaceQuota {
	return []*resource.SpaceQuota{
		newSpaceQuota("My Quota_dev", "sq-1"),
		newSpaceQuota("prod", "sq-2", "space-1"),
		newSpaceQuota("other", "sq-3", "space-other"),
	}
}

func handleOrgsAndSpaces(t *testing.T, srv *cftest.Server) {
	t.Helper()
	srv.Handle("/v3/organizations", func(*http.Request) any {
		return []*resource.Organization{{Name: "my-org", Resource: resource.Resource{GUID: "org-1"}}}
	})
	srv.Handle("/v3/spaces", func(*http.Request) any {
		return []*resource.Space{{Name: "my-space", Resource: resource.Resource{GUID: "space-1"}}}
	})
}

func TestGet_SelectsSpaceQuotas(t *testing.T) {
	tests := []struct {
		name        string
		orgs        []string
		spaceQuotas []string
		wantIDs     []string
	}{
		{
			name:        "display value of a name changed by sanitization",
			orgs:        []string{".*"},
			spaceQuotas: []string{"My Quota_dev - [sq-1]"},
			wantIDs:     []string{"sq-1"},
		},
		{name: "GUID", orgs: []string{".*"}, spaceQuotas: []string{"sq-2"}, wantIDs: []string{"sq-2"}},
		{name: "regex on CF name", orgs: []string{".*"}, spaceQuotas: []string{"prod"}, wantIDs: []string{"sq-2"}},
		{name: "quota of an unselected space is skipped", orgs: []string{".*"}, spaceQuotas: []string{"other"}, wantIDs: []string{}},
		{name: "org typo exports no space quotas", orgs: []string{"does-not-exist"}, spaceQuotas: []string{".*"}, wantIDs: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setup(t, tt.orgs, []string{".*"}, tt.spaceQuotas)
			cfClient, srv := cftest.NewClient(t)
			handleOrgsAndSpaces(t, srv)
			srv.Handle("/v3/space_quotas", func(r *http.Request) any {
				require.True(t, cftest.HasFilter(r, "organization_guids", "org-1"), "space quotas must be filtered by the selected orgs: %s", r.URL.RawQuery)
				return testSpaceQuotas()
			})

			spaceQuotas, err := Get(context.Background(), cfClient, resources.Options{})

			require.NoError(t, err)
			require.ElementsMatch(t, tt.wantIDs, spaceQuotas.AllIDs())
			if tt.orgs[0] == "does-not-exist" {
				require.Empty(t, srv.Requests("/v3/space_quotas"), "no space quotas must be listed without selected orgs")
			}
		})
	}
}

func TestGet_SelectAllKeepsQuotasOfTheSelectedSpaces(t *testing.T) {
	setup(t, []string{".*"}, nil, nil)
	cfClient, srv := cftest.NewClient(t)
	handleOrgsAndSpaces(t, srv)
	srv.Handle("/v3/space_quotas", func(*http.Request) any { return testSpaceQuotas() })

	spaceQuotas, err := Get(context.Background(), cfClient, resources.Options{SelectAll: true})

	require.NoError(t, err)
	require.Equal(t, []string{"sq-1", "sq-2"}, spaceQuotas.AllIDs())
}

func TestExportResolvesReferences(t *testing.T) {
	setup(t, []string{".*"}, nil, nil)
	cfClient, srv := cftest.NewClient(t)
	handleOrgsAndSpaces(t, srv)
	srv.Handle("/v3/space_quotas", func(*http.Request) any {
		return []*resource.SpaceQuota{newSpaceQuota("prod", "sq-2", "space-1")}
	})

	evHandler := &mockEventHandler{}
	require.NoError(t, spaceQuota{}.Export(context.Background(), cfClient, evHandler, resources.Options{SelectAll: true, ResolveReferences: true}))

	require.Empty(t, evHandler.warnings)
	require.Len(t, evHandler.resources, 1)
	withComment, ok := evHandler.resources[0].(*yaml.ResourceWithComment)
	require.True(t, ok, "expected *yaml.ResourceWithComment, got %T", evHandler.resources[0])
	managed, ok := withComment.Resource().(*v1alpha1.SpaceQuota)
	require.True(t, ok, "expected *v1alpha1.SpaceQuota, got %T", withComment.Resource())
	require.Equal(t, "prod.sq-2", managed.GetName())
	fp := managed.Spec.ForProvider
	require.Nil(t, fp.Org)
	require.NotNil(t, fp.OrgRef)
	require.Equal(t, "my-org", fp.OrgRef.Name)
	require.Nil(t, fp.Spaces)
	require.Len(t, fp.SpacesRefs, 1)
	require.Equal(t, "my-space", fp.SpacesRefs[0].Name)
}

func TestExportKeepsSpaceGUIDsOfPartiallySelectedSpaces(t *testing.T) {
	setup(t, []string{".*"}, nil, nil)
	cfClient, srv := cftest.NewClient(t)
	handleOrgsAndSpaces(t, srv)
	srv.Handle("/v3/space_quotas", func(*http.Request) any {
		return []*resource.SpaceQuota{newSpaceQuota("prod", "sq-2", "space-1", "space-other")}
	})

	evHandler := &mockEventHandler{}
	require.NoError(t, spaceQuota{}.Export(context.Background(), cfClient, evHandler, resources.Options{SelectAll: true, ResolveReferences: true}))

	require.Len(t, evHandler.warnings, 1)
	require.ErrorContains(t, evHandler.warnings[0], "cannot resolve space references")
	require.Len(t, evHandler.resources, 1)
	withComment := evHandler.resources[0].(*yaml.ResourceWithComment)
	_, commented := withComment.Comment()
	require.False(t, commented, "the GUIDs keep the manifest valid, so it must not be commented out")
	fp := withComment.Resource().(*v1alpha1.SpaceQuota).Spec.ForProvider
	require.NotNil(t, fp.OrgRef, "the org reference is resolved independently of the spaces")
	require.Empty(t, fp.SpacesRefs)
	require.Equal(t, []*string{ptr.To("space-1"), ptr.To("space-other")}, fp.Spaces)
}
