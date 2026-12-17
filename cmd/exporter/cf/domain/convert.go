package domain

import (
	"context"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/metadata"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"

	"github.com/SAP/xp-clifford/cli/export"
	"github.com/SAP/xp-clifford/erratt"
	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// convertDomain converts a CF domain to a Crossplane Domain.
// Org-scoped (private) domains get their owning org set and, if
// requested, resolved to a reference to the exported Organization.
// Shared domains have no owning org and are exported without one.
func convertDomain(ctx context.Context, cfClient *client.Client, d *res, evHandler export.EventHandler, resolveReferences bool) *yaml.ResourceWithComment {
	domain := &v1alpha1.Domain{
		TypeMeta: metav1.TypeMeta{
			Kind:       v1alpha1.Domain_Kind,
			APIVersion: v1alpha1.CRDGroupVersion.String(),
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: d.GenerateK8sResourceName(),
			Annotations: map[string]string{
				"crossplane.io/external-name": d.GetExternalName(),
			},
		},
		Spec: v1alpha1.DomainSpec{
			ClusterManagedResourceSpec: xpv2.ClusterManagedResourceSpec{
				ManagementPolicies: []xpv2.ManagementAction{
					xpv2.ManagementActionObserve,
				},
			},
			ForProvider: v1alpha1.DomainParameters{
				Name:             d.Name,
				Internal:         &d.Internal,
				RouterGroup:      routerGroupGUID(d),
				SharedOrgs:       sharedOrgGUIDs(d),
				ResourceMetadata: resourceMetadata(d),
			},
		},
	}
	domainWithComment := yaml.NewResourceWithComment(domain)
	domainWithComment.CloneComment(d.ResourceWithComment)

	orgGUID := owningOrgGUID(d)
	if orgGUID == "" {
		return domainWithComment
	}
	domain.Spec.ForProvider.OrgReference = v1alpha1.OrgReference{
		Org: &orgGUID,
	}
	if resolveReferences {
		if err := org.ResolveReference(ctx, cfClient, &domain.Spec.ForProvider.OrgReference); err != nil {
			evHandler.Warn(erratt.Errorf("cannot resolve org reference: %w", err).With("domain-name", domain.GetName(), "org-guid", orgGUID))
		}
	}
	return domainWithComment
}

// owningOrgGUID returns the GUID of the org owning the domain, or an
// empty string for shared domains.
func owningOrgGUID(d *res) string {
	if d.Relationships.Organization == nil || d.Relationships.Organization.Data == nil {
		return ""
	}
	return d.Relationships.Organization.Data.GUID
}

// routerGroupGUID returns the GUID of the router group of a TCP domain,
// or nil for HTTP domains.
func routerGroupGUID(d *res) *string {
	if d.RouterGroup == nil || d.RouterGroup.GUID == "" {
		return nil
	}
	return &d.RouterGroup.GUID
}

func resourceMetadata(d *res) v1alpha1.ResourceMetadata {
	if d.Metadata == nil {
		return v1alpha1.ResourceMetadata{}
	}
	return v1alpha1.ResourceMetadata{
		Annotations: metadata.StripDefaultTags(d.Metadata.Annotations),
		Labels:      metadata.StripDefaultTags(d.Metadata.Labels),
	}
}

// sharedOrgGUIDs returns the GUIDs of the orgs a private domain is
// shared with, or nil if it is not shared with any org.
func sharedOrgGUIDs(d *res) []*string {
	if d.Relationships.SharedOrganizations == nil || len(d.Relationships.SharedOrganizations.Data) == 0 {
		return nil
	}
	guids := make([]*string, len(d.Relationships.SharedOrganizations.Data))
	for i := range d.Relationships.SharedOrganizations.Data {
		guids[i] = &d.Relationships.SharedOrganizations.Data[i].GUID
	}
	return guids
}
