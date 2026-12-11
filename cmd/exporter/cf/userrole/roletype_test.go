package userrole

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
)

func TestOrgRoleType(t *testing.T) {
	tests := []struct {
		cfType string
		want   string
		wantOK bool
	}{
		{cfType: "organization_user", want: v1alpha1.OrgUser, wantOK: true},
		{cfType: "organization_auditor", want: v1alpha1.OrgAuditor, wantOK: true},
		{cfType: "organization_manager", want: v1alpha1.OrgManager, wantOK: true},
		{cfType: "organization_billing_manager", want: v1alpha1.OrgBillingManager, wantOK: true},
		{cfType: "space_developer"},
		{cfType: "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.cfType, func(t *testing.T) {
			got, ok := OrgRoleType(tt.cfType)

			require.Equal(t, tt.wantOK, ok)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestSpaceRoleType(t *testing.T) {
	tests := []struct {
		cfType string
		want   string
		wantOK bool
	}{
		{cfType: "space_auditor", want: v1alpha1.SpaceAuditor, wantOK: true},
		{cfType: "space_developer", want: v1alpha1.SpaceDeveloper, wantOK: true},
		{cfType: "space_manager", want: v1alpha1.SpaceManager, wantOK: true},
		{cfType: "space_supporter", want: v1alpha1.SpaceSupporter, wantOK: true},
		{cfType: "organization_manager"},
		{cfType: "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.cfType, func(t *testing.T) {
			got, ok := SpaceRoleType(tt.cfType)

			require.Equal(t, tt.wantOK, ok)
			require.Equal(t, tt.want, got)
		})
	}
}
