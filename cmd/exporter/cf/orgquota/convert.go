package orgquota

import (
	"log/slog"
	"slices"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"

	"github.com/SAP/xp-clifford/yaml"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// convertOrgQuota converts a CF org quota to a Crossplane OrgQuota.
// The OrgQuota CRD has no org references, so the org GUIDs are always
// exported. Every org GUID visible to the user is kept, not only the
// selected ones, because the orgs field defines the full assignment of
// the quota.
func convertOrgQuota(oq *res) *v1alpha1.OrgQuota {
	managedOrgQuota := &v1alpha1.OrgQuota{
		TypeMeta: metav1.TypeMeta{
			Kind:       v1alpha1.OrgQuota_Kind,
			APIVersion: v1alpha1.CRDGroupVersion.String(),
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: oq.GenerateK8sResourceName(),
			Annotations: map[string]string{
				"crossplane.io/external-name": oq.GetExternalName(),
			},
		},
		Spec: v1alpha1.OrgQuotaSpec{
			ClusterManagedResourceSpec: xpv2.ClusterManagedResourceSpec{
				ManagementPolicies: []xpv2.ManagementAction{
					xpv2.ManagementActionObserve,
				},
			},
			ForProvider: v1alpha1.OrgQuotaParameters{
				Name:                  ptr.To(oq.Name),
				AllowPaidServicePlans: ptr.To(oq.Services.PaidServicesAllowed),
				InstanceMemory:        resources.IntToFloat(oq.Apps.PerProcessMemoryInMB),
				TotalAppInstances:     resources.IntToFloat(oq.Apps.TotalInstances),
				TotalAppLogRateLimit:  resources.IntToFloat(oq.Apps.LogRateLimitInBytesPerSecond),
				TotalAppTasks:         resources.IntToFloat(oq.Apps.PerAppTasks),
				TotalMemory:           resources.IntToFloat(oq.Apps.TotalMemoryInMB),
				TotalPrivateDomains:   resources.IntToFloat(oq.Domains.TotalDomains),
				TotalRoutePorts:       resources.IntToFloat(oq.Routes.TotalReservedPorts),
				TotalRoutes:           resources.IntToFloat(oq.Routes.TotalRoutes),
				TotalServiceKeys:      resources.IntToFloat(oq.Services.TotalServiceKeys),
				TotalServices:         resources.IntToFloat(oq.Services.TotalServiceInstances),
			},
		},
	}
	if data := oq.Relationships.Organizations.Data; len(data) > 0 {
		guids := make([]string, len(data))
		for i, o := range data {
			guids[i] = o.GUID
		}
		slices.Sort(guids)
		orgs := make([]*string, len(guids))
		for i := range guids {
			orgs[i] = &guids[i]
		}
		managedOrgQuota.Spec.ForProvider.Orgs = orgs
	}
	return managedOrgQuota
}

// convertOrgQuotaResource converts a CF org quota to a Crossplane OrgQuota resource.
func convertOrgQuotaResource(oq *res) *yaml.ResourceWithComment {
	slog.Debug("converting org quota", "name", oq.Name)
	orgQuotaWithComment := yaml.NewResourceWithComment(convertOrgQuota(oq))
	orgQuotaWithComment.CloneComment(oq.ResourceWithComment)
	return orgQuotaWithComment
}
