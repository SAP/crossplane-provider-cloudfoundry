package route

import (
	"context"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/domain"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/metadata"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/space"
	"github.com/SAP/xp-clifford/cli/export"
	"github.com/SAP/xp-clifford/erratt"
	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// convertRoute exports only user-configurable Route fields, leaving status
// to the controller. URL is used for selection and naming, not as a parameter.
func convertRoute(ctx context.Context, cfClient *client.Client, r *res, evHandler export.EventHandler, resolveReferences bool) *yaml.ResourceWithComment {
	managed := &v1alpha1.Route{
		TypeMeta: metav1.TypeMeta{Kind: v1alpha1.RouteKind, APIVersion: v1alpha1.CRDGroupVersion.String()},
		ObjectMeta: metav1.ObjectMeta{
			Name:        r.GenerateK8sResourceName(),
			Annotations: map[string]string{"crossplane.io/external-name": r.GetExternalName()},
		},
		Spec: v1alpha1.RouteSpec{
			ClusterManagedResourceSpec: xpv2.ClusterManagedResourceSpec{
				ManagementPolicies: []xpv2.ManagementAction{xpv2.ManagementActionObserve},
			},
			ForProvider: v1alpha1.RouteParameters{Host: &r.Host, Path: &r.Path, Port: r.Port},
		},
	}
	if r.Options != nil {
		managed.Spec.ForProvider.Options = &v1alpha1.RouteOptions{LoadBalancing: r.Options.LoadBalancing}
	}
	if r.Metadata != nil {
		managed.Spec.ForProvider.ResourceMetadata = v1alpha1.ResourceMetadata{
			Labels:      metadata.StripDefaultTags(r.Metadata.Labels),
			Annotations: metadata.StripDefaultTags(r.Metadata.Annotations),
		}
	}
	withComment := yaml.NewResourceWithComment(managed)
	withComment.CloneComment(r.ResourceWithComment)
	if rel := r.Relationships.Domain.Data; rel != nil && rel.GUID != "" {
		managed.Spec.ForProvider.Domain = &rel.GUID
		if resolveReferences {
			if err := domain.ResolveReference(ctx, cfClient, &managed.Spec.ForProvider.DomainReference); err != nil {
				evHandler.Warn(erratt.Errorf("cannot resolve domain reference: %w", err).With("route-url", r.URL, "domain-guid", rel.GUID))
			}
		}
	}
	if rel := r.Relationships.Space.Data; rel != nil && rel.GUID != "" {
		managed.Spec.ForProvider.Space = &rel.GUID
		if resolveReferences {
			if err := space.ResolveReference(ctx, cfClient, &managed.Spec.ForProvider.SpaceReference); err != nil {
				evHandler.Warn(erratt.Errorf("cannot resolve space reference: %w", err).With("route-url", r.URL, "space-guid", rel.GUID))
			}
		}
	}
	return withComment
}
