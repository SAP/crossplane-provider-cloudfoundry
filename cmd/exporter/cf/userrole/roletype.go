package userrole

import (
	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"

	"github.com/cloudfoundry/go-cfclient/v3/resource"
)

// orgRoleTypes maps the role types of the CF API to the role types of
// the OrgRole CRD.
var orgRoleTypes = map[string]string{
	resource.OrganizationRoleUser.String():           v1alpha1.OrgUser,
	resource.OrganizationRoleAuditor.String():        v1alpha1.OrgAuditor,
	resource.OrganizationRoleManager.String():        v1alpha1.OrgManager,
	resource.OrganizationRoleBillingManager.String(): v1alpha1.OrgBillingManager,
}

// spaceRoleTypes maps the role types of the CF API to the role types of
// the SpaceRole CRD.
var spaceRoleTypes = map[string]string{
	resource.SpaceRoleAuditor.String():   v1alpha1.SpaceAuditor,
	resource.SpaceRoleDeveloper.String(): v1alpha1.SpaceDeveloper,
	resource.SpaceRoleManager.String():   v1alpha1.SpaceManager,
	resource.SpaceRoleSupporter.String(): v1alpha1.SpaceSupporter,
}

// OrgRoleType returns the OrgRole CRD role type of a CF role type, such
// as Manager for organization_manager. It returns false for role types
// the CRD does not support.
func OrgRoleType(cfType string) (string, bool) {
	t, ok := orgRoleTypes[cfType]
	return t, ok
}

// SpaceRoleType returns the SpaceRole CRD role type of a CF role type,
// such as Developer for space_developer. It returns false for role types
// the CRD does not support.
func SpaceRoleType(cfType string) (string, bool) {
	t, ok := spaceRoleTypes[cfType]
	return t, ok
}
