package orgrole

import (
	"context"
	"fmt"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/userrole"

	"github.com/SAP/xp-clifford/cli/export"
	"github.com/SAP/xp-clifford/erratt"
	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

func convertOrgRoleResource(ctx context.Context, cfClient *client.Client, orgRole *userrole.Role, evHandler export.EventHandler, resolveReferences bool) *yaml.ResourceWithComment {
	roleType, roleTypeOK := userrole.OrgRoleType(orgRole.Type)
	if !roleTypeOK {
		roleType = orgRole.Type
	}
	managedOrgRole := &v1alpha1.OrgRole{
		TypeMeta: metav1.TypeMeta{
			Kind:       v1alpha1.OrgRole_Kind,
			APIVersion: v1alpha1.CRDGroupVersion.String(),
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: orgRole.GenerateK8sResourceName(),
			Annotations: map[string]string{
				"crossplane.io/external-name": orgRole.GetExternalName(),
			},
		},
		Spec: v1alpha1.OrgRoleSpec{
			ClusterManagedResourceSpec: xpv2.ClusterManagedResourceSpec{
				ManagementPolicies: []xpv2.ManagementAction{
					xpv2.ManagementActionObserve,
				},
			},
			ForProvider: v1alpha1.OrgRoleParameters{
				Type:     roleType,
				Origin:   orgRole.Origin,
				Username: ptr.Deref(orgRole.Username, ""),
			},
		},
	}
	orgRoleWithComment := yaml.NewResourceWithComment(managedOrgRole)
	orgRoleWithComment.CloneComment(orgRole.ResourceWithComment)
	if !roleTypeOK {
		erra := erratt.New(fmt.Sprintf("unsupported org role type: %s", orgRole.Type)).With("orgRole-name", orgRole.GenerateK8sResourceName())
		evHandler.Warn(erra)
		orgRoleWithComment.AddComment(erra.Error())
	}

	managedOrgRole.Spec.ForProvider.OrgReference = v1alpha1.OrgReference{
		Org: &orgRole.Relationships.Org.Data.GUID,
	}

	if resolveReferences {
		if err := org.ResolveReference(ctx, cfClient, &managedOrgRole.Spec.ForProvider.OrgReference); err != nil {
			evHandler.Warn(erratt.Errorf("cannot resolve org reference: %w", err).With("orgRole-name", orgRole.GenerateK8sResourceName(), "org-guid", orgRole.Relationships.Org.Data.GUID))
		}
	}
	return orgRoleWithComment
}
