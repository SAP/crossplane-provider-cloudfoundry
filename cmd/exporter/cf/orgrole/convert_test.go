package orgrole

import (
	"context"
	"testing"

	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	cpresource "github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/cftest"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/userrole"
)

const crdFile = "cloudfoundry.crossplane.io_orgroles.yaml"

type recordingEventHandler struct {
	warnings []error
}

func (h *recordingEventHandler) Warn(err error) {
	h.warnings = append(h.warnings, err)
}

func (*recordingEventHandler) Resource(cpresource.Object) {}

func (*recordingEventHandler) Stop() {}

func newOrgRole(cfType string) *userrole.Role {
	return &userrole.Role{
		Role: &resource.Role{
			Type:     cfType,
			Resource: resource.Resource{GUID: "22222222-3333-4444-5555-666666666666"},
			Relationships: resource.RoleSpaceUserOrganizationRelationships{
				Org:  resource.ToOneRelationship{Data: &resource.Relationship{GUID: "org-1"}},
				User: resource.ToOneRelationship{Data: &resource.Relationship{GUID: "user-1"}},
			},
		},
		User:                &resource.User{Username: ptr.To("jane.doe@example.com"), Origin: ptr.To("sap.ids")},
		ResourceWithComment: yaml.NewResourceWithComment(nil),
	}
}

func TestConvertOrgRoleResourcePassesSchemaValidation(t *testing.T) {
	tests := []struct {
		cfType string
		want   string
	}{
		{cfType: "organization_user", want: v1alpha1.OrgUser},
		{cfType: "organization_auditor", want: v1alpha1.OrgAuditor},
		{cfType: "organization_manager", want: v1alpha1.OrgManager},
		{cfType: "organization_billing_manager", want: v1alpha1.OrgBillingManager},
	}
	for _, tt := range tests {
		t.Run(tt.cfType, func(t *testing.T) {
			evHandler := &recordingEventHandler{}

			got := convertOrgRoleResource(context.Background(), nil, newOrgRole(tt.cfType), evHandler, false)

			managed, ok := got.Resource().(*v1alpha1.OrgRole)
			require.True(t, ok, "expected *v1alpha1.OrgRole, got %T", got.Resource())
			require.Equal(t, tt.want, managed.Spec.ForProvider.Type)
			require.Empty(t, evHandler.warnings)
			_, commented := got.Comment()
			require.False(t, commented, "a supported role must not be commented out")
			cftest.ValidateAgainstCRD(t, managed, v1alpha1.OrgRole_GroupVersionKind, crdFile)
		})
	}
}

func TestConvertOrgRoleResourceUnsupportedType(t *testing.T) {
	evHandler := &recordingEventHandler{}

	got := convertOrgRoleResource(context.Background(), nil, newOrgRole("organization_unknown"), evHandler, false)

	require.Len(t, evHandler.warnings, 1)
	require.ErrorContains(t, evHandler.warnings[0], "unsupported org role type")
	comment, commented := got.Comment()
	require.True(t, commented, "an unsupported role must be commented out")
	require.Contains(t, comment, "organization_unknown")
}
