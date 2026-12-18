package serviceroutebinding

import (
	"context"
	"encoding/json"

	"github.com/SAP/xp-clifford/cli/export"
	"github.com/SAP/xp-clifford/erratt"
	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/metadata"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/route"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/serviceinstance"
)

// exportedServiceRouteBinding wraps v1alpha1.ServiceRouteBinding so JSON/YAML
// marshaling omits controller-owned status and unset parameters. Without this,
// the non-pointer runtime.RawExtension fields in v1alpha1.ServiceRouteBinding
// marshal as "parameters: null", which fails CRD OpenAPI schema validation.
type exportedServiceRouteBinding struct {
	*v1alpha1.ServiceRouteBinding
}

func (e *exportedServiceRouteBinding) MarshalJSON() ([]byte, error) {
	raw, err := json.Marshal(e.ServiceRouteBinding)
	if err != nil {
		return nil, err
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	delete(obj, "status")
	if spec, ok := obj["spec"].(map[string]any); ok {
		if fp, ok := spec["forProvider"].(map[string]any); ok && fp["parameters"] == nil {
			delete(fp, "parameters")
		}
	}
	return json.Marshal(obj)
}

// convertServiceRouteBinding exports only user-configurable ServiceRouteBinding
// fields, leaving status to the controller. Binding parameters are omitted
// because they may contain sensitive values.
func convertServiceRouteBinding(ctx context.Context, cfClient *client.Client, r *res, evHandler export.EventHandler, resolveReferences bool) *yaml.ResourceWithComment {
	managed := &v1alpha1.ServiceRouteBinding{
		TypeMeta: metav1.TypeMeta{
			Kind:       v1alpha1.ServiceRouteBinding_Kind,
			APIVersion: v1alpha1.CRDGroupVersion.String(),
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:        r.GenerateK8sResourceName(),
			Annotations: map[string]string{"crossplane.io/external-name": r.GetExternalName()},
		},
		Spec: v1alpha1.ServiceRouteBindingSpec{
			ClusterManagedResourceSpec: xpv2.ClusterManagedResourceSpec{
				ManagementPolicies: []xpv2.ManagementAction{xpv2.ManagementActionObserve},
			},
			ForProvider: v1alpha1.ServiceRouteBindingParameters{
				ResourceMetadata: resourceMetadata(r),
			},
		},
	}
	withComment := yaml.NewResourceWithComment(&exportedServiceRouteBinding{ServiceRouteBinding: managed})
	withComment.CloneComment(r.ResourceWithComment)
	setReferences(ctx, cfClient, r, &managed.Spec.ForProvider, evHandler, resolveReferences)
	return withComment
}

func resourceMetadata(r *res) v1alpha1.ResourceMetadata {
	if r.Metadata == nil {
		return v1alpha1.ResourceMetadata{}
	}
	return v1alpha1.ResourceMetadata{
		Labels:      metadata.StripDefaultTags(r.Metadata.Labels),
		Annotations: metadata.StripDefaultTags(r.Metadata.Annotations),
	}
}

func setReferences(ctx context.Context, cfClient *client.Client, r *res, params *v1alpha1.ServiceRouteBindingParameters, evHandler export.EventHandler, resolveReferences bool) {
	if rel := r.Relationships.Route.Data; rel != nil && rel.GUID != "" {
		params.Route = rel.GUID
		if resolveReferences {
			if err := route.ResolveReference(ctx, cfClient, &params.RouteReference); err != nil {
				evHandler.Warn(erratt.Errorf("cannot resolve route reference: %w", err).With("serviceroutebinding-guid", r.GUID, "route-guid", rel.GUID))
			}
		}
	}
	if rel := r.Relationships.ServiceInstance.Data; rel != nil && rel.GUID != "" {
		params.ServiceInstance = rel.GUID
		if resolveReferences {
			if err := serviceinstance.ResolveReference(ctx, cfClient, &params.ServiceInstanceReference); err != nil {
				evHandler.Warn(erratt.Errorf("cannot resolve service instance reference: %w", err).With("serviceroutebinding-guid", r.GUID, "serviceinstance-guid", rel.GUID))
			}
		}
	}
}
