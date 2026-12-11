package spacerole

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

const crdFile = "cloudfoundry.crossplane.io_spaceroles.yaml"

type recordingEventHandler struct {
	warnings []error
}

func (h *recordingEventHandler) Warn(err error) {
	h.warnings = append(h.warnings, err)
}

func (*recordingEventHandler) Resource(cpresource.Object) {}

func (*recordingEventHandler) Stop() {}

func newSpaceRole(cfType string) *userrole.Role {
	return &userrole.Role{
		Role: &resource.Role{
			Type:     cfType,
			Resource: resource.Resource{GUID: "22222222-3333-4444-5555-666666666666"},
			Relationships: resource.RoleSpaceUserOrganizationRelationships{
				Space: resource.ToOneRelationship{Data: &resource.Relationship{GUID: "space-1"}},
				User:  resource.ToOneRelationship{Data: &resource.Relationship{GUID: "user-1"}},
			},
		},
		User:                &resource.User{Username: ptr.To("jane.doe@example.com"), Origin: ptr.To("sap.ids")},
		ResourceWithComment: yaml.NewResourceWithComment(nil),
	}
}

func TestConvertSpaceRoleResourcePassesSchemaValidation(t *testing.T) {
	tests := []struct {
		cfType string
		want   string
	}{
		{cfType: "space_auditor", want: v1alpha1.SpaceAuditor},
		{cfType: "space_developer", want: v1alpha1.SpaceDeveloper},
		{cfType: "space_manager", want: v1alpha1.SpaceManager},
		{cfType: "space_supporter", want: v1alpha1.SpaceSupporter},
	}
	for _, tt := range tests {
		t.Run(tt.cfType, func(t *testing.T) {
			evHandler := &recordingEventHandler{}

			got := convertSpaceRoleResource(context.Background(), nil, newSpaceRole(tt.cfType), evHandler, false)

			managed, ok := got.Resource().(*v1alpha1.SpaceRole)
			require.True(t, ok, "expected *v1alpha1.SpaceRole, got %T", got.Resource())
			require.Equal(t, tt.want, managed.Spec.ForProvider.Type)
			require.Empty(t, evHandler.warnings)
			_, commented := got.Comment()
			require.False(t, commented, "a supported role must not be commented out")
			cftest.ValidateAgainstCRD(t, managed, v1alpha1.SpaceRole_GroupVersionKind, crdFile)
		})
	}
}

func TestConvertSpaceRoleResourceUnsupportedType(t *testing.T) {
	evHandler := &recordingEventHandler{}

	got := convertSpaceRoleResource(context.Background(), nil, newSpaceRole("space_unknown"), evHandler, false)

	require.Len(t, evHandler.warnings, 1)
	require.ErrorContains(t, evHandler.warnings[0], "unsupported space role type")
	comment, commented := got.Comment()
	require.True(t, commented, "an unsupported role must be commented out")
	require.Contains(t, comment, "space_unknown")
}
