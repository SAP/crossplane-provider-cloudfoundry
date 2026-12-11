package userrole

import (
	"context"
	"fmt"
	"time"

	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/space"

	"github.com/SAP/xp-clifford/erratt"
	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
)

var (
	orgRoleCache   resources.ResourceCache[*Role]
	spaceRoleCache resources.ResourceCache[*Role]
)

const defaultUserName = "undefined username"

// Reset clears the memoized role caches. Intended for tests.
func Reset() {
	orgRoleCache = nil
	spaceRoleCache = nil
}

type Role struct {
	*resource.Role
	*resource.User
	*yaml.ResourceWithComment
}

var _ resources.CfResource = &Role{}

func (r *Role) GetID() string {
	return r.Role.GUID
}

func (r *Role) GetDisplayName() string {
	return fmt.Sprintf("%s.%s", r.username(), r.Type)
}

func (r *Role) username() string {
	if r.User != nil && r.Username != nil {
		return *r.Username
	}
	return defaultUserName
}

func (r *Role) GetExternalName() string {
	return r.Role.GUID
}

// GenerateK8sResourceName returns the name of the exported role resource
// in the format <username>.<role type>.<role GUID>. The GUID keeps names
// unique, because a user has the same role type in many orgs and spaces.
func (r *Role) GenerateK8sResourceName() string {
	name, err := resources.GenerateK8sResourceName(r.Role.GUID, r.GetDisplayName())
	if err != nil {
		r.AddComment(fmt.Sprintf("cannot generate role resource name: %s", err))
	}
	return name
}

// GetOrgRoles returns the roles in the selected organizations.
func GetOrgRoles(ctx context.Context, cfClient *client.Client) (resources.ResourceCache[*Role], error) {
	if orgRoleCache != nil {
		return orgRoleCache, nil
	}
	orgs, err := org.Get(ctx, cfClient)
	if err != nil {
		return nil, err
	}

	cache := resources.NewResourceCache[*Role]()
	// Without selected orgs there are no roles to export. Listing without
	// an org filter would return every role visible to the user.
	if orgs.Len() > 0 {
		roles, err := getAll(ctx, cfClient, orgs.AllIDs(), nil)
		if err != nil {
			return nil, erratt.Errorf("cannot get roles and users: %w", err)
		}
		cache.Store(roles...)
	}
	orgRoleCache = cache
	return orgRoleCache, nil
}

// GetSpaceRoles returns the roles in the selected spaces.
func GetSpaceRoles(ctx context.Context, cfClient *client.Client, options resources.Options) (resources.ResourceCache[*Role], error) {
	if spaceRoleCache != nil {
		return spaceRoleCache, nil
	}
	spaces, err := space.Get(ctx, cfClient, options)
	if err != nil {
		return nil, err
	}

	cache := resources.NewResourceCache[*Role]()
	// Without selected spaces there are no roles to export. Listing
	// without a space filter would return every role visible to the user.
	if spaces.Len() > 0 {
		// Filter by spaces only: space roles have no organization
		// relationship, and CF combines filters with AND, so adding an
		// org filter would match no space role. The spaces are already
		// restricted to the selected orgs.
		roles, err := getAll(ctx, cfClient, nil, spaces.AllIDs())
		if err != nil {
			return nil, erratt.Errorf("cannot get roles and users: %w", err)
		}
		cache.Store(roles...)
	}
	spaceRoleCache = cache
	return spaceRoleCache, nil
}

func getAll(ctx context.Context, cfClient *client.Client, orgGuids []string, spaceGuids []string) ([]*Role, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	listOptions := client.NewRoleListOptions()
	listOptions.OrganizationGUIDs.EqualTo(orgGuids...)
	listOptions.SpaceGUIDs.EqualTo(spaceGuids...)
	roles, users, err := cfClient.Roles.ListIncludeUsersAll(ctx, listOptions)
	if err != nil {
		return nil, err
	}

	usersByGUID := make(map[string]*resource.User, len(users))
	for _, u := range users {
		usersByGUID[u.GUID] = u
	}

	results := make([]*Role, len(roles))
	for i, r := range roles {
		results[i] = &Role{
			ResourceWithComment: yaml.NewResourceWithComment(nil),
			Role:                r,
			User:                usersByGUID[r.Relationships.User.Data.GUID],
		}
	}
	return results, nil
}
