package spacequota

import (
	"context"
	"log/slog"
	"slices"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/space"

	"github.com/SAP/xp-clifford/cli/export"
	"github.com/SAP/xp-clifford/erratt"
	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// intToFloat converts an optional CF quota limit to the float representation
// used by the SpaceQuota CRD. A nil value means unlimited and is kept as nil.
func intToFloat(v *int) *float64 {
	if v == nil {
		return nil
	}
	return ptr.To(float64(*v))
}

// convertSpaceQuota converts a CF space quota to a Crossplane SpaceQuota without resolving references.
func convertSpaceQuota(sq *res) *v1alpha1.SpaceQuota {
	managedSpaceQuota := &v1alpha1.SpaceQuota{
		TypeMeta: metav1.TypeMeta{
			Kind:       v1alpha1.SpaceQuota_Kind,
			APIVersion: v1alpha1.CRDGroupVersion.String(),
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: sq.GenerateK8sResourceName(),
			Annotations: map[string]string{
				"crossplane.io/external-name": sq.GetExternalName(),
			},
		},
		Spec: v1alpha1.SpaceQuotaSpec{
			ClusterManagedResourceSpec: xpv2.ClusterManagedResourceSpec{
				ManagementPolicies: []xpv2.ManagementAction{
					xpv2.ManagementActionObserve,
				},
			},
			ForProvider: v1alpha1.SpaceQuotaParameters{
				Name:                  ptr.To(sq.Name),
				AllowPaidServicePlans: ptr.To(sq.Services.PaidServicesAllowed),
				InstanceMemory:        intToFloat(sq.Apps.PerProcessMemoryInMB),
				TotalAppInstances:     intToFloat(sq.Apps.TotalInstances),
				TotalAppLogRateLimit:  intToFloat(sq.Apps.LogRateLimitInBytesPerSecond),
				TotalAppTasks:         intToFloat(sq.Apps.PerAppTasks),
				TotalMemory:           intToFloat(sq.Apps.TotalMemoryInMB),
				TotalRoutePorts:       intToFloat(sq.Routes.TotalReservedPorts),
				TotalRoutes:           intToFloat(sq.Routes.TotalRoutes),
				TotalServiceKeys:      intToFloat(sq.Services.TotalServiceKeys),
				TotalServices:         intToFloat(sq.Services.TotalServiceInstances),
			},
		},
	}
	forProvider := &managedSpaceQuota.Spec.ForProvider
	if rel := sq.Relationships.Organization; rel != nil && rel.Data != nil {
		forProvider.Org = ptr.To(rel.Data.GUID)
	}
	if rel := sq.Relationships.Spaces; rel != nil && len(rel.Data) > 0 {
		guids := make([]string, len(rel.Data))
		for i, sp := range rel.Data {
			guids[i] = sp.GUID
		}
		slices.Sort(guids)
		forProvider.Spaces = make([]*string, len(guids))
		for i := range guids {
			forProvider.Spaces[i] = &guids[i]
		}
	}
	return managedSpaceQuota
}

// resolveSpaceReferences replaces the space GUIDs of a SpaceQuota with
// references to the exported Space resources. nameByID returns the name of
// the Space resource with the given GUID. The references are only set if
// every space GUID can be resolved, because Crossplane overwrites the
// spaces field when spacesRefs is set.
func resolveSpaceReferences(params *v1alpha1.SpaceQuotaParameters, nameByID func(id string) (string, error)) error {
	if len(params.Spaces) == 0 {
		return nil
	}
	refs := make([]xpv2.Reference, 0, len(params.Spaces))
	var unresolved []string
	for _, guid := range params.Spaces {
		if guid == nil {
			continue
		}
		name, err := nameByID(*guid)
		if err != nil {
			unresolved = append(unresolved, *guid)
			continue
		}
		refs = append(refs, xpv2.Reference{Name: name})
	}
	if len(unresolved) > 0 {
		return erratt.New("space reference not found", "GUIDs", unresolved)
	}
	params.SpacesRefs = refs
	params.Spaces = nil
	return nil
}

// resolveOrgReference replaces the org GUID of a SpaceQuota with a reference to the Organization CR.
func resolveOrgReference(ctx context.Context, cfClient *client.Client, params *v1alpha1.SpaceQuotaParameters) error {
	if params.Org == nil {
		return nil
	}
	orgRef := v1alpha1.OrgReference{Org: params.Org}
	if err := org.ResolveReference(ctx, cfClient, &orgRef); err != nil {
		return err
	}
	params.OrgRef = orgRef.OrgRef
	params.Org = orgRef.Org
	return nil
}

// convertSpaceQuotaResource converts a CF space quota to a Crossplane SpaceQuota resource.
// When resolveReferences is set, org and space GUIDs are replaced with references to the CR names.
func convertSpaceQuotaResource(ctx context.Context, cfClient *client.Client, sq *res, evHandler export.EventHandler, resolveReferences bool) *yaml.ResourceWithComment {
	slog.Debug("converting space quota", "name", sq.Name)
	managedSpaceQuota := convertSpaceQuota(sq)
	spaceQuotaWithComment := yaml.NewResourceWithComment(managedSpaceQuota)
	spaceQuotaWithComment.CloneComment(sq.ResourceWithComment)
	if resolveReferences {
		forProvider := &managedSpaceQuota.Spec.ForProvider
		if err := resolveOrgReference(ctx, cfClient, forProvider); err != nil {
			evHandler.Warn(erratt.Errorf("cannot resolve org reference: %w", err).With("spacequota-name", managedSpaceQuota.GetName()))
		}
		nameByID := func(id string) (string, error) {
			return space.GetK8sResourceNameByID(ctx, cfClient, id)
		}
		if err := resolveSpaceReferences(forProvider, nameByID); err != nil {
			evHandler.Warn(erratt.Errorf("cannot resolve space references: %w", err).With("spacequota-name", managedSpaceQuota.GetName()))
		}
	}
	return spaceQuotaWithComment
}
