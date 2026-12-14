package userrole

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/cftest"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/space"
)

func setup(t *testing.T, orgs, spaces []string) (context.Context, *client.Client, *cftest.Server) {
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
	viper.Set(org.KindName, orgs)
	viper.Set(space.KindName, spaces)

	cfClient, srv := cftest.NewClient(t)
	srv.Handle("/v3/organizations", func(*http.Request) any {
		return []*resource.Organization{{Name: "my-org", Resource: resource.Resource{GUID: "org-1"}}}
	})
	srv.Handle("/v3/spaces", func(*http.Request) any {
		return []*resource.Space{{Name: "my-space", Resource: resource.Resource{GUID: "space-1"}}}
	})
	srv.Handle("/v3/roles", func(r *http.Request) any {
		// Apply the filters like CF does: every filter must match.
		var matching []*resource.Role
		for _, role := range testRoles() {
			if matchesFilter(r, "organization_guids", role.Relationships.Org) &&
				matchesFilter(r, "space_guids", role.Relationships.Space) {
				matching = append(matching, role)
			}
		}
		return cftest.Response{
			Resources: matching,
			Included: resource.RoleIncluded{
				Users: []*resource.User{{Username: ptr.To("jane"), Resource: resource.Resource{GUID: "user-1"}}},
			},
		}
	})
	return context.Background(), cfClient, srv
}

// testRoles returns an org role and a space role. Like in CF, the space
// role has no organization relationship.
func testRoles() []*resource.Role {
	user := resource.ToOneRelationship{Data: &resource.Relationship{GUID: "user-1"}}
	return []*resource.Role{
		{
			Type:     "organization_manager",
			Resource: resource.Resource{GUID: "org-role-1"},
			Relationships: resource.RoleSpaceUserOrganizationRelationships{
				User: user,
				Org:  resource.ToOneRelationship{Data: &resource.Relationship{GUID: "org-1"}},
			},
		},
		{
			Type:     "space_developer",
			Resource: resource.Resource{GUID: "space-role-1"},
			Relationships: resource.RoleSpaceUserOrganizationRelationships{
				User:  user,
				Space: resource.ToOneRelationship{Data: &resource.Relationship{GUID: "space-1"}},
			},
		},
	}
}

// matchesFilter reports whether a relationship matches the filter
// query parameter. A request without the filter matches every role.
func matchesFilter(r *http.Request, key string, rel resource.ToOneRelationship) bool {
	filter := r.URL.Query().Get(key)
	if filter == "" {
		return true
	}
	if rel.Data == nil {
		return false
	}
	return slices.Contains(strings.Split(filter, ","), rel.Data.GUID)
}

func TestGetOrgRoles(t *testing.T) {
	t.Run("roles of the selected orgs", func(t *testing.T) {
		ctx, cfClient, srv := setup(t, []string{".*"}, nil)

		roles, err := GetOrgRoles(ctx, cfClient)

		require.NoError(t, err)
		require.Equal(t, []string{"org-role-1"}, roles.AllIDs())
		require.Equal(t, "jane.organization_manager", roles.Get("org-role-1").GetDisplayName())
		requests := srv.Requests("/v3/roles")
		require.Len(t, requests, 1)
		require.True(t, cftest.HasFilter(requests[0], "organization_guids", "org-1"), requests[0].URL.RawQuery)
	})

	t.Run("org typo exports no roles", func(t *testing.T) {
		ctx, cfClient, srv := setup(t, []string{"does-not-exist"}, nil)

		roles, err := GetOrgRoles(ctx, cfClient)

		require.NoError(t, err)
		require.Zero(t, roles.Len())
		require.Empty(t, srv.Requests("/v3/roles"), "no roles must be listed without selected orgs")
	})
}

func TestGetSpaceRoles(t *testing.T) {
	t.Run("roles of the selected spaces", func(t *testing.T) {
		ctx, cfClient, srv := setup(t, []string{".*"}, []string{".*"})

		roles, err := GetSpaceRoles(ctx, cfClient, resources.Options{})

		require.NoError(t, err)
		require.Equal(t, []string{"space-role-1"}, roles.AllIDs())
		requests := srv.Requests("/v3/roles")
		require.Len(t, requests, 1)
		require.True(t, cftest.HasFilter(requests[0], "space_guids", "space-1"), requests[0].URL.RawQuery)
	})

	t.Run("space typo exports no roles", func(t *testing.T) {
		ctx, cfClient, srv := setup(t, []string{".*"}, []string{"does-not-exist"})

		roles, err := GetSpaceRoles(ctx, cfClient, resources.Options{})

		require.NoError(t, err)
		require.Zero(t, roles.Len())
		require.Empty(t, srv.Requests("/v3/roles"), "no roles must be listed without selected spaces")
	})
}

func TestRoleNamesWithoutUser(t *testing.T) {
	r := &Role{Role: &resource.Role{Type: "space_developer", Resource: resource.Resource{GUID: "role-1"}}}

	require.Equal(t, "undefined username.space_developer", r.GetDisplayName())
	require.Equal(t, "role-1", r.GetExternalName())
	require.Equal(t, "undefined-username.space-developer.role-1", r.GenerateK8sResourceName())
}

func TestRoleK8sResourceNamesAreUnique(t *testing.T) {
	newRole := func(guid string) *Role {
		return &Role{
			Role:                &resource.Role{Type: "space_developer", Resource: resource.Resource{GUID: guid}},
			User:                &resource.User{Username: ptr.To("jane.doe@example.com")},
			ResourceWithComment: yaml.NewResourceWithComment(nil),
		}
	}
	// The same user has the same role type in two spaces.
	first := newRole("22222222-3333-4444-5555-666666666666")
	second := newRole("33333333-4444-5555-6666-777777777777")

	require.Equal(t, "jane.doe-at-example.com.space-developer.x22222222-3333-4444-5555-666666666666", first.GenerateK8sResourceName())
	require.Equal(t, "jane.doe-at-example.com.space-developer.x33333333-4444-5555-6666-777777777777", second.GenerateK8sResourceName())
}

func TestRoleK8sResourceNamesKeepGUIDForLongNames(t *testing.T) {
	// A 253-character username fills the whole name length on its own.
	username := strings.Repeat(strings.Repeat("a", 62)+".", 4) + "b"
	require.Len(t, username, 253)

	newRole := func(guid string) *Role {
		return &Role{
			Role:                &resource.Role{Type: "space_developer", Resource: resource.Resource{GUID: guid}},
			User:                &resource.User{Username: ptr.To(username)},
			ResourceWithComment: yaml.NewResourceWithComment(nil),
		}
	}
	first := newRole("22222222-3333-4444-5555-666666666666").GenerateK8sResourceName()
	second := newRole("33333333-4444-5555-6666-777777777777").GenerateK8sResourceName()

	require.NotEqual(t, first, second)
	require.LessOrEqual(t, len(first), 253)
	require.LessOrEqual(t, len(second), 253)
	require.True(t, strings.HasSuffix(first, ".x22222222-3333-4444-5555-666666666666"), first)
	require.True(t, strings.HasSuffix(second, ".x33333333-4444-5555-6666-777777777777"), second)
	require.True(t, strings.HasPrefix(first, strings.Repeat("a", 62)+"."), first)
}
